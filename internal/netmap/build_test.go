package netmap

import (
	"net/netip"
	"slices"
	"testing"

	"sentra/internal/snmp"
)

func fdb(port string, macs ...string) (out []snmp.FDBEntry) {
	for _, m := range macs {
		out = append(out, snmp.FDBEntry{MAC: m, Port: port})
	}
	return out
}

func find(t *testing.T, m *Map, a, b string) *Link {
	t.Helper()
	for _, l := range m.Links {
		if l.A == a && l.B == b || l.A == b && l.B == a {
			return l
		}
	}
	t.Fatalf("нет связи %s — %s", a, b)
	return nil
}

func node(t *testing.T, m *Map, id string) *Node {
	t.Helper()
	for _, n := range m.Nodes {
		if n.ID == id {
			return n
		}
	}
	t.Fatalf("нет устройства %s", id)
	return nil
}

const (
	mGW, mCore, mAcc            = "02:00:00:00:00:01", "02:00:00:00:00:02", "02:00:00:00:00:03"
	mPC1, mPC2, mPC3, mPVE, mVM = "02:00:00:00:01:01", "02:00:00:00:01:02", "02:00:00:00:01:03", "02:00:00:00:01:04", "bc:24:11:00:00:01"
)

func network() []*Device {
	return []*Device{
		{IP: "10.0.0.1", Alive: true, HasSNMP: true, Topology: &snmp.Topology{System: snmp.System{Name: "gw", Descr: "RouterOS RB4011"},
			MACs: []string{mGW}, IPs: []string{"10.0.0.1", "10.0.1.1"}, Forwarding: true,
			Neighbors: []snmp.Neighbor{{Proto: "lldp", LocalPort: "ether2", RemotePort: "Gi0/1", Name: "core", MAC: mCore}}}},
		{IP: "10.0.1.1", Alive: true},
		{IP: "10.0.0.2", Alive: true, HasSNMP: true, Topology: &snmp.Topology{System: snmp.System{Name: "core", Descr: "Managed Switch"},
			MACs: []string{mCore}, IPs: []string{"10.0.0.2"},
			Neighbors: []snmp.Neighbor{{Proto: "lldp", LocalPort: "Gi0/1", Name: "gw", MAC: mGW}},
			FDB:       slices.Concat(fdb("Gi0/1", mGW), fdb("Gi0/24", mAcc, mPC1, mPC2, mPC3), fdb("Gi0/5", mPVE, mVM))}},
		{IP: "10.0.0.3", Alive: true, HasSNMP: true, Topology: &snmp.Topology{System: snmp.System{Name: "access", Descr: "Managed Switch"},
			MACs: []string{mAcc}, IPs: []string{"10.0.0.3"},
			FDB: slices.Concat(fdb("1", mPC1), fdb("2", mPC2, mPC3), fdb("24", mCore, mGW, mPVE, mVM))}},
		{IP: "10.0.0.11", Alive: true, MAC: mPC1, Ports: []int{3389}},
		{IP: "10.0.0.12", Alive: true, MAC: mPC2},
		{IP: "10.0.0.13", MAC: mPC3},
		{IP: "10.0.0.20", Alive: true, MAC: mPVE, Ports: []int{8006}},
		{IP: "10.0.0.21", Alive: true, MAC: mVM},
		{IP: "10.0.0.99", Alive: true},
	}
}

