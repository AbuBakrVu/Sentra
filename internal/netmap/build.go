package netmap

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strings"

	"sentra/internal/snmp"
)

// Node — точка на карте.
type Node struct {
	ID       string   `json:"id"`
	Type     string   `json:"type"` // router, switch, firewall, ap, hypervisor, server, vm, pc, printer, camera, phone, nas, unknown, hub, net
	Name     string   `json:"name"`
	IP       string   `json:"ip,omitempty"`
	IPs      []string `json:"ips,omitempty"` // другие адреса того же устройства
	MAC      string   `json:"mac,omitempty"`
	Descr    string   `json:"descr,omitempty"`
	Ports    []int    `json:"ports,omitempty"`
	NameFrom string   `json:"name_from,omitempty"`
	Manual   bool     `json:"manual,omitempty"` // добавлено вручную
	SNMP     bool     `json:"snmp,omitempty"`
	State    string   `json:"state"` // up, silent (виден только соседям), gone (пропало), virtual
	RTT      float64  `json:"rtt,omitempty"`
	HostID   string   `json:"host_id,omitempty"`  // устройство в Sentra
	Appeared int64    `json:"appeared,omitempty"` // появилось после первого сканирования
	Seen     int64    `json:"seen,omitempty"`     // для пропавших: когда видели в последний раз
}

// Link — соединение. Kind: direct — сосед назвал себя сам или следует из
// таблиц MAC-адресов; behind — где-то за этим портом; vm — машина на узле;
// guess — точка подключения неизвестна.
type Link struct {
	A      string   `json:"a"`
	B      string   `json:"b"`
	APorts []string `json:"a_ports,omitempty"`
	BPorts []string `json:"b_ports,omitempty"`
	Kind   string   `json:"kind"`
	Via    string   `json:"via"` // lldp, cdp, mndp, fdb, sentra, subnet
}

type Map struct {
	Scanned  int64      `json:"scanned"`
	Networks []string   `json:"networks"`
	Nodes    []*Node    `json:"nodes"`
	Links    []*Link    `json:"links"`
	Others   []FoundNet `json:"others"` // сети маршрутизаторов, которые не сканировали
}

type builder struct {
	nodes  map[string]*Node
	order  []string
	links  map[[2]string]*Link
	byIP   map[string]string
	byMAC  map[string][]string
	byName map[string]string
	top    map[string]*snmp.Topology
}

// Build превращает найденные устройства в карту.
func Build(nets []netip.Prefix, devices []*Device, known []Known) *Map {
	b := &builder{nodes: map[string]*Node{}, links: map[[2]string]*Link{}, byIP: map[string]string{},
		byMAC: map[string][]string{}, byName: map[string]string{}, top: map[string]*snmp.Topology{}}
	b.addDevices(devices)
	b.applyKnown(known)
	b.neighbors()
	b.virtual(known)
	b.switches()
	b.weakNeighbors()
	b.subnets(nets)

	m := &Map{Nodes: []*Node{}, Links: []*Link{}, Networks: []string{}, Others: others(nets, devices)}
	for _, p := range nets {
		m.Networks = append(m.Networks, p.String())
	}
	for _, id := range b.order {
		m.Nodes = append(m.Nodes, b.nodes[id])
	}
	for _, l := range b.links {
		l.APorts, l.BPorts = uniquePorts(l.APorts), uniquePorts(l.BPorts)
		m.Links = append(m.Links, l)
	}
	sort.Slice(m.Links, func(i, j int) bool {
		if m.Links[i].A != m.Links[j].A {
			return m.Links[i].A < m.Links[j].A
		}
		return m.Links[i].B < m.Links[j].B
	})
	return m
}

func (b *builder) add(n *Node) *Node {
	if x := b.nodes[n.ID]; x != nil {
		return x
	}
	b.nodes[n.ID] = n
	b.order = append(b.order, n.ID)
	return n
}

func (b *builder) mac(mac, id string) {
	if mac != "" && !slices.Contains(b.byMAC[mac], id) {
		b.byMAC[mac] = append(b.byMAC[mac], id)
	}
}

