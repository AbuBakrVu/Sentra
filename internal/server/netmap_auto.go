package server

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"sentra/internal/netmap"
	"sentra/internal/snmp"
)

// Автоматика карты сети: сканирование по расписанию и поиск сетей у
// маршрутизаторов.

const (
	netmapNextKey = "netmap_next" // время следующего запуска, unix
	netmapGrace   = time.Hour     // насколько позже назначенного ещё можно начать
)

// netmapSchedule — когда обновлять карту. Время — по часам сервера.
type netmapSchedule struct {
	Mode     string `json:"mode"`            // interval, weekdays, пусто — только вручную
	Every    int    `json:"every,omitempty"` // interval: каждые N…
	Unit     string `json:"unit,omitempty"`  // hour, day, week, month
	Days     []int  `json:"days,omitempty"`  // weekdays: 1 — понедельник, 7 — воскресенье
	Minute   int    `json:"minute"`          // минут от полуночи; для hour не нужно
	MonthDay int    `json:"month_day,omitempty"`
}

var netmapUnitMax = map[string]int{"hour": 720, "day": 365, "week": 52, "month": 12}

func (c *netmapSchedule) validate() error {
	if c.Minute < 0 || c.Minute >= 24*60 {
		return errors.New("Проверьте время запуска")
	}
	switch c.Mode {
	case "":
		*c = netmapSchedule{}
	case "interval":
		limit, ok := netmapUnitMax[c.Unit]
		if !ok || c.Every < 1 || c.Every > limit {
			return errors.New("Проверьте промежуток: до 720 часов, 365 дней, 52 недель или 12 месяцев")
		}
		c.Days = nil
	case "weekdays":
		slices.Sort(c.Days)
		c.Days = slices.Compact(c.Days)
		if len(c.Days) == 0 || c.Days[0] < 1 || c.Days[len(c.Days)-1] > 7 {
			return errors.New("Выберите хотя бы один день недели")
		}
		c.Every, c.Unit = 0, ""
	default:
		return errors.New("Проверьте расписание")
	}
	return nil
}

func (c netmapSchedule) at(day time.Time) time.Time {
	return time.Date(day.Year(), day.Month(), day.Day(), c.Minute/60, c.Minute%60, 0, 0, day.Location())
}

// after — запуск, который следует за моментом from; ноль — расписания нет.
func (c netmapSchedule) after(from time.Time) time.Time {
	switch {
	case c.Mode == "weekdays" && len(c.Days) > 0:
		for d := range 8 {
			t := c.at(from.AddDate(0, 0, d))
			if t.After(from) && slices.Contains(c.Days, (int(t.Weekday())+6)%7+1) {
				return t
			}
		}
	case c.Mode == "interval" && c.Every > 0:
		switch c.Unit {
		case "hour":
			return from.Add(time.Duration(c.Every) * time.Hour)
		case "day":
			return c.at(from.AddDate(0, 0, c.Every))
		case "week":
			return c.at(from.AddDate(0, 0, 7*c.Every))
		case "month":
			// 31-е число в коротком месяце — последний его день, а не начало следующего
			day := c.MonthDay
			if day == 0 {
				day = from.Day()
			}
			first := time.Date(from.Year(), from.Month()+time.Month(c.Every), 1, 0, 0, 0, 0, from.Location())
			last := first.AddDate(0, 1, -1).Day()
			return c.at(first.AddDate(0, 0, min(day, last)-1))
		}
	}
	return time.Time{}
}

// nearest — ближайший подходящий запуск, когда свой срок уже прошёл: сервер
// был выключен. Раз в месяц не должно превращаться в раз в два.
func (c netmapSchedule) nearest(now time.Time) time.Time {
	if c.Mode != "interval" {
		return c.after(now)
	}
	if c.Unit == "hour" {
		return now
	}
	if t := c.at(now); t.After(now) {
		return t
	}
	return c.at(now.AddDate(0, 0, 1))
}

func (s *Server) netmapNext() int64 {
	n, _ := strconv.ParseInt(s.st.Setting(netmapNextKey), 10, 64)
	return n
}

func (s *Server) setNetmapNext(t time.Time) error {
	v := ""
	if !t.IsZero() {
		v = strconv.FormatInt(t.Unix(), 10)
	}
	return s.st.SetSetting(netmapNextKey, v)
}

func (s *Server) scheduleNetmap(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		s.autoNetmap(time.Now())
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// autoNetmap запускает сканирование, если подошёл срок.
func (s *Server) autoNetmap(now time.Time) bool {
	s.netmap.sched.Lock()
	defer s.netmap.sched.Unlock()
	cfg := s.netmapConfig()
	if cfg.Schedule.Mode == "" || len(cfg.Networks) == 0 {
		return false
	}
	next := time.Unix(s.netmapNext(), 0)
	switch late := now.Sub(next); {
	case next.Unix() == 0:
		s.setNetmapNext(cfg.Schedule.after(now))
		return false
	case late < 0:
		return false
	case late > netmapGrace:
		if next = cfg.Schedule.nearest(now); next.After(now) {
			s.setNetmapNext(next)
			return false
		}
	}
	nets, err := netmap.ParseNetworks(cfg.Networks)
	if err != nil {
		return false
	}
	if err := s.beginNetmap(cfg, nets); err != nil {
		log.Printf("карта сети: запуск по расписанию: %v", err) // повторим через минуту
		return false
	}
	s.setNetmapNext(cfg.Schedule.after(now))
	log.Printf("карта сети: сканирование по расписанию")
	return true
}

func (s *Server) putNetmapSchedule(w http.ResponseWriter, r *http.Request, _ *User) {
	var in netmapSchedule
	if err := readJSON(r, &in, 1024); err != nil {
		httpErr(w, 400, "Проверьте расписание")
		return
	}
	if err := in.validate(); err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	s.netmap.sched.Lock()
	defer s.netmap.sched.Unlock()
	cfg := s.netmapConfig()
	if in.Mode != "" && len(cfg.Networks) == 0 {
		httpErr(w, 400, "Сначала просканируйте сеть один раз вручную")
		return
	}
	now := time.Now()
	// промежуток в днях и больше считаем от последнего сканирования
	from := now
	if last := s.netmapData().Scanned; last > 0 && in.Mode == "interval" && in.Unit != "hour" {
		from = time.Unix(last, 0)
	}
	in.MonthDay = 0
	if in.Unit == "month" {
		in.MonthDay = from.Day()
	}
	next := in.after(from)
	if in.Mode != "" && !next.After(now) {
		next = in.nearest(now)
	}
	cfg.Schedule = in
	if s.saveNetmapConfig(cfg) != nil || s.setNetmapNext(next) != nil {
		httpErr(w, 500, "Не удалось сохранить расписание")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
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
			// шлюз может понимать только SNMPv1
			var sys snmp.System
			var list []snmp.RouterNet
			auth, err := snmp.Detect(ctx, t.addr, t.auth)
			if err == nil {
				sys, list, err = snmp.ReadNetworks(ctx, t.addr, auth)
			}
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
