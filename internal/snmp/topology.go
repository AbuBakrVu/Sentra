package snmp

import (
	"context"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"
)

// Topology — всё, что устройство знает о соседях. Нужна для карты сети.
type Topology struct {
	System
	MACs       []string          // собственные MAC-адреса
	IPs        []string          // собственные IPv4-адреса
	ARP        map[string]string // IP → MAC
	Neighbors  []Neighbor
	FDB        []FDBEntry
	Forwarding bool // маршрутизирует IP
}

// Neighbor — сосед, который сам о себе сообщил по LLDP, CDP или MNDP (MikroTik).
type Neighbor struct {
	Proto      string // lldp, cdp, mndp
	LocalPort  string
	RemotePort string
	Name       string
	Descr      string
	MAC        string
	IP         string
}

// FDBEntry — за каким портом коммутатор видит MAC-адрес.
type FDBEntry struct{ MAC, Port string }

const (
	oidIPForwarding = ".1.3.6.1.2.1.4.1.0"
	oidIPAddrTable  = ".1.3.6.1.2.1.4.20.1"
	oidARP          = ".1.3.6.1.2.1.4.22.1.2" // ipNetToMediaPhysAddress.ifIndex.ip
	oidBridgeAddr   = ".1.3.6.1.2.1.17.1.1.0"
	oidBasePort     = ".1.3.6.1.2.1.17.1.4.1.2"     // порт моста → ifIndex
	oidFdb          = ".1.3.6.1.2.1.17.4.3.1"       // 2 — порт, 3 — статус; индекс — MAC
	oidQFdb         = ".1.3.6.1.2.1.17.7.1.2.2.1"   // то же, индекс — VLAN и MAC
	oidLldpLocID    = ".1.0.8802.1.1.2.1.3.2.0"     // lldpLocChassisId
	oidLldpLocPort  = ".1.0.8802.1.1.2.1.3.7.1"     // 2 — тип, 3 — id, 4 — описание
	oidLldpRem      = ".1.0.8802.1.1.2.1.4.1.1"     // индекс: время.порт.номер
	oidLldpRemAddr  = ".1.0.8802.1.1.2.1.4.2.1"     // адрес спрятан в индексе
	oidCDP          = ".1.3.6.1.4.1.9.9.23.1.2.1.1" // индекс: ifIndex.номер
	oidMNDP         = ".1.3.6.1.4.1.14988.1.1.11.1.1"

	fdbLearned = 3
	fdbMax     = 20000
)

// Identify спрашивает у адреса, кто он. Быстро: при сканировании сети
// большинство адресов по SNMP не отвечает. Алгоритмы v3 не подбираются.
func Identify(ctx context.Context, addr string, a Auth) (System, error) {
	g, err := client(ctx, addr, a, 1200*time.Millisecond, 1)
	if err != nil {
		return System{}, err
	}
	defer g.Conn.Close()
	return readSystem(g)
}

// ReadTopology читает таблицы соседей, MAC-адресов и ARP. Каких-то из них
// может не быть: это не ошибка, карта строится по тому, что есть.
func ReadTopology(ctx context.Context, addr string, a Auth) (*Topology, error) {
	g, err := client(ctx, addr, a, 3*time.Second, 1)
	if err != nil {
		return nil, err
	}
	defer g.Conn.Close()
	sys, err := readSystem(g)
	if err != nil {
		return nil, err
	}
	rows := map[string][]gosnmp.SnmpPDU{}
	for _, root := range []string{oidIfTable + ".2", oidIfTable + ".6", oidIfXTable + ".1", oidIPAddrTable + ".1",
		oidARP, oidBasePort, oidFdb, oidQFdb, oidLldpLocPort, oidLldpRem, oidLldpRemAddr, oidCDP, oidMNDP} {
		if ctx.Err() != nil {
			break
		}
		if r, err := walk(g, root); err == nil {
			rows[root] = r
		}
	}
	one := map[string]gosnmp.SnmpPDU{}
	for _, oid := range []string{oidIPForwarding, oidBridgeAddr, oidLldpLocID} {
		if m, err := get(g, oid); err == nil {
			for k, v := range m {
				one[k] = v
			}
		}
	}
	return parseTopology(sys, rows, one), nil
}

