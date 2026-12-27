package netmap

import (
	"net/netip"
	"strings"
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

// Insert ставит на карту одно проверенное устройство: from — карта из него
// одного. Возвращает точку, которой оно стало.
func (m *Map) Insert(ip string, from *Map) *Node {
	find := func(nodes []*Node, ip string) *Node {
		for _, n := range nodes {
			if n.IP == ip {
				return n
			}
			for _, x := range n.IPs {
				if x == ip {
					return n
				}
			}
		}
		return nil
	}
	fresh, old := find(from.Nodes, ip), find(m.Nodes, ip)
	if old != nil {
		if fresh == nil {
			return old // не ответило: что знали, то и оставляем
		}
		// место, связи и дата появления — прежние, остальное обновляем
		old.State, old.Seen, old.RTT, old.Ports = fresh.State, 0, fresh.RTT, fresh.Ports
		old.SNMP = fresh.SNMP || old.SNMP
		if fresh.Name != "" {
			old.Name, old.NameFrom = fresh.Name, fresh.NameFrom
		}
		if fresh.MAC != "" {
			old.MAC = fresh.MAC
		}
		if fresh.Descr != "" {
			old.Descr = fresh.Descr
		}
		if fresh.Type != "unknown" {
			old.Type = fresh.Type
		}
		if fresh.HostID != "" {
			old.HostID = fresh.HostID
		}
		return old
	}
	n := &Node{ID: ip, IP: ip, Type: "unknown", State: stGone}
	if fresh != nil {
		*n = *fresh
	}
	m.Nodes = append(m.Nodes, n)

	// соседи, которых устройство назвало само
	byID := map[string]*Node{}
	for _, x := range from.Nodes {
		byID[x.ID] = x
	}
	for _, l := range from.Links {
		other, mine, theirs := l.B, l.APorts, l.BPorts
		if l.B == n.ID {
			other, mine, theirs = l.A, l.BPorts, l.APorts
		} else if l.A != n.ID {
			continue
		}
		x := byID[other]
		if x == nil || l.Kind != "direct" {
			continue
		}
		for _, e := range m.Nodes {
			same := x.IP != "" && x.IP == e.IP || x.MAC != "" && x.MAC == e.MAC ||
				x.Name != "" && shortName(x.Name) == shortName(e.Name)
			if e == n || e.State == "virtual" || !same {
				continue
			}
			m.Links = append(m.Links, &Link{A: n.ID, B: e.ID, APorts: mine, BPorts: theirs, Kind: "direct", Via: l.Via})
			return n
		}
	}
	// иначе — к своей сети, если она есть на карте
	a, err := netip.ParseAddr(ip)
	for _, e := range m.Nodes {
		if e.Type != "net" || err != nil {
			continue
		}
		if p, err := netip.ParsePrefix(strings.TrimPrefix(e.ID, "net:")); err == nil && p.Contains(a) {
			m.Links = append(m.Links, &Link{A: n.ID, B: e.ID, Kind: "guess", Via: "subnet"})
			break
		}
	}
	return n
}
