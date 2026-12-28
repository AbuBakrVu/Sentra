package netmap

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"sync"
)

// KeepManual отмечает адреса, добавленные вручную, и оставляет на карте те,
// что сейчас не ответили.
func (m *Map) KeepManual(ips []string) {
	at := map[string]*Node{}
	for _, n := range m.Nodes {
		at[n.IP] = n
		for _, ip := range n.IPs {
			at[ip] = n
		}
	}
	for _, ip := range ips {
		if n := at[ip]; n != nil {
			n.Manual = true
			continue
		}
		m.Nodes = append(m.Nodes, &Node{ID: ip, IP: ip, Type: "unknown", State: stGone, Manual: true})
	}
}

// ReadSwitches читает таблицы у устройств карты, которые отвечают по SNMP:
// по ним видно, за каким портом стоит адрес.
func ReadSwitches(ctx context.Context, cfg Config, m *Map) []*Device {
	known := map[string]Known{}
	for _, k := range cfg.Known {
		if host, _, err := net.SplitHostPort(k.SNMPAddr); err == nil && k.SNMP != nil {
			known[host] = k
		}
	}
	var list []*Device
	for _, n := range m.Nodes {
		if n.SNMP && n.IP != "" && n.State != stGone {
			list = append(list, &Device{IP: n.IP})
		}
	}
	// читаем каждое в свою копию: кто не успел, тех не ждём и не трогаем
	var mu sync.Mutex
	var out []*Device
	each(ctx, list, 24, func(d *Device) {
		readTopology(ctx, d, known[d.IP], cfg.Auths)
		if d.Topology != nil && ctx.Err() == nil {
			mu.Lock()
			out = append(out, d)
			mu.Unlock()
		}
	}, func(int) {})
	sort.Slice(out, func(i, j int) bool { return ipLess(out[i].IP, out[j].IP) })
	return out
}

// Around собирает карту вокруг одного адреса: само устройство, свежие таблицы
// коммутаторов и остальные точки такими, какими их уже знаем. checked — что
// нашла проверка адреса, может быть пусто.
func (m *Map) Around(ip string, checked, switches []*Device, known []Known) *Map {
	list := slices.Clone(checked)
	seen := map[string]bool{ip: true}
	for _, d := range checked {
		seen[d.IP] = true
	}
	for _, d := range switches {
		if seen[d.IP] {
			continue
		}
		seen[d.IP] = true
		list = append(list, d)
	}
	for _, n := range m.Nodes {
		if n.IP == "" || n.State == "virtual" || seen[n.IP] {
			continue
		}
		list = append(list, &Device{IP: n.IP, Alive: true, Name: n.Name, MAC: n.MAC, Ports: n.Ports, kind: n.Type})
	}
	mac := ""
	for _, d := range switches {
		if v := d.Topology.ARP[ip]; v != "" {
			mac = v
			break
		}
	}
	i := slices.IndexFunc(list, func(d *Device) bool { return d.IP == ip })
	switch {
	case i >= 0 && list[i].MAC == "":
		list[i].MAC = mac
	case i < 0 && mac != "" && !slices.ContainsFunc(m.Nodes, func(n *Node) bool { return slices.Contains(n.IPs, ip) }):
		// на проверки не отвечает, но маршрутизатор его видит
		list = append(list, &Device{IP: ip, MAC: mac})
	}
	return Build(nil, list, known)
}

// At находит точку по любому её адресу.
func (m *Map) At(ip string) *Node {
	for _, n := range m.Nodes {
		if n.IP == ip || slices.Contains(n.IPs, ip) {
			return n
		}
	}
	return nil
}

func (m *Map) byID(id string) *Node {
	for _, n := range m.Nodes {
		if n.ID == id {
			return n
		}
	}
	return nil
}

// Insert ставит на карту одно проверенное устройство: from — карта вокруг него.
// Возвращает точку, которой оно стало, и нашлось ли ей новое место.
func (m *Map) Insert(ip string, from *Map) (*Node, bool) {
	fresh, n := from.At(ip), m.At(ip)
	if n == nil && fresh != nil && fresh.IP != ip {
		// ещё один адрес устройства, которое уже есть на карте
		if n = m.At(fresh.IP); n != nil {
			n.IPs = append(n.IPs, ip)
		}
	}
	switch {
	case n != nil && fresh == nil:
		return n, false // не ответило: что знали, то и оставляем
	case n != nil:
		// связи и дата появления — прежние, остальное обновляем
		n.State, n.Seen, n.RTT, n.Ports = fresh.State, 0, fresh.RTT, fresh.Ports
		n.SNMP = fresh.SNMP || n.SNMP
		if fresh.Name != "" {
			n.Name, n.NameFrom = fresh.Name, fresh.NameFrom
		}
		if fresh.MAC != "" {
			n.MAC = fresh.MAC
		}
		if fresh.Descr != "" {
			n.Descr = fresh.Descr
		}
		if fresh.Type != "unknown" {
			n.Type = fresh.Type
		}
		if fresh.HostID != "" {
			n.HostID = fresh.HostID
		}
		for _, l := range m.Links {
			if (l.A == n.ID || l.B == n.ID) && l.Kind != "guess" {
				return n, false // место уже известно
			}
		}
	default:
		n = &Node{ID: ip, IP: ip, Type: "unknown", State: stGone}
		if fresh != nil {
			*n = *fresh
		}
		m.Nodes = append(m.Nodes, n)
	}
	if fresh != nil && m.place(n, fresh.ID, from) {
		return n, true
	}
	m.toSubnet(n)
	return n, false
}