func parseTopology(sys System, rows map[string][]gosnmp.SnmpPDU, one map[string]gosnmp.SnmpPDU) *Topology {
	t := &Topology{System: sys, ARP: map[string]string{}}
	if v, ok := one[oidIPForwarding]; ok {
		t.Forwarding = num(v) == 1
	}

	// интерфейсы: ifName короче и привычнее, чем ifDescr
	ifName := map[string]string{}
	for idx, v := range leaf(rows[oidIfTable+".2"], oidIfTable+".2") {
		ifName[idx] = str(v)
	}
	for idx, v := range leaf(rows[oidIfXTable+".1"], oidIfXTable+".1") {
		if s := str(v); s != "" {
			ifName[idx] = s
		}
	}
	port := func(idx string) string {
		if n := ifName[idx]; n != "" {
			return n
		}
		return "порт " + idx
	}

	macs, ips := map[string]bool{}, map[string]bool{}
	for _, v := range rows[oidIfTable+".6"] {
		macs[macOf(v)] = true
	}
	macs[macOf(one[oidBridgeAddr])] = true
	macs[macOf(one[oidLldpLocID])] = true
	for idx := range leaf(rows[oidIPAddrTable+".1"], oidIPAddrTable+".1") {
		if ip := net.ParseIP(idx); ip != nil && !ip.IsLoopback() && !ip.IsUnspecified() {
			ips[idx] = true
		}
	}
	delete(macs, "")
	t.MACs, t.IPs = keys(macs), keys(ips)

	for idx, v := range leaf(rows[oidARP], oidARP) {
		_, ip, ok := strings.Cut(idx, ".")
		if m := macOf(v); ok && m != "" && net.ParseIP(ip) != nil {
			t.ARP[ip] = m
		}
	}

	// таблица MAC-адресов коммутатора
	baseIf := map[string]string{}
	for idx, v := range leaf(rows[oidBasePort], oidBasePort) {
		baseIf[idx] = strconv.Itoa(int(num(v)))
	}
	seen := map[FDBEntry]bool{}
	for _, root := range []string{oidFdb, oidQFdb} {
		tab := table(rows[root], root)
		for idx, v := range tab[2] {
			if st, ok := tab[3][idx]; ok && int(num(st)) != fdbLearned {
				continue // собственный адрес или запись, созданная вручную
			}
			mac := macFromIndex(idx)
			bp := strconv.Itoa(int(num(v)))
			if mac == "" || bp == "0" || macs[mac] || len(seen) >= fdbMax {
				continue
			}
			name := "порт " + bp
			if ifIdx, ok := baseIf[bp]; ok {
				name = port(ifIdx)
			}
			seen[FDBEntry{mac, name}] = true
		}
	}
	for e := range seen {
		t.FDB = append(t.FDB, e)
	}
	sort.Slice(t.FDB, func(i, j int) bool {
		if t.FDB[i].Port != t.FDB[j].Port {
			return t.FDB[i].Port < t.FDB[j].Port
		}
		return t.FDB[i].MAC < t.FDB[j].MAC
	})

	t.Neighbors = append(t.Neighbors, lldp(rows, port, ifName)...)
	cdp := table(rows[oidCDP], oidCDP)
	for _, idx := range sortedKeys(cdp[6]) {
		ifIdx, _, _ := strings.Cut(idx, ".")
		n := Neighbor{Proto: "cdp", LocalPort: port(ifIdx), Name: str(cdp[6][idx]), RemotePort: str(cdp[7][idx]), Descr: str(cdp[8][idx])}
		if b, ok := cdp[4][idx].Value.([]byte); ok && len(b) == 4 {
			n.IP = net.IP(b).String()
		}
		t.Neighbors = append(t.Neighbors, n)
	}
	mt := table(rows[oidMNDP], oidMNDP)
	for _, idx := range sortedKeys(mt[3]) {
		n := Neighbor{Proto: "mndp", Name: str(mt[6][idx]), MAC: macOf(mt[3][idx])}
		if v, ok := mt[8][idx]; ok {
			n.LocalPort = port(strconv.Itoa(int(num(v))))
		}
		if ip := net.ParseIP(str(mt[2][idx])).To4(); ip != nil && !ip.IsUnspecified() {
			n.IP = ip.String()
		}
		if p := str(mt[5][idx]); p != "" {
			n.Descr = strings.TrimSpace(p + " " + str(mt[4][idx]))
		}
		t.Neighbors = append(t.Neighbors, n)
	}
	return t
}

