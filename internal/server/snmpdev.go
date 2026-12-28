package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"sentra/internal/proto"
	"sentra/internal/snmp"
)

// Опрос SNMP-устройств (межсетевые экраны, маршрутизаторы, коммутаторы)
// раз в 30 секунд. Скорость интерфейсов и загрузку CPU по сырым счётчикам
// считаем по разнице с прошлым опросом, поэтому держим его в памяти.

const kindSNMP = "snmp"

type snmpPrev struct {
	at     time.Time
	cpu    *snmp.CPURaw
	uptime float64
	ifs    map[int]snmp.Iface
}

type snmpPoller struct {
	mu   sync.Mutex
	prev map[string]*snmpPrev
	kick chan string
}

func newSNMPPoller() *snmpPoller {
	return &snmpPoller{prev: map[string]*snmpPrev{}, kick: make(chan string, 8)}
}

func (s *Server) startSNMP(ctx context.Context) {
	go func() {
		t := time.NewTicker(pvePollEvery)
		defer t.Stop()
		s.pollAllSNMP(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.pollAllSNMP(ctx)
			case id := <-s.snmp.kick:
				if d, err := s.st.SNMPDevice(id); err == nil {
					s.pollSNMP(ctx, d)
				}
			}
		}
	}()
}

func (s *Server) pollAllSNMP(ctx context.Context) {
	devs, err := s.st.SNMPDevices()
	if err != nil {
		log.Printf("snmp: список устройств: %v", err)
		return
	}
	sem := make(chan struct{}, 16) // десятки коммутаторов не опрашиваем все разом
	var wg sync.WaitGroup
	for _, d := range devs {
		wg.Add(1)
		sem <- struct{}{}
		go func(d *SNMPDevice) {
			defer func() { <-sem; wg.Done() }()
			s.pollSNMP(ctx, d)
		}(d)
	}
	wg.Wait()
}

func (s *Server) pollSNMP(ctx context.Context, d *SNMPDevice) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	if err := s.collectSNMP(ctx, d); err != nil {
		if err.Error() != d.LastError {
			log.Printf("snmp %s (%s): %v", d.Name, d.Addr, err)
		}
		s.st.SNMPResult(d.ID, false, err.Error())
		// last_seen не обновляем: через 3 минуты молчания откроется «Нет ответа по SNMP»
	}
}

// vendorByOID — производитель по sysObjectID (номер организации в IANA).
var vendorByOID = map[string]string{
	"9": "Cisco", "2011": "Huawei", "14988": "MikroTik", "4526": "Netgear", "11863": "TP-Link",
	"171": "D-Link", "25506": "HPE", "11": "HP", "2636": "Juniper", "12356": "Fortinet",
	"25461": "Palo Alto", "6876": "VMware", "6574": "Synology", "24681": "QNAP", "41112": "Ubiquiti",
	"8072": "Linux", "311": "Microsoft", "674": "Dell", "232": "HPE", "1916": "Extreme",
	"30065": "Arista", "27282": "Eltex", "35265": "Eltex", "45956": "UserGate", "3375": "F5",
}

// productOf — продукт по описанию системы: межсетевые экраны на Linux
// (Ideco, UserGate) отдают sysObjectID от net-snmp, и по нему видно только «Linux».
func productOf(descr, objectID string) string {
	d := strings.ToLower(descr)
	for _, p := range []struct{ key, name string }{
		{"ideco", "Ideco NGFW"}, {"usergate", "UserGate"}, {"routeros", "MikroTik"}, {"pfsense", "pfSense"},
		{"opnsense", "OPNsense"}, {"synology", "Synology"}, {"proxmox", "Proxmox"}, {"kerio", "Kerio Control"},
		{"continent", "Континент"}, {"vipnet", "ViPNet"}, {"eltex", "Eltex"}, {"keenetic", "Keenetic"},
	} {
		if strings.Contains(d, p.key) {
			return p.name
		}
	}
	return vendorOf(objectID)
}

func vendorOf(objectID string) string {
	p := strings.TrimPrefix(objectID, ".")
	if !strings.HasPrefix(p, "1.3.6.1.4.1.") {
		return ""
	}
	num, _, _ := strings.Cut(strings.TrimPrefix(p, "1.3.6.1.4.1."), ".")
	return vendorByOID[num]
}

