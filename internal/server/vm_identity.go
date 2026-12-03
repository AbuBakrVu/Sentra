package server

import (
	"context"
	"log"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"sentra/internal/proxmox"
)

func vmUUID(value string) string {
	value = strings.TrimSpace(value)
	id, err := uuid.Parse(value)
	if err != nil || len(value) != 36 || id == uuid.Nil {
		return ""
	}
	if canonical := id.String(); canonical != "ffffffff-ffff-ffff-ffff-ffffffffffff" {
		return canonical
	}
	return ""
}

// matchedPVEAgents pairs records only if each side of the UUID match is unique.
func matchedPVEAgents(hosts []*Host) map[string]*Host {
	guests := make(map[string][]*Host)
	agents := make(map[string][]*Host)
	for _, h := range hosts {
		switch h.Kind {
		case "pve-qemu":
			if id := vmUUID(h.PVESMBIOSUUID); id != "" && num(h.Meta, "gone") != 1 {
				guests[id] = append(guests[id], h)
			}
		case "agent":
			if id := vmUUID(h.Inventory.SMBIOSUUID); id != "" {
				agents[id] = append(agents[id], h)
			}
		}
	}
	matched := make(map[string]*Host)
	for id, vms := range guests {
		if candidates := agents[id]; len(vms) == 1 && len(candidates) == 1 {
			matched[vms[0].ID] = candidates[0]
		}
	}
	return matched
}

func combineHostViews(views []hostView, pairs map[string]*Host) []hostView {
	if len(pairs) == 0 {
		return views
	}
	byID := make(map[string]hostView, len(views))
	linked := make(map[string]bool, len(pairs))
	for _, v := range views {
		byID[v.ID] = v
	}
	for _, agent := range pairs {
		linked[agent.ID] = true
	}
	out := make([]hostView, 0, len(views)-len(pairs))
	for _, v := range views {
		if linked[v.ID] {
			continue
		}
		if agent := pairs[v.ID]; agent != nil {
			attachAgent(&v, byID[agent.ID])
		}
		out = append(out, v)
	}
	return out
}

func attachAgent(vm *hostView, agent hostView) {
	vm.Agent, vm.ProxmoxStatus = &agent, vm.Status
	vm.Problems = append(vm.Problems, agent.Problems...)
	sort.SliceStable(vm.Problems, func(i, j int) bool { return vm.Problems[i].Severity > vm.Problems[j].Severity })
	vm.Issues = append(vm.Issues, agent.Issues...)
	if vm.Status == "ok" && (agent.Status == "offline" || agent.Status == "warning") {
		vm.Status = "warning"
	}
	if (vm.Status == "ok" || vm.Status == "warning") && agent.Status == "critical" {
		vm.Status = "critical"
	}
}

type pveIdentityResult struct {
	job       guestJob
	uuid      string
	read      bool
	nextCheck int64
	epoch     int64
}

func (s *Store) duePVEIdentities(srcID string, now int64) (map[string]int64, error) {
	rows, err := s.db.Query(`SELECT id, pve_smbios_epoch FROM hosts WHERE source_id=? AND kind='pve-qemu'
		AND pve_smbios_next<=? AND json_extract(meta, '$.gone') IS NOT 1`, srcID, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	due := make(map[string]int64)
	for rows.Next() {
		var id string
		var epoch int64
		if err := rows.Scan(&id, &epoch); err != nil {
			return nil, err
		}
		due[id] = epoch
	}
	return due, rows.Err()
}

func (s *Store) savePVEIdentities(srcID string, results []pveIdentityResult) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, r := range results {
		if r.nextCheck == 0 {
			continue
		}
		_, err := tx.Exec(`UPDATE hosts SET pve_smbios_uuid=CASE WHEN ? THEN ? ELSE pve_smbios_uuid END,
			pve_smbios_next=? WHERE id=? AND source_id=? AND kind='pve-qemu' AND pve_smbios_epoch=?
			AND json_extract(meta, '$.node')=? AND json_extract(meta, '$.gone') IS NOT 1`,
			r.read, r.uuid, r.nextCheck, r.job.hostID, srcID, r.epoch, r.job.node)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// The configuration requests run outside the metrics poll, with bounded parallelism.
func (s *Server) pollPVEIdentities(ctx context.Context, srcID string, cl *proxmox.Client, jobs []guestJob) {
	if len(jobs) == 0 {
		return
	}
	p := s.pve
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.identityBusy[srcID] {
		return
	}
	due, err := s.st.duePVEIdentities(srcID, time.Now().Unix())
	if err != nil {
		log.Printf("proxmox: очередь опроса UUID: %v", err)
		return
	}
	var pending []guestJob
	for _, job := range jobs {
		if _, ok := due[job.hostID]; ok {
			pending = append(pending, job)
		}
	}
	if len(pending) == 0 {
		return
	}
	p.identityBusy[srcID] = true
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Minute)
	go func() {
		defer cancel()
		defer func() {
			p.mu.Lock()
			delete(p.identityBusy, srcID)
			p.mu.Unlock()
		}()
		results := make([]pveIdentityResult, len(pending))
		var wg sync.WaitGroup
		var reportError sync.Once
	schedule:
		for i, job := range pending {
			select {
			case <-ctx.Done():
				break schedule
			case p.identitySlots <- struct{}{}:
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-p.identitySlots }()
				request, done := context.WithTimeout(ctx, 5*time.Second)
				defer done()
				value, err := cl.VMSMBIOSUUID(request, job.node, job.vmid)
				interval := 5 * time.Minute
				if err != nil {
					interval = time.Minute
					reportError.Do(func() { log.Printf("proxmox: чтение UUID ВМ %d: %v", job.vmid, err) })
				}
				results[i] = pveIdentityResult{job: job, uuid: vmUUID(value), read: err == nil,
					nextCheck: time.Now().Add(interval).Unix(), epoch: due[job.hostID]}
			}()
		}
		wg.Wait()
		if err := s.st.savePVEIdentities(srcID, results); err != nil {
			log.Printf("proxmox: сохранение UUID ВМ: %v", err)
		}
	}()
}
