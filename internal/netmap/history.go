package netmap

import (
	"net/netip"
	"slices"
	"time"
)

const (
	// KeepGone — сколько пропавшее устройство остаётся на карте.
	KeepGone = 14 * 24 * time.Hour
	stGone   = "gone"
)

// Merge сравнивает новую карту с прежней: отмечает появившиеся устройства и
// оставляет на своих местах те, что сейчас не ответили. Выключенный на ночь
// компьютер не должен исчезать с карты.
func Merge(old, m *Map) {
	if old == nil || old.Scanned == 0 {
		return
	}
	var was, is []netip.Prefix
	for _, s := range old.Networks {
		if p, err := netip.ParsePrefix(s); err == nil {
			was = append(was, p)
		}
	}
	for _, s := range m.Networks {
		if p, err := netip.ParsePrefix(s); err == nil {
			is = append(is, p)
		}
	}
	prev := map[string]*Node{}
	macs := map[string]bool{} // MAC → был на прежней карте
	for _, n := range old.Nodes {
		prev[n.ID] = n
		if n.MAC != "" {
			macs[n.MAC] = true
		}
	}
	now := map[string]*Node{}
	ips, nowMAC := map[string]bool{}, map[string]bool{}
	for _, n := range m.Nodes {
		now[n.ID] = n
		for _, ip := range append([]string{n.IP}, n.IPs...) {
			ips[ip] = true
		}
		if n.MAC != "" {
			nowMAC[n.MAC] = true
		}
		switch p := prev[n.ID]; {
		case p != nil:
			n.Appeared = p.Appeared
		case n.State == "virtual", n.MAC != "" && macs[n.MAC]: // сменился только адрес
		case within(n.IP, was): // сеть проверяли и раньше, а устройства не было
			n.Appeared = m.Scanned
		}
	}

	keep := map[string]bool{}
	restore := func(n *Node) {
		if keep[n.ID] {
			return
		}
		keep[n.ID] = true
		c := *n
		m.Nodes = append(m.Nodes, &c)
		now[n.ID] = &c
		if c.State == "virtual" {
			return
		}
		if c.State != stGone {
			c.State, c.Seen = stGone, old.Scanned
		}
	}
	for _, n := range old.Nodes {
		if n.State == "virtual" || now[n.ID] != nil || ips[n.IP] || n.MAC != "" && nowMAC[n.MAC] || !within(n.IP, is) && !n.Manual {
			continue
		}
		if n.State == stGone && !n.Manual && time.Duration(m.Scanned-n.Seen)*time.Second > KeepGone {
			continue
		}
		restore(n)
	}
	if len(keep) == 0 {
		return
	}
	// вместе с устройством возвращаем условный коммутатор, за которым оно стояло
	for _, l := range old.Links {
		for _, e := range [][2]string{{l.A, l.B}, {l.B, l.A}} {
			if v := prev[e[1]]; keep[e[0]] && v != nil && v.State == "virtual" && now[v.ID] == nil {
				restore(v)
			}
		}
	}

	// прежние связи: сначала к коммутаторам и шлюзам, затем остальные, и только
	// те, что не создают второго пути
	group := map[string]string{}
	var root func(string) string
	root = func(x string) string {
		if p, ok := group[x]; ok && p != x {
			group[x] = root(p)
			return group[x]
		}
		return x
	}
	for _, l := range m.Links {
		group[root(l.A)] = root(l.B)
	}
	infra := func(id string) bool {
		return slices.Contains([]string{"switch", "router", "firewall", "hub", "net", "ap", "hypervisor"}, now[id].Type)
	}
	for pass := range 2 {
		for _, l := range old.Links {
			if !keep[l.A] && !keep[l.B] || now[l.A] == nil || now[l.B] == nil || root(l.A) == root(l.B) {
				continue
			}
			if pass == 0 && !(infra(l.A) && infra(l.B)) {
				continue
			}
			group[root(l.A)] = root(l.B)
			c := *l
			m.Links = append(m.Links, &c)
		}
	}
}

// Remove убирает устройство с карты вместе со связями и опустевшим
// коммутатором без управления.
func (m *Map) Remove(id string) bool {
	i := slices.IndexFunc(m.Nodes, func(n *Node) bool { return n.ID == id })
	if i < 0 {
		return false
	}
	m.Nodes = slices.Delete(m.Nodes, i, i+1)
	var near []string
	m.Links = slices.DeleteFunc(m.Links, func(l *Link) bool {
		if l.A == id {
			near = append(near, l.B)
		} else if l.B == id {
			near = append(near, l.A)
		} else {
			return false
		}
		return true
	})
	for _, x := range near {
		j := slices.IndexFunc(m.Nodes, func(n *Node) bool { return n.ID == x })
		if j < 0 || m.Nodes[j].State != "virtual" {
			continue
		}
		links := 0
		for _, l := range m.Links {
			if l.A == x || l.B == x {
				links++
			}
		}
		if links <= 1 {
			m.Remove(x)
		}
	}
	return true
}

func within(ip string, nets []netip.Prefix) bool {
	a, err := netip.ParseAddr(ip)
	return err == nil && slices.ContainsFunc(nets, func(p netip.Prefix) bool { return p.Contains(a) })
}

// ---------- сети, известные маршрутизаторам ----------

// FoundNet — сеть, которую назвал маршрутизатор.
type FoundNet struct {
	Network string `json:"network"`
	Iface   string `json:"iface,omitempty"`
	From    string `json:"from"`
	TooBig  bool   `json:"too_big,omitempty"`
}

// Usable отбирает из сетей маршрутизатора внутренние, которые есть смысл сканировать.
func Usable(p netip.Prefix) bool {
	if p.Bits() > 30 || p.Bits() < 8 || !private(p) {
		return false
	}
	b := p.Addr().As4()
	// мосты Docker: 172.17.0.0/16 и следующие
	return !(b[0] == 172 && b[1] >= 17 && b[1] <= 31 && p.Bits() == 16)
}

// TooBig — сеть крупнее, чем можно проверить целиком.
func TooBig(p netip.Prefix) bool { return p.Bits() < minBits }

// others — сети маршрутизаторов, которые не вошли в сканирование.
func others(nets []netip.Prefix, devices []*Device) []FoundNet {
	out := []FoundNet{}
	seen := map[netip.Prefix]bool{}
	for _, d := range devices {
		if d.Topology == nil || !d.Topology.Forwarding {
			continue
		}
		name := d.Topology.Name
		if name == "" {
			name = d.IP
		}
		for _, n := range d.Topology.Nets {
			covered := slices.ContainsFunc(nets, func(p netip.Prefix) bool { return p.Bits() <= n.Prefix.Bits() && p.Contains(n.Prefix.Addr()) })
			if covered || seen[n.Prefix] || !Usable(n.Prefix) {
				continue
			}
			seen[n.Prefix] = true
			out = append(out, FoundNet{Network: n.Prefix.String(), Iface: n.Iface, From: name, TooBig: TooBig(n.Prefix)})
		}
	}
	return out
}

// Internal — внутренний адрес, который можно опрашивать.
func Internal(a netip.Addr) bool { return a.Is4() && private(netip.PrefixFrom(a, 32)) }
