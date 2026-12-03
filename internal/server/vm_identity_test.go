package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"sentra/internal/proto"
)

func TestProxmoxAgentPresentation(t *testing.T) {
	st := testStore(t)
	s := &Server{st: st}
	now := time.Now()
	const id = "dc821d04-5b13-45ad-8054-76f3783b8366"
	meta := map[string]any{"node": "pve4", "status": "running"}
	vm, err := st.UpsertPVEHost("pve", "qemu/401", "pve-qemu", "SRV-CRM-01", now.Unix(), nil, meta)
	if err != nil {
		t.Fatal(err)
	}
	inv := proto.Inventory{MachineID: "linux-crm", Hostname: "renamed-agent", SMBIOSUUID: strings.ToUpper(id), IPs: []string{"192.0.2.7"}}
	agent, _, err := st.RegisterHost(inv)
	if err != nil {
		t.Fatal(err)
	}
	last := now.Add(-10 * time.Minute).Unix()
	if err := st.TouchHost(agent, last, map[string]any{"mem_used_percent": 20}, &inv); err != nil {
		t.Fatal(err)
	}
	if err := st.OpenProblem(agent, "offline", "down", 2, "Нет данных от агента", last); err != nil {
		t.Fatal(err)
	}
	save := func(host string, node string) {
		t.Helper()
		err := st.savePVEIdentities("pve", []pveIdentityResult{{job: guestJob{hostID: host, node: node}, uuid: id, read: true, nextCheck: now.Add(time.Minute).Unix()}})
		if err != nil {
			t.Fatal(err)
		}
	}
	list := func() []hostView {
		t.Helper()
		rec := httptest.NewRecorder()
		s.listHosts(rec, httptest.NewRequest("GET", "/api/hosts", nil), nil)
		return decodeHostResponse[[]hostView](t, rec)
	}
	get := func(key string) hostView {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/api/hosts/"+key, nil)
		req.SetPathValue("id", key)
		s.getHost(rec, req, nil)
		return decodeHostResponse[hostView](t, rec)
	}
	if shown := list(); len(shown) != 2 {
		t.Fatalf("without a confirmed VM UUID: %+v", shown)
	}
	save(vm, "pve4")
	shown := list()
	if len(shown) != 1 || shown[0].ID != vm || shown[0].Agent == nil || shown[0].Agent.ID != agent ||
		shown[0].ProxmoxStatus != "ok" || shown[0].Status != "warning" || shown[0].Agent.Status != "offline" || len(shown[0].Problems) != 1 {
		t.Fatalf("expected one VM with separate statuses and the agent incident: %+v", shown)
	}
	if h := get(vm); h.Agent == nil || h.Agent.LastMetrics["mem_used_percent"] != float64(20) {
		t.Fatalf("VM details lost agent metrics: %+v", h)
	}
	if h := get(agent); h.Kind != "agent" || len(h.Problems) != 1 {
		t.Fatalf("original agent URL lost its history: %+v", h)
	}
	clone, err := st.UpsertPVEHost("pve", "qemu/402", "pve-qemu", "Clone", now.Unix(), nil, meta)
	if err != nil {
		t.Fatal(err)
	}
	save(clone, "pve4")
	if shown := list(); len(shown) != 3 || get(vm).Agent != nil {
		t.Fatalf("duplicate VM UUID must leave all entries separate: %+v", shown)
	}
	st.MarkPVEGone(clone)
	if _, err := st.UpsertPVEHost("pve", "qemu/402", "pve-qemu", "Replacement", now.Unix(), nil, meta); err != nil {
		t.Fatal(err)
	}
	save(clone, "pve4") // A result from before removal must not restore the UUID.
	if shown := list(); len(shown) != 2 || get(vm).Agent == nil {
		t.Fatalf("removed clone still blocks matching: %+v", shown)
	}
}

func TestMatchedPVEAgentsRejectsAmbiguousAndInvalidInventory(t *testing.T) {
	const id = "dc821d04-5b13-45ad-8054-76f3783b8366"
	vm := &Host{ID: "vm", Kind: "pve-qemu", PVESMBIOSUUID: id}
	agent := &Host{ID: "agent", Kind: "agent", Inventory: proto.Inventory{SMBIOSUUID: id}}
	duplicate := &Host{ID: "other-agent", Kind: "agent", Inventory: agent.Inventory}
	if pairs := matchedPVEAgents([]*Host{vm, agent, duplicate}); len(pairs) != 0 {
		t.Fatalf("ambiguous agents matched: %+v", pairs)
	}
	for _, value := range []string{"", "invalid", "00000000-0000-0000-0000-000000000000", "FFFFFFFF-FFFF-FFFF-FFFF-FFFFFFFFFFFF"} {
		vm.PVESMBIOSUUID = value
		agent.Inventory.SMBIOSUUID = value
		if pairs := matchedPVEAgents([]*Host{vm, agent}); len(pairs) != 0 {
			t.Fatalf("invalid UUID %q matched: %+v", value, pairs)
		}
	}
}

func decodeHostResponse[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var result T
	if rec.Code != 200 {
		t.Fatalf("unexpected HTTP status %d: %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}