func (b *builder) addDevices(devices []*Device) {
	// у маршрутизатора по адресу в каждой сети: собираем их в одно устройство
	owner := map[string][]*Device{}
	at := map[string]*Device{}
	for _, d := range devices {
		at[d.IP] = d
		if d.Topology != nil {
			for _, ip := range d.Topology.IPs {
				owner[ip] = append(owner[ip], d)
			}
		}
	}
	main := map[string]string{} // адрес → главный адрес устройства
	for _, d := range devices {
		if d.Topology == nil || main[d.IP] != "" {
			continue
		}
		main[d.IP] = d.IP
		for _, ip := range d.Topology.IPs {
			x := at[ip]
			if x == nil || ip == d.IP || main[ip] != "" {
				continue
			}
			if x.Topology != nil && !sameDevice(d.Topology, x.Topology) || x.Topology == nil && len(owner[ip]) != 1 {
				continue // одинаковые служебные адреса на разных машинах
			}
			main[ip] = d.IP
		}
	}
	for _, d := range devices {
		if m := main[d.IP]; m != "" && m != d.IP {
			continue
		}
		n := &Node{ID: d.IP, IP: d.IP, Name: d.Name, NameFrom: d.NameFrom, MAC: d.MAC, Ports: d.Ports, SNMP: d.HasSNMP, RTT: d.RTT, State: "up"}
		if !d.Alive {
			n.State = "silent"
		}
		if t := d.Topology; t != nil {
			if t.Name != "" {
				n.Name, n.NameFrom = t.Name, "snmp"
			}
			n.Descr = clip(t.Descr, 200)
			b.top[n.ID] = t
			for _, m := range t.MACs {
				b.mac(m, n.ID)
			}
			if n.MAC == "" && len(t.MACs) > 0 {
				n.MAC = t.MACs[0]
			}
		}
		n.Type = classify(n, b.top[n.ID])
		if d.kind != "" {
			n.Type = d.kind
		}
		b.add(n)
		b.byIP[d.IP] = n.ID
		b.mac(d.MAC, n.ID)
		if n.Name != "" {
			b.byName[shortName(n.Name)] = n.ID
		}
	}
	for ip, m := range main {
		if ip != m && b.nodes[m] != nil {
			b.nodes[m].IPs = append(b.nodes[m].IPs, ip)
			b.byIP[ip] = m
			b.mac(at[ip].MAC, m)
		}
	}
	for _, n := range b.nodes {
		sort.Slice(n.IPs, func(i, j int) bool { return ipLess(n.IPs[i], n.IPs[j]) })
	}
}

func sameDevice(a, c *snmp.Topology) bool {
	if a.Name != c.Name {
		return false
	}
	return slices.Equal(a.MACs, c.MACs)
}

func (b *builder) applyKnown(known []Known) {
	for _, k := range known {
		if len(k.IPs) == 0 && (k.Kind == "pve-node" || k.Kind == "vmw-host") {
			// API не сообщает адрес узла: узнаём его по имени
			if n := b.nodes[b.byName[shortName(k.Name)]]; n != nil && n.HostID == "" {
				n.HostID, n.Type = k.ID, "hypervisor"
			}
			continue
		}
		for _, ip := range k.IPs {
			n := b.nodes[b.byIP[ip]]
			if n == nil || n.HostID != "" && !strings.HasPrefix(k.Kind, "pve-") && !strings.HasPrefix(k.Kind, "vmw-") {
				continue
			}
			n.HostID = k.ID
			if k.Name != "" && k.Name != ip {
				n.Name, n.NameFrom = k.Name, "sentra"
			}
			switch k.Kind {
			case "pve-node", "vmw-host":
				n.Type = "hypervisor"
			case "pve-qemu", "pve-lxc", "vmw-vm":
				n.Type = "vm"
			case "agent", "pbs":
				if n.Type == "unknown" || n.Type == "pc" {
					n.Type = "server"
				}
			}
		}
	}
}