func lldp(rows map[string][]gosnmp.SnmpPDU, port func(string) string, ifName map[string]string) []Neighbor {
	loc := table(rows[oidLldpLocPort], oidLldpLocPort)
	localPort := func(n string) string {
		if v, ok := loc[3][n]; ok {
			sub := 0
			if s, ok := loc[2][n]; ok {
				sub = int(num(s))
			}
			switch id := str(v); {
			case sub == 5 && id != "": // interfaceName
				return id
			case sub == 7 && ifName[id] != "": // local: у многих это ifIndex
				return ifName[id]
			}
			if d := str(loc[4][n]); d != "" {
				return d
			}
		}
		return port(n)
	}
	addr := map[string]string{} // индекс соседа → IPv4
	for _, v := range rows[oidLldpRemAddr] {
		// .колонка.время.порт.номер.тип.длина.a.b.c.d
		p := strings.Split(strings.TrimPrefix(v.Name, oidLldpRemAddr+"."), ".")
		if len(p) == 10 && p[4] == "1" && p[5] == "4" {
			addr[strings.Join(p[1:4], ".")] = strings.Join(p[6:], ".")
		}
	}
	rem := table(rows[oidLldpRem], oidLldpRem)
	var out []Neighbor
	for _, idx := range sortedKeys(rem[5]) {
		p := strings.Split(idx, ".")
		if len(p) != 3 {
			continue
		}
		n := Neighbor{Proto: "lldp", LocalPort: localPort(p[1]), Name: str(rem[9][idx]), Descr: str(rem[10][idx]), IP: addr[idx]}
		if v, ok := rem[4][idx]; ok && int(num(v)) == 4 { // chassisId — MAC-адрес
			n.MAC = macOf(rem[5][idx])
		}
		n.RemotePort = str(rem[8][idx])
		if v, ok := rem[6][idx]; ok {
			switch int(num(v)) {
			case 3: // portId — MAC: у ПК и телефонов это адрес сетевой карты
				if n.MAC == "" {
					n.MAC = macOf(rem[7][idx])
				}
			case 5, 7:
				if n.RemotePort == "" || int(num(v)) == 5 {
					n.RemotePort = str(rem[7][idx])
				}
			}
		}
		out = append(out, n)
	}
	return out
}

// leaf — значения одной колонки: индекс → значение.
func leaf(rows []gosnmp.SnmpPDU, root string) map[string]gosnmp.SnmpPDU {
	out := map[string]gosnmp.SnmpPDU{}
	for _, v := range rows {
		if idx, ok := strings.CutPrefix(v.Name, root+"."); ok {
			out[idx] = v
		}
	}
	return out
}

func macOf(v gosnmp.SnmpPDU) string {
	b, ok := v.Value.([]byte)
	if !ok || len(b) != 6 {
		return ""
	}
	m := net.HardwareAddr(b).String()
	if m == "00:00:00:00:00:00" || b[0]&1 == 1 { // пустой или групповой
		return ""
	}
	return m
}

// macFromIndex берёт MAC из последних шести чисел индекса.
func macFromIndex(idx string) string {
	p := strings.Split(idx, ".")
	if len(p) < 6 {
		return ""
	}
	b := make([]byte, 6)
	for i, s := range p[len(p)-6:] {
		n, err := strconv.ParseUint(s, 10, 8)
		if err != nil {
			return ""
		}
		b[i] = byte(n)
	}
	if b[0]&1 == 1 {
		return ""
	}
	return fmt.Sprintf("%02x:%02x:%02x:%02x:%02x:%02x", b[0], b[1], b[2], b[3], b[4], b[5])
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedKeys(m map[string]gosnmp.SnmpPDU) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