func (s *Server) collectSNMP(ctx context.Context, d *SNMPDevice) error {
	snap, err := snmp.Poll(ctx, d.Addr, d.Auth)
	if err != nil {
		return err
	}
	now := time.Now()

	s.snmp.mu.Lock()
	prev := s.snmp.prev[d.ID]
	cur := &snmpPrev{at: now, cpu: snap.CPURaw, uptime: snap.Uptime, ifs: map[int]snmp.Iface{}}
	s.snmp.prev[d.ID] = cur
	s.snmp.mu.Unlock()
	dt := 0.0
	if prev != nil && (snap.Uptime == 0 || snap.Uptime >= prev.uptime) {
		dt = now.Sub(prev.at).Seconds()
	}

	var samples []proto.Sample
	add := func(n string, v float64, kv ...string) {
		var l map[string]string
		if len(kv) == 2 {
			l = map[string]string{kv[0]: kv[1]}
		}
		samples = append(samples, proto.Sample{Name: n, Labels: l, Value: v})
	}
	switch {
	case snap.CPU >= 0:
		add(proto.MCPUUsage, round2(min(100, snap.CPU)))
	case snap.CPURaw != nil && prev != nil && prev.cpu != nil && snap.CPURaw.Total > prev.cpu.Total:
		add(proto.MCPUUsage, pct(snap.CPURaw.Busy-prev.cpu.Busy, snap.CPURaw.Total-prev.cpu.Total))
	}
	if snap.Uptime > 0 {
		add(proto.MUptime, snap.Uptime)
	}
	if snap.Load1 >= 0 {
		add(proto.MLoad1, snap.Load1)
	}
	if snap.MemTotal > 0 {
		add(proto.MMemTotal, snap.MemTotal)
		add(proto.MMemUsed, snap.MemUsed)
		add(proto.MMemUsedPct, pct(snap.MemUsed, snap.MemTotal))
	}
	for _, dk := range snap.Disks {
		add(proto.MFsUsedPct, pct(dk.Used, dk.Total), "mount", dk.Mount)
		add(proto.MFsFree, dk.Total-dk.Used, "mount", dk.Mount)
		add(proto.MFsTotal, dk.Total, "mount", dk.Mount)
	}

	// интерфейсы, которые хоть раз были подняты: за ними следим (см. problems.go)
	old, _ := s.st.SNMPHostMeta(d.ID)
	watched := map[string]bool{}
	if w, ok := old["if_watch"].([]any); ok {
		for _, x := range w {
			if n, ok := x.(string); ok {
				watched[n] = true
			}
		}
	}
	nameCounts := make(map[string]int, len(snap.Ifaces))
	for _, f := range snap.Ifaces {
		nameCounts[f.Name]++
	}
	ifaces := make([]map[string]any, 0, len(snap.Ifaces))
	for _, f := range snap.Ifaces {
		cur.ifs[f.Index] = f
		up, adminUp := f.OperStatus == 1, f.AdminStatus == 1
		item := map[string]any{
			"index": f.Index, "name": f.Name, "alias": f.Alias, "mac": f.MAC, "physical": f.Physical,
			"up": up, "admin_up": adminUp, "oper_status": f.OperStatus, "admin_status": f.AdminStatus, "speed": f.Speed,
		}
		if f.HardwareName != "" {
			item["hardware_name"] = f.HardwareName
		}
		label := f.Name
		if nameCounts[label] > 1 {
			label = fmt.Sprintf("%s (#%d)", f.Name, f.Index)
			item["traffic_label"] = label
		}
		if up && adminUp {
			watched[f.Name] = true
		}
		if f.AdminStatus == 2 {
			delete(watched, f.Name) // порт выключили намеренно — больше не следим
		}
		if dt > 0 {
			if rx, tx, ok := snmpIfaceRates(prev.ifs[f.Index], f, dt); ok {
				item["rx"], item["tx"] = rx, tx
				if up || f.Physical {
					add(proto.MNetRx, rx, "iface", label)
					add(proto.MNetTx, tx, "iface", label)
				}
			}
		}
		ifaces = append(ifaces, item)
	}
	wl := make([]string, 0, len(watched))
	for n := range watched {
		wl = append(wl, n)
	}
	sort.Strings(wl)

	name := d.Name
	if name == "" {
		name = snap.Name
	}
	meta := map[string]any{
		"pve_name": name, "addr": d.Addr, "snmp_version": d.Auth.Version,
		"sys_name": snap.Name, "sys_descr": snap.Descr, "location": snap.Location, "contact": snap.Contact,
		"object_id": snap.ObjectID, "vendor": productOf(snap.Descr, snap.ObjectID), "uptime": snap.Uptime,
		"ifaces": ifaces, "if_watch": wl,
	}
	if snap.MemTotal > 0 {
		meta["maxmem"] = snap.MemTotal
	}
	id, err := s.st.UpsertPVEHost(d.ID, "dev", kindSNMP, name, now.Unix(), summarize(samples), meta)
	if err != nil {
		return err
	}
	if h, err := s.st.Host(id); err == nil {
		s.eng.Eval(h, now)
	}
	if len(samples) > 0 {
		if err := s.vm.importAll(ctx, now.UnixMilli(), []hostSamples{{id, samples}}); err != nil {
			log.Printf("snmp %s: метрики не сохранены: %v", d.Name, err) // само устройство ответило
		}
	}
	s.st.SNMPResult(d.ID, true, "")
	return nil
}