func (b *builder) link(a, c, kind, via, aPort, cPort string) {
	if a == c || a == "" || c == "" {
		return
	}
	if a > c {
		a, c, aPort, cPort = c, a, cPort, aPort
	}
	l := b.links[[2]string{a, c}]
	if l == nil {
		l = &Link{A: a, B: c, Kind: kind, Via: via}
		b.links[[2]string{a, c}] = l
	}
	if aPort != "" && !slices.Contains(l.APorts, aPort) {
		l.APorts = append(l.APorts, aPort)
	}
	if cPort != "" && !slices.Contains(l.BPorts, cPort) {
		l.BPorts = append(l.BPorts, cPort)
	}
}

func (b *builder) linked(id string) bool {
	for k := range b.links {
		if k[0] == id || k[1] == id {
			return true
		}
	}
	return false
}

func (b *builder) resolve(n snmp.Neighbor) string {
	if id := b.byIP[n.IP]; id != "" {
		return id
	}
	if ids := b.byMAC[n.MAC]; n.MAC != "" && len(ids) > 0 {
		return ids[0]
	}
	if n.Name != "" {
		return b.byName[shortName(n.Name)]
	}
	return ""
}

// neighbors: LLDP и CDP — самые точные данные, устройства назвали себя сами.
func (b *builder) neighbors() {
	for _, id := range slices.Clone(b.order) {
		t := b.top[id]
		if t == nil {
			continue
		}
		for _, nb := range t.Neighbors {
			if nb.Proto == "mndp" {
				continue
			}
			to := b.resolve(nb)
			if to == "" {
				key := nb.IP
				if key == "" {
					key = nb.MAC
				}
				if key == "" {
					key = nb.Name
				}
				if key == "" {
					continue
				}
				n := &Node{ID: "nb:" + key, Name: nb.Name, IP: nb.IP, MAC: nb.MAC, Descr: clip(nb.Descr, 200), State: "silent", NameFrom: nb.Proto}
				n.Type = classify(n, nil)
				to = b.add(n).ID
				b.mac(nb.MAC, to)
				if nb.IP != "" {
					b.byIP[nb.IP] = to
				}
				if nb.Name != "" {
					b.byName[shortName(nb.Name)] = to
				}
			} else if n := b.nodes[to]; b.top[to] == nil {
				// соседу виднее, как он называется
				if nb.Name != "" && (n.Name == "" || n.HostID == "" && n.Descr == "") {
					n.Name, n.NameFrom = nb.Name, nb.Proto
				}
				if n.Descr == "" {
					n.Descr = clip(nb.Descr, 200)
				}
				if n.Type == "unknown" {
					n.Type = classify(n, nil)
				}
				b.mac(nb.MAC, to)
			}
			remote := nb.RemotePort
			if b.top[to] != nil && b.lists(to, id) {
				remote = "" // своё имя порта устройство назовёт само
			}
			b.link(id, to, "direct", nb.Proto, nb.LocalPort, remote)
		}
	}
}

// lists — видит ли устройство a соседа c по LLDP или CDP.
func (b *builder) lists(a, c string) bool {
	for _, nb := range b.top[a].Neighbors {
		if nb.Proto != "mndp" && b.resolve(nb) == c {
			return true
		}
	}
	return false
}

// virtual: какая машина на каком узле, Sentra знает из Proxmox и VMware.
func (b *builder) virtual(known []Known) {
	at := map[string]string{}
	for _, n := range b.nodes {
		if n.HostID != "" {
			at[n.HostID] = n.ID
		}
	}
	for _, k := range known {
		if k.ParentID != "" && at[k.ID] != "" && at[k.ParentID] != "" && !b.linked(at[k.ID]) {
			b.link(at[k.ParentID], at[k.ID], "vm", "sentra", "", "")
		}
	}
}

