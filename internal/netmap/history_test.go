package netmap

import (
	"net/netip"
	"testing"

	"sentra/internal/snmp"
)

func scanAt(ts int64, devices []*Device) *Map {
	m := Build([]netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")}, devices, nil)
	m.Scanned = ts
	return m
}

func without(ips ...string) (out []*Device) {
next:
	for _, d := range network() {
		for _, ip := range ips {
			if d.IP == ip {
				continue next
			}
		}
		out = append(out, d)
	}
	return out
}

func gone(m *Map) (out []string) {
	for _, n := range m.Nodes {
		if n.State == "gone" {
			out = append(out, n.ID)
		}
	}
	return out
}

func TestMerge(t *testing.T) {
	const day = 86400
	first := scanAt(1000, network())
	Merge(&Map{}, first)
	for _, n := range first.Nodes {
		if n.Appeared != 0 {
			t.Fatalf("на первой карте нет новых: %+v", n)
		}
	}

	// один ПК выключен, другой пропал из-за простого коммутатора
	second := scanAt(1000+day, append(without("10.0.0.11", "10.0.0.12", "10.0.0.13"), &Device{IP: "10.0.0.50", Alive: true}))
	Merge(first, second)
	if n := node(t, second, "10.0.0.11"); n.State != "gone" || n.Seen != 1000 {
		t.Errorf("пропавший: %+v", n)
	}
	if l := find(t, second, "10.0.0.11", "10.0.0.3"); l.Kind != "direct" {
		t.Errorf("пропавший остаётся на своём порту: %+v", l)
	}
	find(t, second, "hub:10.0.0.3:2", "10.0.0.12")
	find(t, second, "hub:10.0.0.3:2", "10.0.0.3")
	if n := node(t, second, "10.0.0.50"); n.Appeared != second.Scanned {
		t.Errorf("новый: %+v", n)
	}
	if len(second.Links) != len(second.Nodes)-1 {
		t.Errorf("узлов %d, связей %d", len(second.Nodes), len(second.Links))
	}

	// вернулся; время последней встречи пропавших не сдвигается
	third := scanAt(1000+2*day, append(without("10.0.0.12", "10.0.0.13"), &Device{IP: "10.0.0.50", Alive: true}))
	Merge(second, third)
	if n := node(t, third, "10.0.0.11"); n.State == "gone" || n.Appeared != 0 {
		t.Errorf("вернувшийся: %+v", n)
	}
	if n := node(t, third, "10.0.0.12"); n.Seen != 1000 {
		t.Errorf("пропавший давно: %+v", n)
	}
	if n := node(t, third, "10.0.0.50"); n.Appeared != second.Scanned {
		t.Errorf("дата появления: %+v", n)
	}

	// через две недели пропавшие уходят
	fourth := scanAt(1000+20*day, without("10.0.0.12", "10.0.0.13"))
	Merge(third, fourth)
	if g := gone(fourth); len(g) != 1 || g[0] != "10.0.0.50" {
		t.Errorf("остались: %v", g)
	}

	// выключен целый коммутатор: устройства за ним не приклеиваются друг к другу
	fifth := scanAt(1000+day, without("10.0.0.3"))
	Merge(first, fifth)
	find(t, fifth, "10.0.0.3", "10.0.0.2")

	if !second.Remove("10.0.0.12") || !second.Remove("10.0.0.13") {
		t.Fatal("не убрано")
	}
	for _, n := range second.Nodes {
		if n.ID == "hub:10.0.0.3:2" {
			t.Error("пустой коммутатор без управления остался")
		}
	}
}

func TestMergeMovedAndOutOfScope(t *testing.T) {
	old := scanAt(1000, []*Device{{IP: "10.0.0.1", Alive: true}, {IP: "10.0.0.5", MAC: mPC1, Alive: true}})
	now := scanAt(2000, []*Device{{IP: "10.0.0.1", Alive: true}, {IP: "10.0.0.6", MAC: mPC1, Alive: true}})
	Merge(old, now)
	if len(gone(now)) != 0 || node(t, now, "10.0.0.6").Appeared != 0 {
		t.Error("смена адреса — не новое и не пропавшее устройство")
	}
	other := Build([]netip.Prefix{netip.MustParsePrefix("10.9.0.0/24")}, []*Device{{IP: "10.9.0.1", Alive: true}}, nil)
	other.Scanned = 3000
	Merge(now, other)
	if len(gone(other)) != 0 || node(t, other, "10.9.0.1").Appeared != 0 {
		t.Errorf("другая сеть: %v", gone(other))
	}
}

func TestOthers(t *testing.T) {
	p := netip.MustParsePrefix
	d := &Device{IP: "10.0.0.1", Alive: true, Topology: &snmp.Topology{System: snmp.System{Name: "gw"}, Forwarding: true, Nets: []snmp.RouterNet{
		{Prefix: p("10.0.0.0/24"), Iface: "lan"}, {Prefix: p("10.0.5.0/24"), Iface: "vlan5"}, {Prefix: p("10.64.0.0/16"), Iface: "wg"},
		{Prefix: p("8.8.8.0/24"), Iface: "wan"}, {Prefix: p("10.1.1.1/32")}, {Prefix: p("172.17.0.0/16")}}}}
	o := others([]netip.Prefix{p("10.0.0.0/24")}, []*Device{d})
	if len(o) != 2 || o[0] != (FoundNet{"10.0.5.0/24", "vlan5", "gw", false}) || !o[1].TooBig {
		t.Errorf("%+v", o)
	}
}
