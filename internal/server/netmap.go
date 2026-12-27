package server

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"sentra/internal/netmap"
	"sentra/internal/snmp"
)

// Карта сети: сканирование запускает инженер или администратор, готовая карта, раскладка
// и правки хранятся в settings.

const (
	netmapDataKey   = "netmap_data"
	netmapEditsKey  = "netmap_edits"
	netmapConfigKey = "netmap_config"
	netmapTimeout   = 30 * time.Minute
)

type netmapConfig struct {
	Networks  []string       `json:"networks"`
	Community string         `json:"community"`
	UseSaved  bool           `json:"use_saved"`
	DNS       string         `json:"dns,omitempty"`
	Schedule  netmapSchedule `json:"auto"`
}

// nodeEdit — правки человека поверх результатов сканирования.
type nodeEdit struct {
	X    *float64 `json:"x,omitempty"`
	Y    *float64 `json:"y,omitempty"`
	Name string   `json:"name,omitempty"`
	Type string   `json:"type,omitempty"`
	// подключение, заданное вручную: к какому устройству и в какой порт
	Parent string `json:"parent,omitempty"`
	Port   string `json:"port,omitempty"`
	Top    bool   `json:"top,omitempty"` // поставить во главе карты
}

type netmapScan struct {
	Running bool   `json:"running"`
	Stage   string `json:"stage,omitempty"` // ping, identify, snmp, build
	Done    int    `json:"done"`
	Total   int    `json:"total"`
	Started int64  `json:"started,omitempty"`
	Error   string `json:"error,omitempty"`
}

type netmapper struct {
	mu     sync.Mutex
	state  netmapScan
	cancel context.CancelFunc
	edits  sync.Mutex // правки и сама карта
	sched  sync.Mutex // расписание
	scan   func(context.Context, netmap.Config, netmap.Progress) ([]*netmap.Device, error)
	read   func(context.Context, netmap.Config, *netmap.Map) []*netmap.Device
}

func newNetmapper() *netmapper { return &netmapper{scan: netmap.Scan, read: netmap.ReadSwitches} }

var netmapTypes = []string{"router", "switch", "firewall", "ap", "hypervisor", "server", "vm", "pc", "printer", "camera", "phone", "nas", "unknown"}

func (s *Server) netmapConfig() netmapConfig {
	var c netmapConfig
	json.Unmarshal([]byte(s.st.Setting(netmapConfigKey)), &c)
	return c
}

func (s *Server) netmapEdits() map[string]nodeEdit {
	e := map[string]nodeEdit{}
	json.Unmarshal([]byte(s.st.Setting(netmapEditsKey)), &e)
	return e
}