// switches восстанавливает подключения по таблицам MAC-адресов.
func (b *builder) switches() {
	see := map[string]map[string]map[string]bool{} // коммутатор → порт → кого видит
	on := map[string]map[string]string{}           // коммутатор → устройство → порт
	var sw []string
	for _, id := range b.order {
		t := b.top[id]
		if t == nil || len(t.FDB) == 0 {
			continue
		}
		sw = append(sw, id)
		see[id], on[id] = map[string]map[string]bool{}, map[string]string{}
		for _, e := range t.FDB {
			for _, x := range b.byMAC[e.MAC] {
				if x == id {
					continue
				}
				if see[id][e.Port] == nil {
					see[id][e.Port] = map[string]bool{}
				}
				see[id][e.Port][x] = true
				on[id][x] = e.Port
			}
		}
	}
	isSwitch := map[string]bool{}
	for _, id := range sw {
		isSwitch[id] = true
	}
	b.fillPorts(on)

	// два коммутатора соединены напрямую, если между ними нет третьего:
	// третий был бы виден обоим на тех же портах
	for i, a := range sw {
		for _, c := range sw[i+1:] {
			pa, pc := on[a][c], on[c][a]
			if pa == "" || pc == "" || b.links[pair(a, c)] != nil {
				continue
			}
			between := false
			for _, x := range sw {
				if x != a && x != c && see[a][pa][x] && see[c][pc][x] {
					between = true
					break
				}
			}
			if !between && !b.connected(a, c) {
				b.link(a, c, "direct", "fdb", pa, pc)
			}
		}
	}

	// соседи по LLDP на каждом порту
	explicit := map[string]map[string][]string{}
	for _, id := range sw {
		explicit[id] = map[string][]string{}
		for k, l := range b.links {
			ports, other := l.APorts, k[1]
			if k[1] == id {
				ports, other = l.BPorts, k[0]
			} else if k[0] != id {
				continue
			}
			for _, p := range ports {
				explicit[id][p] = append(explicit[id][p], other)
			}
		}
	}
	infra := func(id string) bool {
		if isSwitch[id] {
			return true
		}
		switch b.nodes[id].Type {
		case "switch", "ap":
			return true
		}
		return false
	}
	// порт ведёт к другому коммутатору
	uplink := func(s, p string) (string, bool) {
		for _, x := range explicit[s][p] {
			if infra(x) {
				return x, true
			}
		}
		for x := range see[s][p] {
			if isSwitch[x] {
				return "", true
			}
		}
		return "", false
	}

	type place struct{ sw, port string }
	groups := map[place][]string{}
	var behind []place
	for _, id := range slices.Clone(b.order) {
		if isSwitch[id] || b.linked(id) {
			continue
		}
		best, bestN, bestUp := place{}, 0, false
		for _, s := range sw {
			p := on[s][id]
			if p == "" {
				continue
			}
			_, up := uplink(s, p)
			n := len(see[s][p])
			if best.sw == "" || bestUp && !up || bestUp == up && n < bestN {
				best, bestN, bestUp = place{s, p}, n, up
			}
		}
		if best.sw == "" {
			continue
		}
		if len(groups[best]) == 0 {
			behind = append(behind, best)
		}
		groups[best] = append(groups[best], id)
	}
	for _, pl := range behind {
		ids := groups[pl]
		if x, up := uplink(pl.sw, pl.port); up {
			// за портом стоит коммутатор или точка доступа, но своей таблицы
			// адресов они не показали: подключаем к ним, иначе к этому порту
			for _, id := range ids {
				if x != "" {
					b.link(x, id, "behind", "fdb", "", "")
				} else {
					b.link(pl.sw, id, "behind", "fdb", pl.port, "")
				}
			}
			continue
		}
		b.placeGroup(pl.sw, pl.port, ids, explicit[pl.sw][pl.port])
	}
}

