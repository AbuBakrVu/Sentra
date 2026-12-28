package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/vmware/govmomi/simulator"

	"sentra/internal/proto"
	"sentra/internal/proxmox"
	"sentra/internal/snmp"
	"sentra/internal/vmware"
)

func viewStatus(t *testing.T, s *Server, id string) string {
	t.Helper()
	h, err := s.st.Host(id)
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.views([]*Host{h})
	if err != nil {
		t.Fatal(err)
	}
	return v[0].Status
}

// Sentra стояла 10 минут: молчали все, и это не простой устройств.
func TestRestartIsNotAnOutage(t *testing.T) {
	st := testStore(t)
	old := time.Now().Add(-10 * time.Minute)
	before := NewEngine(st)
	alive, _, _ := st.RegisterHost(proto.Inventory{Hostname: "alive", MachineID: "a"})
	silent, _, _ := st.RegisterHost(proto.Inventory{Hostname: "silent", MachineID: "b"})
	broken, _, _ := st.RegisterHost(proto.Inventory{Hostname: "broken", MachineID: "c"})
	push(t, st, before, alive, old, 10, 91)
	push(t, st, before, silent, old, 10, 40)
	push(t, st, before, broken, old.Add(-time.Hour), 10, 40)
	h, _ := st.Host(broken)
	before.Eval(h, old) // не отвечал ещё до остановки Sentra
	sw, err := st.UpsertPVEHost("sw", "dev", kindSNMP, "switch", old.Unix(), nil, map[string]any{"addr": "192.0.2.1:161"})
	if err != nil {
		t.Fatal(err)
	}
	ping, _ := json.Marshal(PingResult{State: "up", Checked: time.Now().Unix()})
	st.db.Exec(`UPDATE hosts SET ping_result=? WHERE id=?`, string(ping), sw)

	s := &Server{st: st, eng: NewEngine(st)}
	start := time.Now()
	s.eng.resume(start)
	s.eng.Sweep(start)
	for id, want := range map[string]map[string]int{alive: {"disk:/": 1}, silent: {}, broken: {"offline": 2}, sw: {}} {
		got := openKeys(st, id)
		if len(got) != len(want) {
			t.Errorf("сразу после запуска: есть %v, ждали %v", got, want)
		}
		for k, sev := range want {
			if got[k] != sev {
				t.Errorf("сразу после запуска: есть %v, ждали %v", got, want)
			}
		}
	}
	for id, want := range map[string]string{alive: "waiting", silent: "waiting", sw: "waiting", broken: "offline"} {
		if got := viewStatus(t, s, id); got != want {
			t.Errorf("статус %s, ждали %s", got, want)
		}
	}

	// один ответил, второй так и молчит: через 3 минуты это уже авария
	push(t, st, s.eng, alive, start.Add(time.Minute), 10, 40)
	s.eng.Sweep(start.Add(offlineAfter + time.Second))
	if k := openKeys(st, alive); len(k) != 0 {
		t.Errorf("устройство ответило, проблем быть не должно: %v", k)
	}
	if k := openKeys(st, silent); k["offline"] != 2 {
		t.Errorf("молчащее устройство: ждали аварию, есть %v", k)
	}
}

// sweepingVM — хранилище метрик, во время записи в которое проходит сверка.
func sweepingVM(t *testing.T, s *Server, code *int, calls *int) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		*calls++
		s.eng.Sweep(time.Now())
		w.WriteHeader(*code)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAgentSeenWhenMetricStorageFails(t *testing.T) {
	st := testStore(t)
	s := &Server{st: st, eng: NewEngine(st)}
	code, calls := http.StatusInternalServerError, 0
	s.vm = NewVM(sweepingVM(t, s, &code, &calls).URL)
	id, key, _ := st.RegisterHost(proto.Inventory{Hostname: "srv", MachineID: "m"})
	st.TouchHost(id, time.Now().Add(-10*time.Minute).Unix(), nil, nil)
	body, _ := json.Marshal(proto.MetricsBatch{Timestamp: time.Now().UnixMilli(), Samples: []proto.Sample{{Name: proto.MCPUUsage, Value: 7}}})
	req := httptest.NewRequest("POST", "/api/agent/metrics", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+id+":"+key)
	rec := httptest.NewRecorder()
	s.agentMetrics(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("агент должен узнать, что графики не записаны: %d", rec.Code)
	}
	s.eng.Sweep(time.Now())
	if k := openKeys(st, id); calls != 1 || len(k) != 0 || viewStatus(t, s, id) != "ok" {
		t.Fatalf("агент на связи, а Sentra показывает %s, %v", viewStatus(t, s, id), k)
	}
}