func (s *Server) getNetmap(w http.ResponseWriter, r *http.Request, u *User) {
	s.netmap.mu.Lock()
	state := s.netmap.state
	s.netmap.mu.Unlock()
	out := map[string]any{"scan": state, "edits": s.netmapEdits(), "map": nil}
	if raw := s.st.Setting(netmapDataKey); raw != "" {
		out["map"] = json.RawMessage(raw)
	}
	cfg := s.netmapConfig()
	if next := s.netmapNext(); next > 0 && cfg.Schedule.Mode != "" {
		out["next"] = next
	}
	if u.can(roleEngineer) {
		out["config"] = map[string]any{"networks": cfg.Networks, "use_saved": cfg.UseSaved, "has_community": cfg.Community != "", "dns": cfg.DNS,
			"schedule": cfg.Schedule, "server_time": time.Now().Format("2006-01-02T15:04")}
		if hosts, err := s.st.Hosts(); err == nil {
			host, _, err := net.SplitHostPort(r.Host)
			if err != nil {
				host = r.Host
			}
			out["suggest"] = suggestNetworks(s.netmapKnown(hosts), host)
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) startNetmap(w http.ResponseWriter, r *http.Request, _ *User) {
	var in struct {
		Networks  []string `json:"networks"`
		Community *string  `json:"community"` // нет поля — оставить сохранённый
		UseSaved  bool     `json:"use_saved"`
		DNS       string   `json:"dns"`
	}
	if err := readJSON(r, &in, 16<<10); err != nil {
		httpErr(w, 400, "Проверьте список сетей")
		return
	}
	nets, err := netmap.ParseNetworks(in.Networks)
	if err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	s.netmap.sched.Lock()
	defer s.netmap.sched.Unlock()
	cfg := s.netmapConfig()
	cfg.UseSaved, cfg.Networks, cfg.DNS = in.UseSaved, nil, strings.TrimSpace(in.DNS)
	if a, err := netip.ParseAddr(cfg.DNS); cfg.DNS != "" && (err != nil || !a.Is4()) {
		httpErr(w, 400, "Укажите IPv4-адрес сервера DNS или оставьте поле пустым")
		return
	}
	for _, p := range nets {
		cfg.Networks = append(cfg.Networks, p.String())
	}
	if in.Community != nil {
		cfg.Community = strings.TrimSpace(*in.Community)
		if len(cfg.Community) > 100 {
			httpErr(w, 400, "SNMP Community до 100 символов")
			return
		}
	}
	switch err := s.beginNetmap(cfg, nets); {
	case errors.Is(err, errNetmapBusy):
		httpErr(w, 409, err.Error())
		return
	case err != nil:
		httpErr(w, 500, err.Error())
		return
	}
	s.saveNetmapConfig(cfg)
	writeJSON(w, 202, map[string]bool{"ok": true})
}

func (s *Server) saveNetmapConfig(cfg netmapConfig) error {
	raw, _ := json.Marshal(cfg)
	err := s.st.SetSetting(netmapConfigKey, string(raw))
	if err != nil {
		log.Printf("карта сети: настройки не сохранены: %v", err)
	}
	return err
}

var errNetmapBusy = errors.New("Сканирование уже идёт")

func (s *Server) netmapScanConfig(cfg netmapConfig) (netmap.Config, error) {
	hosts, err := s.st.Hosts()
	if err != nil {
		return netmap.Config{}, err
	}
	known := s.netmapKnown(hosts)
	scan := netmap.Config{Known: known, DNS: cfg.DNS}
	if cfg.Community != "" {
		scan.Auths = append(scan.Auths, snmp.Auth{Version: "2c", Community: cfg.Community})
	}
	if cfg.UseSaved {
		for _, k := range known {
			if k.SNMP != nil && !slices.Contains(scan.Auths, *k.SNMP) && len(scan.Auths) < 6 {
				scan.Auths = append(scan.Auths, *k.SNMP)
			}
		}
	}
	return scan, nil
}

// beginNetmap запускает сканирование в фоне.
func (s *Server) beginNetmap(cfg netmapConfig, nets []netip.Prefix) error {
	scan, err := s.netmapScanConfig(cfg)
	if err != nil {
		return err
	}
	scan.Networks, scan.Extra = nets, s.netmapManual()

	m := s.netmap
	m.mu.Lock()
	if m.state.Running {
		m.mu.Unlock()
		return errNetmapBusy
	}
	ctx, cancel := context.WithTimeout(context.Background(), netmapTimeout)
	m.cancel = cancel
	m.state = netmapScan{Running: true, Stage: "ping", Started: time.Now().Unix()}
	m.mu.Unlock()

	go func() {
		defer cancel()
		err := s.runNetmap(ctx, scan)
		m.mu.Lock()
		defer m.mu.Unlock()
		m.state = netmapScan{}
		switch {
		case errors.Is(err, context.Canceled):
			m.state.Error = "Сканирование остановлено, показана прежняя карта"
		case errors.Is(err, context.DeadlineExceeded):
			m.state.Error = "Сканирование не уложилось в 30 минут. Разбейте сеть на части"
		case err != nil:
			log.Printf("карта сети: %v", err)
			m.state.Error = "Сканирование не завершилось: " + err.Error()
		}
	}()
	return nil
}

func (s *Server) stopNetmap(w http.ResponseWriter, _ *http.Request, _ *User) {
	s.netmap.mu.Lock()
	if s.netmap.cancel != nil {
		s.netmap.cancel()
	}
	s.netmap.mu.Unlock()
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) runNetmap(ctx context.Context, cfg netmap.Config) error {
	started := time.Now()
	progress := func(stage string, done, total int) {
		s.netmap.mu.Lock()
		defer s.netmap.mu.Unlock()
		st := &s.netmap.state
		if st.Stage != stage || done > st.Done || total != st.Total {
			st.Stage, st.Done, st.Total = stage, done, total
		}
	}
	devices, err := s.netmap.scan(ctx, cfg, progress)
	if err != nil {
		return err
	}
	if len(devices) == 0 {
		return errors.New("в указанных сетях никто не ответил. Проверьте адреса сетей и то, что сервер Sentra до них дотягивается")
	}
	progress("build", 0, 0)
	m := netmap.Build(cfg.Networks, devices, cfg.Known)
	m.Scanned = started.Unix()

	s.netmap.edits.Lock()
	defer s.netmap.edits.Unlock()
	netmap.Merge(s.netmapData(), m)
	m.KeepManual(s.netmapManual())
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	log.Printf("карта сети: точек %d, связей %d, за %s", len(m.Nodes), len(m.Links), time.Since(started).Round(time.Second))
	return s.st.SetSetting(netmapDataKey, string(raw))
}

func (s *Server) netmapData() *netmap.Map {
	m := &netmap.Map{}
	json.Unmarshal([]byte(s.st.Setting(netmapDataKey)), m)
	return m
}

// removeNetmapNode убирает с карты устройство, которое больше не отвечает.
func (s *Server) removeNetmapNode(w http.ResponseWriter, r *http.Request, _ *User) {
	s.netmap.edits.Lock()
	defer s.netmap.edits.Unlock()
	id := r.PathValue("id")
	m := s.netmapData()
	i := slices.IndexFunc(m.Nodes, func(n *netmap.Node) bool { return n.ID == id })
	if i < 0 || m.Nodes[i].State != "gone" && !m.Nodes[i].Manual {
		httpErr(w, 404, "Убрать можно устройство, добавленное вручную или с отметкой «не найдено»")
		return
	}
	gone := m.Nodes[i]
	if err := s.setNetmapManual(slices.DeleteFunc(s.netmapManual(), func(ip string) bool {
		return ip == gone.IP || slices.Contains(gone.IPs, ip)
	})); err != nil {
		httpErr(w, 500, "Не удалось сохранить карту")
		return
	}
	m.Remove(id)
	raw, err := json.Marshal(m)
	if err == nil {
		err = s.st.SetSetting(netmapDataKey, string(raw))
	}
	if err != nil {
		httpErr(w, 500, "Не удалось сохранить карту")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// patchNetmap сохраняет положение, название и тип устройств на карте.
func (s *Server) patchNetmap(w http.ResponseWriter, r *http.Request, _ *User) {
	in := map[string]nodeEdit{}
	if err := readJSON(r, &in, 1<<20); err != nil || len(in) == 0 || len(in) > netmap.MaxAddrs*2 {
		httpErr(w, 400, "Не удалось разобрать изменения")
		return
	}
	m := s.netmapData()
	exists := map[string]bool{}
	for _, n := range m.Nodes {
		exists[n.ID] = true
	}
	for id, e := range in {
		if !exists[id] {
			httpErr(w, 404, "Устройства уже нет на карте, обновите страницу")
			return
		}
		if len([]rune(e.Name)) > 100 {
			httpErr(w, 400, "Название до 100 символов")
			return
		}
		if e.Type != "" && !slices.Contains(netmapTypes, e.Type) {
			httpErr(w, 400, "Неизвестный тип устройства")
			return
		}
		for _, v := range []*float64{e.X, e.Y} {
			if v != nil && math.Abs(*v) > 1e6 {
				httpErr(w, 400, "Положение вне карты")
				return
			}
		}
		if (e.X == nil) != (e.Y == nil) {
			httpErr(w, 400, "Не удалось разобрать изменения")
			return
		}
		e.Name, e.Port = strings.TrimSpace(e.Name), strings.TrimSpace(e.Port)
		if e.Parent == id || len(e.Parent) > 200 || len([]rune(e.Port)) > 40 {
			httpErr(w, 400, "Проверьте, к чему подключено устройство")
			return
		}
		if e.Parent == "" {
			e.Port = ""
		}
		in[id] = e
	}
	s.netmap.edits.Lock()
	defer s.netmap.edits.Unlock()
	edits := s.netmapEdits()
	for id, e := range in {
		if e == (nodeEdit{}) {
			delete(edits, id)
			continue
		}
		edits[id] = e
	}
	s.saveNetmapEdits(w, edits)
}

// resetNetmapLayout возвращает автоматическую раскладку, названия и типы остаются.
func (s *Server) resetNetmapLayout(w http.ResponseWriter, _ *http.Request, _ *User) {
	s.netmap.edits.Lock()
	defer s.netmap.edits.Unlock()
	edits := s.netmapEdits()
	for id, e := range edits {
		e.X, e.Y = nil, nil
		if e == (nodeEdit{}) {
			delete(edits, id)
		} else {
			edits[id] = e
		}
	}
	s.saveNetmapEdits(w, edits)
}

func (s *Server) saveNetmapEdits(w http.ResponseWriter, edits map[string]nodeEdit) {
	raw, _ := json.Marshal(edits)
	if err := s.st.SetSetting(netmapEditsKey, string(raw)); err != nil {
		httpErr(w, 500, "Не удалось сохранить карту")
		return
	}
	writeJSON(w, 200, edits)
}

// netmapKnown — устройства Sentra с адресами, по которым их можно узнать на карте.
func (s *Server) netmapKnown(hosts []*Host) []netmap.Known {
	pairs := matchedPVEAgents(hosts)
	merged := map[string]bool{} // агент показан внутри карточки машины Proxmox
	for _, a := range pairs {
		merged[a.ID] = true
	}
	nodes := map[string]string{} // источник/узел → id
	perSource := map[string]int{}
	for _, h := range hosts {
		if isVirtNode(h.Kind) && num(h.Meta, "gone") != 1 {
			name, _ := h.Meta["node"].(string)
			nodes[h.SourceID+"/"+name] = h.ID
			perSource[h.SourceID]++
		}
	}
	urls := map[string]string{}
	if list, err := s.st.PVESources(); err == nil {
		for _, p := range list {
			urls[p.ID] = p.URL
		}
	}
	if list, err := s.st.VMWSources(); err == nil {
		for _, p := range list {
			urls[p.ID] = p.URL
		}
	}
	devs := map[string]*SNMPDevice{}
	if list, err := s.st.SNMPDevices(); err == nil {
		for _, d := range list {
			devs[d.ID] = d
		}
	}
	out := []netmap.Known{}
	for _, h := range hosts {
		if merged[h.ID] || num(h.Meta, "gone") == 1 || h.Kind == kindService || h.Kind == "inet" {
			continue
		}
		k := netmap.Known{ID: h.ID, Name: h.Name, Kind: h.Kind}
		inv := h.Inventory
		if a := pairs[h.ID]; a != nil {
			inv = a.Inventory
		}
		cand := slices.Clone(inv.IPs)
		for _, key := range []string{"ip", "addr"} {
			if v, _ := h.Meta[key].(string); v != "" {
				if host, _, err := net.SplitHostPort(v); err == nil {
					v = host
				}
				cand = append(cand, v)
			}
		}
		if isVirtNode(h.Kind) {
			name, _ := h.Meta["node"].(string)
			cand = append(cand, name) // хосты ESXi часто названы по адресу
			if perSource[h.SourceID] == 1 {
				if u, err := url.Parse(urls[h.SourceID]); err == nil {
					cand = append(cand, u.Hostname())
				}
			}
		}
		for _, v := range cand {
			a, err := netip.ParseAddr(strings.SplitN(v, "/", 2)[0])
			if err == nil && a.Is4() && !a.IsLoopback() && !dockerGateway(a) && !slices.Contains(k.IPs, a.String()) {
				k.IPs = append(k.IPs, a.String())
			}
		}
		if isVirtGuest(h.Kind) {
			name, _ := h.Meta["node"].(string)
			k.ParentID = nodes[h.SourceID+"/"+name]
		}
		if d := devs[h.SourceID]; d != nil && h.Kind == kindSNMP {
			a := d.Auth
			k.SNMP, k.SNMPAddr = &a, d.Addr
		}
		out = append(out, k)
	}
	return out
}

// dockerGateway — служебный адрес моста Docker, одинаковый на всех серверах.
func dockerGateway(a netip.Addr) bool {
	b := a.As4()
	return b[0] == 172 && b[1] >= 17 && b[1] <= 31 && b[2] == 0 && b[3] == 1
}

// suggestNetworks предлагает сети /24, где уже есть знакомые устройства.
func suggestNetworks(known []netmap.Known, self string) []string {
	count := map[string]int{}
	add := func(ip string) {
		a, err := netip.ParseAddr(ip)
		if err != nil {
			return
		}
		p, _ := a.Prefix(24)
		if _, err := netmap.ParseNetworks([]string{p.String()}); err == nil {
			count[p.String()]++
		}
	}
	add(self)
	for _, k := range known {
		for _, ip := range k.IPs {
			add(ip)
		}
	}
	out := make([]string, 0, len(count))
	for n := range count {
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool {
		if count[out[i]] != count[out[j]] {
			return count[out[i]] > count[out[j]]
		}
		return out[i] < out[j]
	})
	return out[:min(len(out), 8)]
}