// fillPorts: соседи знают друг о друге, но порт с одной стороны не назван.
// Если это коммутатор, порт виден по его таблице MAC-адресов.
func (b *builder) fillPorts(on map[string]map[string]string) {
	taken := map[[2]string]bool{} // устройство, порт
	for k, l := range b.links {
		for _, p := range l.APorts {
			taken[[2]string{k[0], portKey(p)}] = true
		}
		for _, p := range l.BPorts {
			taken[[2]string{k[1], portKey(p)}] = true
		}
	}
	for k, l := range b.links {
		if l.Kind != "direct" {
			continue
		}
		// порт с другим соседом значит, что адрес виден обходным путём
		if p := on[k[0]][k[1]]; len(l.APorts) == 0 && p != "" && !taken[[2]string{k[0], portKey(p)}] {
			l.APorts = []string{p}
		}
		if p := on[k[1]][k[0]]; len(l.BPorts) == 0 && p != "" && !taken[[2]string{k[1], portKey(p)}] {
			l.BPorts = []string{p}
		}
	}
}

var portPrefix = regexp.MustCompile(`^([a-z-]+?)[ -]*(\d.*)$`)

var portShort = map[string]string{"fastethernet": "fa", "gigabitethernet": "gi", "twogigabitethernet": "tw", "fivegigabitethernet": "fi",
	"tengigabitethernet": "te", "twentyfivegige": "twe", "twentyfivegigabitethernet": "twe", "fortygigabitethernet": "fo",
	"hundredgige": "hu", "hundredgigabitethernet": "hu", "ethernet": "eth", "port-channel": "po"}

// portKey — одинаковый для разных записей одного порта: по CDP Cisco пишет
// TenGigabitEthernet1/0/3, по LLDP — Te1/0/3.
func portKey(p string) string {
	p = strings.ToLower(strings.TrimSpace(p))
	if m := portPrefix.FindStringSubmatch(p); m != nil {
		if s := portShort[m[1]]; s != "" {
			return s + m[2]
		}
	}
	return p
}

func uniquePorts(ports []string) []string {
	var out []string
	for _, p := range ports {
		if !slices.ContainsFunc(out, func(x string) bool { return portKey(x) == portKey(p) }) {
			out = append(out, p)
		}
	}
	return out
}

func hubID(sw, port string) string { return "hub:" + sw + ":" + port }

func pair(a, c string) [2]string {
	if a > c {
		a, c = c, a
	}
	return [2]string{a, c}
}

// placeGroup: на одном порту одно устройство — подключено напрямую; несколько —
// это узел виртуализации с машинами или коммутатор без управления.
func (b *builder) placeGroup(sw, port string, ids, neighbours []string) {
	hyper := ""
	n := 0
	for _, id := range slices.Concat(ids, neighbours) {
		if b.nodes[id].Type == "hypervisor" {
			hyper, n = id, n+1
		}
	}
	if n != 1 {
		hyper = ""
	}
	var rest []string
	for _, id := range ids {
		if hyper != "" && id != hyper && (b.nodes[id].Type == "vm" || vmMAC(b.nodes[id].MAC)) {
			if b.nodes[id].Type == "unknown" {
				b.nodes[id].Type = "vm"
			}
			b.link(hyper, id, "vm", "fdb", "", "")
			continue
		}
		rest = append(rest, id)
	}
	switch {
	case len(rest) == 0:
	case len(rest) == 1 && len(neighbours) == 0:
		b.link(sw, rest[0], "direct", "fdb", port, "")
	case len(neighbours) == 1:
		// IP-телефон с ПК за ним и подобное
		for _, id := range rest {
			b.link(neighbours[0], id, "behind", "fdb", "", "")
		}
	default:
		hub := b.add(&Node{ID: hubID(sw, port), Type: "hub", Name: "Коммутатор без управления", State: "virtual",
			Descr: fmt.Sprintf("На порту %s видно несколько устройств. Обычно это значит, что там стоит простой коммутатор или точка доступа без SNMP.", port)})
		b.link(sw, hub.ID, "direct", "fdb", port, "")
		for _, id := range rest {
			b.link(hub.ID, id, "behind", "fdb", "", "")
		}
	}
}

