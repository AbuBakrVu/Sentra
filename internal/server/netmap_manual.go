package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"sentra/internal/netmap"
)

// Устройства, которые человек добавил на карту сам. Их адреса проверяются при
// каждом сканировании, даже если не входят в указанные сети.

const (
	netmapManualKey = "netmap_manual"
	netmapManualMax = 500
)

func (s *Server) netmapManual() []string {
	out := []string{}
	json.Unmarshal([]byte(s.st.Setting(netmapManualKey)), &out)
	return out
}

func (s *Server) setNetmapManual(ips []string) error {
	raw, _ := json.Marshal(ips)
	return s.st.SetSetting(netmapManualKey, string(raw))
}

// probeNetmapDevice проверяет один адрес. С add — ещё и оставляет его на карте
// навсегда, без add — обновляет сведения об устройстве, которое на ней уже есть.
func (s *Server) probeNetmapDevice(w http.ResponseWriter, r *http.Request, u *User) {
	var in struct {
		IP  string `json:"ip"`
		Add bool   `json:"add"`
	}
	if err := readJSON(r, &in, 1024); err != nil {
		httpErr(w, 400, "Проверьте адрес")
		return
	}
	a, err := netip.ParseAddr(strings.TrimSpace(in.IP))
	if err != nil || !a.Is4() || a.IsMulticast() || a.IsUnspecified() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.String() == "255.255.255.255" {
		httpErr(w, 400, "Укажите IPv4-адрес одного устройства, например 192.168.1.10")
		return
	}
	ip := a.String()
	busy := func() bool {
		s.netmap.mu.Lock()
		defer s.netmap.mu.Unlock()
		return s.netmap.state.Running
	}
	if busy() {
		httpErr(w, 409, "Идёт сканирование сети. Дождитесь его окончания")
		return
	}
	cfg, err := s.netmapScanConfig(s.netmapConfig())
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	cfg.Extra = []string{ip}
	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()
	devices, err := s.netmap.scan(ctx, cfg, func(string, int, int) {})
	if err != nil {
		httpErr(w, 504, "Проверка адреса не завершилась, попробуйте ещё раз")
		return
	}

	// за каким портом стоит адрес, спрашиваем у коммутаторов сейчас, а не у
	// прошлого сканирования: проверка только что заставила устройство отозваться
	rctx, stop := context.WithTimeout(r.Context(), 20*time.Second)
	switches := s.netmap.read(rctx, cfg, s.netmapData())
	stop()

	s.netmap.edits.Lock()
	defer s.netmap.edits.Unlock()
	if busy() { // сканирование запустили, пока мы проверяли адрес
		httpErr(w, 409, "Идёт сканирование сети. Дождитесь его окончания")
		return
	}
	m := s.netmapData()
	if m.Scanned == 0 && len(m.Nodes) == 0 {
		m = netmap.Build(nil, nil, nil)
		m.Scanned = time.Now().Unix()
	}
	onMap := slices.ContainsFunc(m.Nodes, func(n *netmap.Node) bool { return n.IP == ip || slices.Contains(n.IPs, ip) })
	if !in.Add && !onMap {
		httpErr(w, 404, "Устройства уже нет на карте, обновите страницу")
		return
	}
	hidden := s.netmapHidden()
	if in.Add && !u.can(roleAdmin) {
		// ниже адрес может оказаться и новым устройством, но тогда он не скрыт
		if n := m.At(ip); n != nil && slices.Contains(hiddenIDs(m, hidden), n.ID) {
			httpErr(w, 403, "Это устройство удалил с карты администратор, вернуть его может только он")
			return
		}
	}
	n, placed := m.Insert(ip, m.Around(ip, devices, switches, cfg.Known))
	if in.Add {
		list := s.netmapManual()
		if !slices.Contains(list, ip) {
			if len(list) >= netmapManualMax {
				httpErr(w, 400, "Вручную можно добавить не больше 500 устройств. Для остальных запустите сканирование сети")
				return
			}
			if err := s.setNetmapManual(append(list, ip)); err != nil {
				httpErr(w, 500, "Не удалось сохранить карту")
				return
			}
		}
		n.Manual = true
		if err := s.showNetmapNodes(hidden, n); err != nil {
			httpErr(w, 500, "Не удалось сохранить карту")
			return
		}
	}
	raw, err := json.Marshal(m)
	if err == nil {
		err = s.st.SetSetting(netmapDataKey, string(raw))
	}
	if err != nil {
		log.Printf("карта сети: %v", err)
		httpErr(w, 500, "Не удалось сохранить карту")
		return
	}
	out := map[string]any{"id": n.ID, "name": n.Name, "existed": onMap, "alive": len(devices) > 0}
	if to, port := m.Place(n); placed && to != nil {
		name := to.Name
		if name == "" {
			name = to.IP
		}
		out["place"] = map[string]string{"name": name, "port": port}
	}
	writeJSON(w, 200, out)
}