func snmpIfaceRates(prev, cur snmp.Iface, dt float64) (rx, tx float64, ok bool) {
	if !prev.Counters || !cur.Counters || prev.HC != cur.HC || prev.Discontinuity != cur.Discontinuity ||
		prev.Name != cur.Name || prev.MAC != cur.MAC {
		return 0, 0, false
	}
	const wrap = 1 << 32
	limit := max(prev.Speed, cur.Speed) / 8 * dt
	delta := func(a, b uint64) (uint64, bool) {
		if b >= a {
			return b - a, true
		}
		if !cur.HC && limit > 0 && limit < wrap && float64(wrap-a+b) <= limit {
			return wrap - a + b, true
		}
		return 0, false
	}
	in, inOK := delta(prev.In, cur.In)
	out, outOK := delta(prev.Out, cur.Out)
	return round2(float64(in) / dt), round2(float64(out) / dt), inOK && outOK
}

// ---------- API ----------

const snmpPortNamesPrefix = "snmp-port-names:"

func (s *Server) putSNMPPortNames(w http.ResponseWriter, r *http.Request, _ *User) {
	h, err := s.st.Host(r.PathValue("id"))
	if err != nil || h.Kind != kindSNMP {
		httpErr(w, 404, "устройство SNMP не найдено")
		return
	}
	names := map[string]string{}
	if err := readJSON(r, &names, 64<<10); err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	if names == nil {
		httpErr(w, 400, "укажите список имён портов")
		return
	}
	for key, name := range names {
		port := wanPort(h, key)
		if port["physical"] != true {
			httpErr(w, 400, fmt.Sprintf("физический порт %q не найден", key))
			return
		}
		name = strings.TrimSpace(name)
		if name == "" || len([]rune(name)) > 80 {
			httpErr(w, 400, "аппаратное имя порта должно содержать от 1 до 80 символов")
			return
		}
		names[key] = name
	}
	raw, _ := json.Marshal(names)
	if err := s.st.SetSetting(snmpPortNamesPrefix+h.ID, string(raw)); err != nil {
		httpErr(w, 500, "не удалось сохранить имена портов")
		return
	}
	writeJSON(w, 200, names)
}

type snmpIn struct {
	Name      string `json:"name"`
	Addr      string `json:"addr"`
	Version   string `json:"version"`
	Community string `json:"community"`
	User      string `json:"user"`
	AuthProto string `json:"auth_proto"`
	AuthPass  string `json:"auth_pass"`
	PrivProto string `json:"priv_proto"`
	PrivPass  string `json:"priv_pass"`
}

func (in snmpIn) auth() snmp.Auth {
	v := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(in.Version)), "v")
	if v == "2" {
		v = "2c"
	}
	return snmp.Auth{Version: v, Community: in.Community, User: strings.TrimSpace(in.User),
		AuthProto: strings.ToUpper(strings.TrimSpace(in.AuthProto)), AuthPass: in.AuthPass,
		PrivProto: strings.ToUpper(strings.TrimSpace(in.PrivProto)), PrivPass: in.PrivPass}
}

func (s *Server) listSNMP(w http.ResponseWriter, r *http.Request, _ *User) {
	ds, err := s.st.SNMPDevices()
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, ds)
}