// weakNeighbors: MNDP проходит сквозь коммутаторы, поэтому соседом может
// оказаться устройство через несколько узлов. Берём, только если лучше ничего нет.
func (b *builder) weakNeighbors() {
	for _, id := range slices.Clone(b.order) {
		t := b.top[id]
		if t == nil {
			continue
		}
		for _, nb := range t.Neighbors {
			if nb.Proto != "mndp" {
				continue
			}
			to := b.resolve(nb)
			if to == "" {
				continue
			}
			if n := b.nodes[to]; b.top[to] == nil {
				if n.Name == "" {
					n.Name, n.NameFrom = nb.Name, nb.Proto
				}
				if n.Descr == "" {
					n.Descr = clip(nb.Descr, 200)
				}
				if n.Type == "unknown" {
					n.Type = "router"
				}
			}
			if !b.connected(id, to) {
				b.link(id, to, "behind", "mndp", nb.LocalPort, "")
			}
		}
	}
}

func (b *builder) component(from string) map[string]bool {
	adj := map[string][]string{}
	for k := range b.links {
		adj[k[0]] = append(adj[k[0]], k[1])
		adj[k[1]] = append(adj[k[1]], k[0])
	}
	seen := map[string]bool{from: true}
	for q := []string{from}; len(q) > 0; q = q[1:] {
		for _, x := range adj[q[0]] {
			if !seen[x] {
				seen[x] = true
				q = append(q, x)
			}
		}
	}
	return seen
}

func (b *builder) connected(a, c string) bool { return b.component(a)[c] }

// subnets собирает то, чему не нашлось места, вокруг своей сети, а сеть
// привязывает к шлюзу.
func (b *builder) subnets(nets []netip.Prefix) {
	inNet := func(n *Node, p netip.Prefix) bool {
		for _, ip := range append([]string{n.IP}, n.IPs...) {
			if a, err := netip.ParseAddr(ip); err == nil && p.Contains(a) {
				return true
			}
		}
		return false
	}
	real := slices.Clone(b.order)
	for _, p := range nets {
		gw := b.gateway(p, real, inNet)
		var roots []string
		done := map[string]bool{}
		if gw != "" {
			for x := range b.component(gw) {
				done[x] = true
			}
		}
		for _, id := range real {
			if done[id] || !inNet(b.nodes[id], p) {
				continue
			}
			comp := b.component(id)
			rep, deg := id, -1
			for x := range comp {
				done[x] = true
				if b.nodes[x].Type == "hub" || !inNet(b.nodes[x], p) {
					continue
				}
				if d := b.degree(x); d > deg || d == deg && x < rep {
					rep, deg = x, d
				}
			}
			roots = append(roots, rep)
		}
		if len(roots) == 0 || len(roots) == 1 && gw == "" {
			continue
		}
		net := b.add(&Node{ID: "net:" + p.String(), Type: "net", Name: p.String(), State: "virtual",
			Descr: "Эти устройства отвечают в сети, но к какому порту они подключены, узнать не удалось: нужен SNMP на коммутаторах."})
		if gw != "" {
			b.link(gw, net.ID, "guess", "subnet", "", "")
		}
		for _, id := range roots {
			b.link(net.ID, id, "guess", "subnet", "", "")
		}
	}
}

func (b *builder) degree(id string) int {
	n := 0
	for k := range b.links {
		if k[0] == id || k[1] == id {
			n++
		}
	}
	return n
}

func (b *builder) gateway(p netip.Prefix, ids []string, inNet func(*Node, netip.Prefix) bool) string {
	best, score := "", 0
	first := p.Addr().Next().String()
	last := lastHost(p)
	for _, id := range ids {
		n := b.nodes[id]
		if !inNet(n, p) {
			continue
		}
		s := 0
		if t := b.top[id]; t != nil && t.Forwarding {
			s++
		}
		if n.Type == "router" || n.Type == "firewall" {
			s += 2
		}
		if all := append([]string{n.IP}, n.IPs...); slices.Contains(all, first) || slices.Contains(all, last) {
			s += 3
		}
		if s >= 3 && s > score {
			best, score = id, s
		}
	}
	return best
}