func TestBuild(t *testing.T) {
	nets := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")}
	m := Build(nets, network(), []Known{{ID: "h1", Name: "Бухгалтерия", Kind: "ping", IPs: []string{"10.0.0.11"}}})

	if n := node(t, m, "10.0.0.1"); n.Type != "router" || !slices.Equal(n.IPs, []string{"10.0.1.1"}) {
		t.Errorf("маршрутизатор: %+v", n)
	}
	l := find(t, m, "10.0.0.1", "10.0.0.2")
	if l.Via != "lldp" || !slices.Equal(l.APorts, []string{"ether2"}) || !slices.Equal(l.BPorts, []string{"Gi0/1"}) {
		t.Errorf("LLDP: %+v", l)
	}
	// коммутаторы без LLDP соединены по таблицам MAC-адресов
	if l := find(t, m, "10.0.0.2", "10.0.0.3"); l.Kind != "direct" || l.APorts[0] != "Gi0/24" || l.BPorts[0] != "24" {
		t.Errorf("между коммутаторами: %+v", l)
	}
	// ПК на конечном порту, а не на магистральном
	if l := find(t, m, "10.0.0.11", "10.0.0.3"); l.BPorts != nil && l.BPorts[0] != "1" && l.APorts[0] != "1" {
		t.Errorf("ПК: %+v", l)
	}
	if n := node(t, m, "10.0.0.11"); n.HostID != "h1" || n.Name != "Бухгалтерия" || n.Type != "pc" {
		t.Errorf("известное устройство: %+v", n)
	}
	// два устройства на одном порту — простой коммутатор между ними
	hub := "hub:10.0.0.3:2"
	find(t, m, "10.0.0.3", hub)
	find(t, m, hub, "10.0.0.12")
	find(t, m, hub, "10.0.0.13")
	if n := node(t, m, "10.0.0.13"); n.State != "silent" {
		t.Errorf("устройство только из ARP: %+v", n)
	}
	// узел и его машина на одном порту
	find(t, m, "10.0.0.2", "10.0.0.20")
	if l := find(t, m, "10.0.0.20", "10.0.0.21"); l.Kind != "vm" {
		t.Errorf("машина: %+v", l)
	}
	// неизвестно, куда подключено: через сеть к шлюзу
	if l := find(t, m, "net:10.0.0.0/24", "10.0.0.99"); l.Kind != "guess" {
		t.Errorf("без места: %+v", l)
	}
	find(t, m, "net:10.0.0.0/24", "10.0.0.1")
	if len(m.Links) != len(m.Nodes)-1 {
		t.Errorf("ожидалось дерево: узлов %d, связей %d", len(m.Nodes), len(m.Links))
	}
}

func TestBuildWithoutSNMP(t *testing.T) {
	nets := []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")}
	m := Build(nets, []*Device{{IP: "192.168.1.1", Alive: true}, {IP: "192.168.1.5", Alive: true, Ports: []int{9100}}, {IP: "192.168.1.6", Alive: true}}, nil)
	find(t, m, "192.168.1.1", "net:192.168.1.0/24")
	find(t, m, "192.168.1.5", "net:192.168.1.0/24")
	if n := node(t, m, "192.168.1.5"); n.Type != "printer" {
		t.Errorf("принтер: %+v", n)
	}
}

func TestVMOnKnownNode(t *testing.T) {
	nets := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")}
	m := Build(nets, []*Device{{IP: "10.0.0.20", Alive: true, Name: "pve1.lan"}, {IP: "10.0.0.21", Alive: true}}, []Known{
		{ID: "n", Name: "pve1", Kind: "pve-node"}, {ID: "v", Name: "crm", Kind: "pve-qemu", IPs: []string{"10.0.0.21"}, ParentID: "n"}})
	if l := find(t, m, "10.0.0.20", "10.0.0.21"); l.Kind != "vm" || l.Via != "sentra" {
		t.Errorf("%+v", l)
	}
}

func TestParseNetworks(t *testing.T) {
	for _, bad := range []string{"", "8.8.8.0/24", "10.0.0.0/16", "abc", "fd00::/64", "192.0.0.0/8"} {
		if _, err := ParseNetworks([]string{bad}); err == nil {
			t.Errorf("%q принято", bad)
		}
	}
	p, err := ParseNetworks([]string{" 192.168.1.77/24 ", "192.168.1.0/24", "10.1.1.5"})
	if err != nil || len(p) != 2 || p[0].String() != "192.168.1.0/24" || len(addrs(p)) != 255 {
		t.Errorf("%v %v", p, err)
	}
	if _, err := ParseNetworks([]string{"10.0.0.0/20", "10.0.16.0/20", "10.0.32.0/20", "10.0.48.0/20", "10.1.0.0/24"}); err == nil {
		t.Error("превышен предел адресов")
	}
}