func (s *Server) addSNMP(w http.ResponseWriter, r *http.Request, _ *User) {
	var in snmpIn
	if err := readJSON(r, &in, 8192); err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	addr, err := snmp.NormalizeAddr(in.Addr)
	if err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	a := in.auth()
	if err := a.Validate(); err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	// второе такое же устройство начало бы историю с нуля
	if old, err := s.st.SNMPByAddr(addr); err == nil {
		writeJSON(w, http.StatusConflict, map[string]string{"code": "snmp_exists", "id": old.ID, "name": old.Name,
			"error": "Это устройство уже подключено: «" + old.Name + "». Обновите ему доступ, история сохранится"})
		return
	}
	name := strings.TrimSpace(in.Name)
	if len([]rune(name)) > 100 {
		httpErr(w, 400, "название до 100 символов")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	a, sys, err := snmp.Probe(ctx, addr, a)
	if err != nil {
		httpErr(w, 502, err.Error())
		return
	}
	if name == "" {
		name = sys.Name
	}
	if name == "" {
		name = addr
	}
	id, err := s.st.AddSNMP(name, addr, a)
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	// запись появляется на обзоре сразу, данные — после первого опроса
	s.st.UpsertPVEHost(id, "dev", kindSNMP, name, time.Now().Unix(), nil, map[string]any{
		"pve_name": name, "addr": addr, "snmp_version": a.Version, "sys_name": sys.Name, "sys_descr": sys.Descr,
		"object_id": sys.ObjectID, "vendor": productOf(sys.Descr, sys.ObjectID)})
	select {
	case s.snmp.kick <- id:
	default:
	}
	log.Printf("добавлено SNMP-устройство %s (%s), v%s %s/%s", name, addr, a.Version, a.AuthProto, a.PrivProto)
	writeJSON(w, 200, map[string]any{"id": id, "name": name, "descr": sys.Descr, "version": a.Version,
		"auth_proto": a.AuthProto, "priv_proto": a.PrivProto})
}

// updateSNMP меняет адрес или доступ: новые параметры сначала проверяются.
func (s *Server) updateSNMP(w http.ResponseWriter, r *http.Request, _ *User) {
	d, err := s.st.SNMPDevice(r.PathValue("id"))
	if err != nil {
		httpErr(w, 404, "устройство не найдено")
		return
	}
	var in snmpIn
	if err := readJSON(r, &in, 8192); err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	addr := d.Addr
	if strings.TrimSpace(in.Addr) != "" {
		if addr, err = snmp.NormalizeAddr(in.Addr); err != nil {
			httpErr(w, 400, err.Error())
			return
		}
	}
	// при прежнем адресе не мешаем: так чинят старую запись, если рядом уже
	// завели вторую для того же устройства
	if addr != d.Addr {
		if old, err := s.st.SNMPByAddr(addr); err == nil && old.ID != d.ID {
			httpErr(w, http.StatusConflict, "По этому адресу уже подключено другое устройство: «"+old.Name+"»")
			return
		}
	}
	a := in.auth()
	if err := a.Validate(); err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	if a, _, err = snmp.Probe(ctx, addr, a); err != nil {
		httpErr(w, 502, err.Error())
		return
	}
	if err := s.st.UpdateSNMPAuth(d.ID, addr, a); err != nil {
		httpErr(w, 500, "Не удалось сохранить доступ")
		return
	}
	log.Printf("изменён доступ SNMP-устройства %s (%s), v%s %s/%s", d.Name, addr, a.Version, a.AuthProto, a.PrivProto)
	select {
	case s.snmp.kick <- d.ID:
	default:
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) deleteSNMP(w http.ResponseWriter, r *http.Request, _ *User) {
	id := r.PathValue("id")
	if err := s.st.DeleteSNMP(id); err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	s.snmp.mu.Lock()
	delete(s.snmp.prev, id)
	s.snmp.mu.Unlock()
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// snmpIfaceProblems: интерфейс, который работал, упал при включённом порте —
// предупреждение. Порты, которые никогда не поднимались (пустые разъёмы
// коммутатора), и выключенные администратором не трогаем.
func snmpIfaceProblems(h *Host, want map[string]desired) {
	watched := map[string]bool{}
	if w, ok := h.Meta["if_watch"].([]any); ok {
		for _, x := range w {
			if n, ok := x.(string); ok {
				watched[n] = true
			}
		}
	}
	ifs, _ := h.Meta["ifaces"].([]any)
	for _, raw := range ifs {
		f, _ := raw.(map[string]any)
		name, _ := f["name"].(string)
		up, _ := f["up"].(bool)
		adminUp, _ := f["admin_up"].(bool)
		if name == "" || up || !adminUp || !watched[name] {
			continue
		}
		t := "Интерфейс " + name + " не на связи"
		if al, _ := f["alias"].(string); al != "" && al != name {
			t = "Интерфейс " + name + " (" + al + ") не на связи"
		}
		want["if:"+name] = desired{"degraded", 1, t, 0}
	}
}