func lastHost(p netip.Prefix) string {
	a := p.Addr().As4()
	host := uint32(1)<<(32-p.Bits()) - 1
	v := uint32(a[0])<<24 | uint32(a[1])<<16 | uint32(a[2])<<8 | uint32(a[3])
	if host > 0 {
		v |= host - 1
	}
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}).String()
}

// ---------- тип устройства ----------

var kinds = []struct {
	typ string
	re  *regexp.Regexp
}{
	{"printer", regexp.MustCompile(`(?i)laserjet|officejet|kyocera|ecosys|xerox|ricoh|konica|brother|epson|canon|pantum|jetdirect|\bprinter\b|lexmark`)},
	{"camera", regexp.MustCompile(`(?i)hikvision|dahua|\bcamera\b|\bipcam|\bnvr\b|\bdvr\b|trassir|axis comm`)},
	{"phone", regexp.MustCompile(`(?i)yealink|grandstream|snom|\bip phone\b|fanvil|polycom`)},
	{"nas", regexp.MustCompile(`(?i)synology|qnap|diskstation|truenas|\bnas\b`)},
	{"firewall", regexp.MustCompile(`(?i)ideco|usergate|fortigate|fortinet|pfsense|opnsense|adaptive security|palo alto|check ?point|sophos|\bngfw\b|continent`)},
	{"hypervisor", regexp.MustCompile(`(?i)esxi|proxmox|-pve\b|xenserver|xcp-ng`)},
	{"ap", regexp.MustCompile(`(?i)unifi|\buap\b|access point|\bcap ?ac|\bcap ?ax|\bwap\b|aironet|\beap\d|\bwlan ap\b`)},
	{"switch", regexp.MustCompile(`(?i)switch|catalyst|\bcrs\d|\bcss\d|procurve|\bdgs-|\bdes-|\bs[1-6][37]\d\d|\bsnr-s|eltex.*mes|\bmes\d|jetstream|\bsg\d{3}|\bex\d{4}|nexus|powerconnect|aruba.*(25|29|38|62|63)\d\d`)},
	{"router", regexp.MustCompile(`(?i)routeros|routerboard|mikrotik|\brouter\b|cisco ios|keenetic|\bvyos\b|\besr-?\d|openwrt`)},
}

func classify(n *Node, t *snmp.Topology) string {
	text := n.Descr + " " + n.Name
	for _, k := range kinds {
		if k.re.MatchString(text) {
			if k.typ == "hypervisor" && vmMAC(n.MAC) {
				return "vm" // контейнер LXC показывает ядро своего узла Proxmox
			}
			return k.typ
		}
	}
	has := func(p int) bool { return slices.Contains(n.Ports, p) }
	if t != nil {
		switch {
		case has(8006):
			return "hypervisor"
		case strings.Contains(t.Descr, "Windows") || strings.HasPrefix(t.Descr, "Linux"):
			return "server"
		case len(t.FDB) > 0:
			return "switch"
		case t.Forwarding:
			return "router"
		}
	}
	switch {
	case has(8006), has(902) && has(443):
		return "hypervisor"
	case vmMAC(n.MAC):
		return "vm"
	case has(8291):
		return "router"
	case has(9100):
		return "printer"
	case has(554):
		return "camera"
	case has(5060) && !has(22):
		return "phone"
	case has(1433), has(1541), has(5432), has(8007), has(22):
		return "server"
	case has(53) && has(445):
		return "server" // контроллер домена
	case has(3389), has(445):
		return "pc"
	}
	return "unknown"
}

// vmMAC — адрес из диапазонов Proxmox/QEMU, VMware, Hyper-V, VirtualBox.
func vmMAC(mac string) bool {
	for _, p := range []string{"bc:24:11", "52:54:00", "00:50:56", "00:0c:29", "00:15:5d", "08:00:27"} {
		if strings.HasPrefix(mac, p) {
			return true
		}
	}
	return false
}

func shortName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if h, _, ok := strings.Cut(s, "."); ok && h != "" {
		if _, err := netip.ParseAddr(s); err != nil {
			return h
		}
	}
	return s
}

func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
