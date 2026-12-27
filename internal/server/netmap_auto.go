package server

import (
	"context"
	"log"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"sentra/internal/netmap"
	"sentra/internal/snmp"
)

// Автоматика карты сети: сканирование по расписанию и поиск сетей у
// маршрутизаторов.

const netmapAutoKey = "netmap_last_auto" // дата последнего запуска по расписанию

// nextNetmap — ближайшее время запуска по часам сервера; ноль — расписания нет.
func nextNetmap(cfg netmapConfig, now time.Time) time.Time {
	if len(cfg.Networks) == 0 || cfg.Schedule != "daily" && cfg.Schedule != "weekly" {
		return time.Time{}
	}
	t := time.Date(now.Year(), now.Month(), now.Day(), cfg.Hour, 0, 0, 0, now.Location())
	for !t.After(now) || cfg.Schedule == "weekly" && t.Weekday() != time.Monday {
		t = t.AddDate(0, 0, 1)
	}
	return t
}

func (s *Server) scheduleNetmap(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			s.autoNetmap(now)
		}
	}
}

// autoNetmap запускает сканирование, если наступил назначенный час. Пропущенный
// запуск (сервер был выключен) не догоняем, дождёмся следующего.
func (s *Server) autoNetmap(now time.Time) bool {
	cfg := s.netmapConfig()
	if cfg.Schedule != "daily" && cfg.Schedule != "weekly" || now.Hour() != cfg.Hour ||
		cfg.Schedule == "weekly" && now.Weekday() != time.Monday {
		return false
	}
	day := now.Format(time.DateOnly)
	if s.st.Setting(netmapAutoKey) == day {
		return false
	}
	nets, err := netmap.ParseNetworks(cfg.Networks)
	if err != nil {
		return false
	}
	if err := s.beginNetmap(cfg, nets); err != nil {
		log.Printf("карта сети: запуск по расписанию: %v", err)
		return false
	}
	s.st.SetSetting(netmapAutoKey, day)
	log.Printf("карта сети: сканирование по расписанию")
	return true
}

func (s *Server) putNetmapSchedule(w http.ResponseWriter, r *http.Request, _ *User) {
	var in struct {
		Schedule string `json:"schedule"`
		Hour     int    `json:"hour"`
	}
	if err := readJSON(r, &in, 1024); err != nil || in.Hour < 0 || in.Hour > 23 ||
		in.Schedule != "" && in.Schedule != "daily" && in.Schedule != "weekly" {
		httpErr(w, 400, "Проверьте расписание")
		return
	}
	cfg := s.netmapConfig()
	if in.Schedule != "" && len(cfg.Networks) == 0 {
		httpErr(w, 400, "Сначала просканируйте сеть один раз вручную")
		return
	}
	now := time.Now()
	cfg.Schedule, cfg.Hour = in.Schedule, in.Hour
	if s.saveNetmapConfig(cfg) != nil {
		httpErr(w, 500, "Не удалось сохранить расписание")
		return
	}
	// выбранный час уже идёт: первый запуск — в следующий раз, как показано на странице
	last := ""
	if now.Hour() == in.Hour {
		last = now.Format(time.DateOnly)
	}
	s.st.SetSetting(netmapAutoKey, last)
	out := map[string]int64{"next": 0}
	if t := nextNetmap(cfg, now); !t.IsZero() {
		out["next"] = t.Unix()
	}
	writeJSON(w, 200, out)
}

// findNetworks спрашивает сети у маршрутизатора по адресу, а если адрес не
// указан — у всех подключённых к Sentra устройств SNMP.
func (s *Server) findNetworks(w http.ResponseWriter, r *http.Request, _ *User) {
	var in struct {
		Addr      string `json:"addr"`
		Community string `json:"community"`
	}
	if err := readJSON(r, &in, 1024); err != nil {
		httpErr(w, 400, "Проверьте адрес")
		return
	}
	type target struct {
		name, addr string
		auth       snmp.Auth
	}
	var targets []target
	devs, err := s.st.SNMPDevices()
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	community := strings.TrimSpace(in.Community)
	if in.Addr = strings.TrimSpace(in.Addr); in.Addr == "" {
		for _, d := range devs {
			targets = append(targets, target{d.Name, d.Addr, d.Auth})
		}
		if len(targets) == 0 {
			httpErr(w, 400, "Укажите адрес шлюза: подключённых по SNMP устройств в Sentra пока нет")
			return
		}
	} else {
		a, err := netip.ParseAddr(in.Addr)
		if err != nil || !a.Is4() || !netmap.Internal(a) {
			httpErr(w, 400, "Укажите внутренний IPv4-адрес шлюза, например 192.168.1.1")
			return
		}
		for _, d := range devs {
			if host, _, _ := net.SplitHostPort(d.Addr); host == a.String() && community == "" {
				targets = append(targets, target{d.Name, d.Addr, d.Auth})
			}
		}
		if len(targets) == 0 {
			if community == "" {
				community = s.netmapConfig().Community
			}
			if community == "" {
				httpErr(w, 400, "Укажите SNMP Community: без него шлюз не ответит")
				return
			}
			targets = []target{{a.String(), net.JoinHostPort(a.String(), "161"), snmp.Auth{Version: "2c", Community: community}}}
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	found := map[netip.Prefix]netmap.FoundNet{}
	var firstErr error
	ok := false
	for _, t := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sys, list, err := snmp.ReadNetworks(ctx, t.addr, t.auth)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return
			}
			ok = true
			name := t.name
			if sys.Name != "" {
				name = sys.Name
			}
			for _, n := range list {
				if !netmap.Usable(n.Prefix) {
					continue
				}
				// адрес на интерфейсе говорит о сети больше, чем маршрут
				if old, dup := found[n.Prefix]; dup && (old.Iface != "" || n.Iface == "") {
					continue
				}
				found[n.Prefix] = netmap.FoundNet{Network: n.Prefix.String(), Iface: n.Iface, From: name, TooBig: netmap.TooBig(n.Prefix)}
			}
		}()
	}
	wg.Wait()
	if !ok {
		httpErr(w, 502, "Не получилось узнать сети: "+firstErr.Error())
		return
	}
	keys := make([]netip.Prefix, 0, len(found))
	for p := range found {
		keys = append(keys, p)
	}
	sort.Slice(keys, func(i, j int) bool {
		if c := keys[i].Addr().Compare(keys[j].Addr()); c != 0 {
			return c < 0
		}
		return keys[i].Bits() < keys[j].Bits()
	})
	out := []netmap.FoundNet{}
	for _, p := range keys[:min(len(keys), 200)] {
		out = append(out, found[p])
	}
	writeJSON(w, 200, map[string]any{"networks": out})
}