// Общая проверка для опросов: диск заполнен на 91%, проблема открыта один раз
// и переживает следующий опрос, даже если хранилище метрик не работает.
func checkPollKeepsProblems(t *testing.T, s *Server, code *int, calls *int, poll func() error) {
	t.Helper()
	if err := poll(); err != nil {
		t.Fatal(err)
	}
	disks := func() map[int64]bool {
		out := map[int64]bool{}
		ps, _ := s.st.ProblemsSince(0)
		for _, p := range ps {
			if p.Kind == "degraded" && p.ClosedAt == nil {
				out[p.ID] = true
			}
		}
		return out
	}
	was := disks()
	if len(was) == 0 {
		t.Fatal("нет проблемы с диском, проверять нечего")
	}
	*code, *calls = http.StatusInternalServerError, 0
	s.st.db.Exec(`UPDATE hosts SET last_seen=last_seen-600`)
	if err := poll(); err == nil {
		t.Error("об ошибке хранилища нужно сообщить в подключении")
	}
	if *calls != 1 {
		t.Errorf("после первой ошибки хранилища писать дальше незачем: %d попыток", *calls)
	}
	s.eng.Sweep(time.Now())
	now := disks()
	if len(now) != len(was) {
		t.Errorf("проблем с диском было %d, стало %d", len(was), len(now))
	}
	for id := range was {
		if !now[id] {
			t.Errorf("проблема %d закрылась и открылась заново", id)
		}
	}
	ps, _ := s.st.ProblemsSince(0)
	for _, p := range ps {
		if p.Kind == "down" {
			t.Errorf("ложная авария: %s", p.Title)
		}
	}
}

func TestProxmoxPollKeepsProblems(t *testing.T) {
	pve := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api2/json/cluster/resources" {
			w.WriteHeader(404)
			return
		}
		io.WriteString(w, `{"data":[
 {"id":"node/pve1","type":"node","node":"pve1","status":"online","cpu":0.05,"maxcpu":16,"mem":1,"maxmem":4,"uptime":864000},
 {"id":"lxc/101","type":"lxc","node":"pve1","vmid":101,"name":"crm","status":"running","cpu":0.1,"maxcpu":2,"mem":1,"maxmem":4,"disk":91,"maxdisk":100,"uptime":3600}]}`)
	}))
	defer pve.Close()
	st := testStore(t)
	s := &Server{st: st, eng: NewEngine(st), pve: newPVEPoller(), guest: newGuestPoller()}
	code, calls := 204, 0
	s.vm = NewVM(sweepingVM(t, s, &code, &calls).URL)
	id, err := st.AddPVE("Кластер", pve.URL, "sentra@pve!monitor", "x", proxmox.Fingerprint(pve.Certificate()))
	if err != nil {
		t.Fatal(err)
	}
	src, _ := st.PVESource(id)
	checkPollKeepsProblems(t, s, &code, &calls, func() error { return s.collectPVE(context.Background(), src) })
}

func TestVMwarePollKeepsProblems(t *testing.T) {
	m := simulator.ESX()
	defer m.Remove()
	if err := m.Create(); err != nil {
		t.Fatal(err)
	}
	for _, e := range m.Map().All("Datastore") {
		ds := e.(*simulator.Datastore)
		ds.Summary.Capacity, ds.Summary.FreeSpace = 100<<30, 9<<30
	}
	m.Service.TLS = new(tls.Config)
	sim := m.Service.NewServer()
	defer sim.Close()
	st := testStore(t)
	s := &Server{st: st, eng: NewEngine(st), vmw: newVMWPoller()}
	code, calls := 204, 0
	s.vm = NewVM(sweepingVM(t, s, &code, &calls).URL)
	base := "https://" + sim.URL.Host
	pass, _ := sim.URL.User.Password()
	fp, err := vmware.FetchFingerprint(context.Background(), base)
	if err != nil {
		t.Fatal(err)
	}
	id, err := st.AddVMW("ESXi", base, sim.URL.User.Username(), pass, fp, "HostAgent")
	if err != nil {
		t.Fatal(err)
	}
	src, _ := st.VMWSource(id)
	checkPollKeepsProblems(t, s, &code, &calls, func() error { return s.collectVMW(context.Background(), src) })
}

func TestSNMPSeenWhenMetricStorageFails(t *testing.T) {
	st := testStore(t)
	s := &Server{st: st, eng: NewEngine(st), snmp: newSNMPPoller()}
	code, calls := http.StatusInternalServerError, 0
	s.vm = NewVM(sweepingVM(t, s, &code, &calls).URL)
	id, err := st.AddSNMP("Роутер", fakeSNMP(t), snmp.Auth{Version: "2c", Community: "public"})
	if err != nil {
		t.Fatal(err)
	}
	host, err := st.UpsertPVEHost(id, "dev", kindSNMP, "Роутер", time.Now().Add(-10*time.Minute).Unix(), nil, map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	d, _ := st.SNMPDevice(id)
	s.pollSNMP(context.Background(), d)
	s.eng.Sweep(time.Now())
	d, _ = st.SNMPDevice(id)
	if k := openKeys(st, host); calls != 1 || len(k) != 0 || d.LastError != "" || viewStatus(t, s, host) != "ok" {
		t.Fatalf("устройство ответило, а Sentra показывает %s, %v, ошибка %q", viewStatus(t, s, host), k, d.LastError)
	}
}