// place подключает точку туда, где её видно на карте from.
func (m *Map) place(n *Node, id string, from *Map) bool {
	var best *Link
	var to *Node
	var mine, theirs []string
	rank := 9
	for _, l := range from.Links {
		other, a, b := l.B, l.APorts, l.BPorts
		if l.B == id {
			other, a, b = l.A, l.BPorts, l.APorts
		} else if l.A != id {
			continue
		}
		x := from.byID(other)
		if x == nil || l.Kind == "guess" {
			continue
		}
		r := 0
		switch x.Type {
		case "router", "switch", "firewall", "ap", "hypervisor", "hub":
		default:
			if l.Via == "fdb" && l.Kind == "direct" {
				continue // это само новое устройство — коммутатор, а x стоит за ним
			}
			r = 2
		}
		if l.Kind == "behind" {
			r++
		}
		if e := m.same(x, n); r < rank && (e != nil || x.Type == "hub") {
			best, to, mine, theirs, rank = l, e, a, b, r
			if e == nil {
				to = m.addHub(x, from)
			}
			if to == nil {
				best, rank = nil, 9
			}
		}
	}
	if best == nil {
		return false
	}
	kind := best.Kind
	if best.Via == "fdb" && len(theirs) == 1 {
		// на этом порту уже стоит коммутатор без управления
		if h := m.byID(hubID(to.ID, theirs[0])); h != nil {
			to, kind, mine, theirs = h, "behind", nil, nil
		}
	}
	m.dropGuess(n.ID)
	m.Links = append(m.Links, &Link{A: n.ID, B: to.ID, APorts: mine, BPorts: theirs, Kind: kind, Via: best.Via})
	return true
}

// same находит на карте точку x из другой карты, кроме самой n.
func (m *Map) same(x, n *Node) *Node {
	for _, e := range m.Nodes {
		if e == n || e.Type == "net" {
			continue
		}
		if e.ID == x.ID {
			return e
		}
		if e.State != "virtual" && (x.IP != "" && x.IP == e.IP || x.MAC != "" && x.MAC == e.MAC ||
			x.Name != "" && shortName(x.Name) == shortName(e.Name)) {
			return e
		}
	}
	return nil
}

// addHub ставит коммутатор без управления на порт, где стало видно несколько
// устройств, и переносит за него то, что было подключено к порту напрямую.
func (m *Map) addHub(h *Node, from *Map) *Node {
	for _, l := range from.Links {
		sw, port := l.A, l.APorts
		if l.A == h.ID {
			sw, port = l.B, l.BPorts
		} else if l.B != h.ID {
			continue
		}
		if l.Kind != "direct" || m.byID(sw) == nil || len(port) != 1 {
			continue
		}
		c := *h
		for _, x := range m.Links {
			if x.Kind != "direct" || x.Via != "fdb" {
				continue
			}
			if x.A == sw && slices.Equal(x.APorts, port) {
				x.A, x.APorts, x.BPorts, x.Kind = c.ID, nil, nil, "behind"
			} else if x.B == sw && slices.Equal(x.BPorts, port) {
				x.B, x.APorts, x.BPorts, x.Kind = c.ID, nil, nil, "behind"
			}
		}
		m.Nodes = append(m.Nodes, &c)
		m.Links = append(m.Links, &Link{A: sw, B: c.ID, APorts: port, Kind: "direct", Via: "fdb"})
		return &c
	}
	return nil
}

// dropGuess убирает догадку «где-то в этой сети», когда место стало известно.
func (m *Map) dropGuess(id string) {
	var nets []string
	m.Links = slices.DeleteFunc(m.Links, func(l *Link) bool {
		if l.Kind != "guess" || l.A != id && l.B != id {
			return false
		}
		nets = append(nets, l.A, l.B)
		return true
	})
	for _, id := range nets {
		n, count := m.byID(id), 0
		for _, l := range m.Links {
			if l.A == id || l.B == id {
				count++
			}
		}
		if n == nil || n.Type != "net" || count > 1 {
			continue
		}
		m.Nodes = slices.DeleteFunc(m.Nodes, func(x *Node) bool { return x == n })
		m.Links = slices.DeleteFunc(m.Links, func(l *Link) bool { return l.A == id || l.B == id })
	}
}

// toSubnet подключает точку к своей сети, если она есть на карте.
func (m *Map) toSubnet(n *Node) {
	a, err := netip.ParseAddr(n.IP)
	if err != nil {
		return
	}
	for _, l := range m.Links {
		if l.A == n.ID || l.B == n.ID {
			return
		}
	}
	for _, e := range m.Nodes {
		if e.Type != "net" {
			continue
		}
		if p, err := netip.ParsePrefix(strings.TrimPrefix(e.ID, "net:")); err == nil && p.Contains(a) {
			m.Links = append(m.Links, &Link{A: n.ID, B: e.ID, Kind: "guess", Via: "subnet"})
			return
		}
	}
}

// Place — куда подключена точка: устройство и его порт. Коммутатор без
// управления сам ничего не говорит, поэтому называем то, что за ним.
func (m *Map) Place(n *Node) (to *Node, port string) {
	for _, l := range m.Links {
		other, ports := l.B, l.BPorts
		if l.B == n.ID {
			other, ports = l.A, l.APorts
		} else if l.A != n.ID {
			continue
		}
		if l.Kind == "guess" || m.byID(other) == nil {
			continue
		}
		if to = m.byID(other); to.Type == "hub" {
			for _, x := range m.Links {
				if x.B == to.ID && len(x.APorts) > 0 && x.Kind == "direct" {
					return m.byID(x.A), x.APorts[0]
				}
				if x.A == to.ID && len(x.BPorts) > 0 && x.Kind == "direct" {
					return m.byID(x.B), x.BPorts[0]
				}
			}
			return to, ""
		}
		if len(ports) > 0 {
			port = ports[0]
		}
		return to, port
	}
	return nil, ""
}