func TestParseNetBIOS(t *testing.T) {
	b := make([]byte, 56)
	b[0], b[1] = 0x53, 0x4e
	b = append(b, 2)
	entry := func(name string, typ, flag byte) {
		e := []byte("                  ")
		copy(e, name)
		e[15], e[16], e[17] = typ, flag, 0
		b = append(b, e...)
	}
	entry("WORKGROUP", 0, 0x84)
	entry("BUH-PC1", 0, 0x04)
	b = append(b, 2, 0, 0, 0, 1, 1)
	if n, m := parseNetBIOS(b); n != "BUH-PC1" || m != "02:00:00:00:01:01" {
		t.Errorf("%q %q", n, m)
	}
	for i := range b { // обрезанный пакет не должен ронять разбор
		parseNetBIOS(b[:i])
	}
}

func TestIntercepted(t *testing.T) {
	quiet := map[string][]int{}
	for i := range 100 {
		quiet[string(rune('a'+i))] = []int{443}
	}
	quiet["pc"] = []int{443, 445}
	if f := intercepted(quiet, 150); !f[443] || f[445] {
		t.Errorf("%v", f)
	}
	if f := intercepted(map[string][]int{"a": {443}, "b": {443}}, 3); len(f) != 0 {
		t.Errorf("маленькая сеть: %v", f)
	}
}

// Пример с двумя Cisco: порты видны с обеих сторон, даже если рассказал о них один.
func TestCiscoPorts(t *testing.T) {
	const m95, m93 = "02:00:00:00:02:01", "02:00:00:00:02:02"
	dev := func(ip, name, mac string, nb []snmp.Neighbor, f []snmp.FDBEntry) *Device {
		return &Device{IP: ip, Alive: true, HasSNMP: true, Topology: &snmp.Topology{System: snmp.System{Name: name, Descr: "Cisco IOS Software, Catalyst L3 Switch"},
			MACs: []string{mac}, IPs: []string{ip}, Neighbors: nb, FDB: f}}
	}
	check := func(what string, devs ...*Device) {
		t.Helper()
		l := find(t, Build(nil, devs, nil), "10.0.0.95", "10.0.0.93")
		// A — меньший адрес, то есть 9300
		if len(l.APorts) != 1 || portKey(l.APorts[0]) != "te1/0/3" || len(l.BPorts) != 1 || portKey(l.BPorts[0]) != "te1/0/1" {
			t.Errorf("%s: %+v", what, l)
		}
	}
	both := []snmp.Neighbor{
		{Proto: "lldp", LocalPort: "Te1/0/1", RemotePort: "Te1/0/3", Name: "c9300", MAC: m93},
		{Proto: "cdp", LocalPort: "Te1/0/1", RemotePort: "TenGigabitEthernet1/0/3", Name: "c9300.lan", IP: "10.0.0.93"}}
	check("LLDP и CDP сразу", dev("10.0.0.95", "c9500", m95, both, nil), &Device{IP: "10.0.0.93", Alive: true, MAC: m93})
	quiet := []snmp.Neighbor{{Proto: "lldp", LocalPort: "Te1/0/1", Name: "c9300", MAC: m93}}
	check("порт из таблицы MAC-адресов", dev("10.0.0.95", "c9500", m95, quiet, nil), dev("10.0.0.93", "c9300", m93, nil, fdb("Te1/0/3", m95)))
	check("только таблицы MAC-адресов", dev("10.0.0.95", "c9500", m95, nil, fdb("Te1/0/1", m93)), dev("10.0.0.93", "c9300", m93, nil, fdb("Te1/0/3", m95)))
}
