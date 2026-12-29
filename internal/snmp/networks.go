package snmp

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"
)

// RouterNet — сеть, о которой знает маршрутизатор.
type RouterNet struct {
	Prefix netip.Prefix
	Iface  string // интерфейс в этой сети, пусто — сеть за другим маршрутизатором
}

const (
	oidCidrRoute     = ".1.3.6.1.2.1.4.24.4.1.1" // ipCidrRouteDest: сеть, маска, TOS и шлюз — в индексе
	oidInetCidrRoute = ".1.3.6.1.2.1.4.24.7.1.7" // inetCidrRouteIfIndex: сеть и длина префикса — в индексе
	oidOldRoute      = ".1.3.6.1.2.1.4.21.1.11"  // ipRouteMask, индекс — сеть

	routesMax = 5000 // полная таблица BGP карте ни к чему
)

var errEnough = errors.New("достаточно")

// ReadNetworks спрашивает у маршрутизатора его сети: адреса интерфейсов и
// таблицу маршрутов.
func ReadNetworks(ctx context.Context, addr string, a Auth) (System, []RouterNet, error) {
	g, err := client(ctx, addr, a, 3*time.Second, 1)
	if err != nil {
		return System{}, nil, err
	}
	defer g.Conn.Close()
	sys, err := readSystem(g)
	if err != nil {
		return System{}, nil, err
	}
	rows := map[string][]gosnmp.SnmpPDU{}
	for _, root := range []string{oidIfTable + ".2", oidIfXTable + ".1", oidIPAddrTable + ".2", oidIPAddrTable + ".3",
		oidCidrRoute, oidInetCidrRoute, oidOldRoute} {
		var list []gosnmp.SnmpPDU
		err := walkEach(g, root, func(v gosnmp.SnmpPDU) error {
			if list = append(list, v); len(list) >= routesMax {
				return errEnough
			}
			return nil
		})
		if err == nil || errors.Is(err, errEnough) {
			rows[root] = list
		}
		if ctx.Err() != nil {
			break
		}
	}
	return sys, append(ifaceNets(rows, ifNames(rows)), routeNets(rows)...), nil
}

// ifNames — имена интерфейсов по номеру: ifName короче и привычнее, чем ifDescr.
func ifNames(rows map[string][]gosnmp.SnmpPDU) map[string]string {
	out := map[string]string{}
	for idx, v := range leaf(rows[oidIfTable+".2"], oidIfTable+".2") {
		out[idx] = str(v)
	}
	for idx, v := range leaf(rows[oidIfXTable+".1"], oidIfXTable+".1") {
		if s := str(v); s != "" {
			out[idx] = s
		}
	}
	return out
}

// ifaceNets — сети, в которых у устройства есть свой адрес.
func ifaceNets(rows map[string][]gosnmp.SnmpPDU, names map[string]string) []RouterNet {
	ifs := leaf(rows[oidIPAddrTable+".2"], oidIPAddrTable+".2")
	out := []RouterNet{}
	for ip, v := range leaf(rows[oidIPAddrTable+".3"], oidIPAddrTable+".3") {
		p, ok := prefix(ip, str(v))
		if !ok {
			continue
		}
		idx := ""
		if i, ok := ifs[ip]; ok {
			idx = strconv.Itoa(int(num(i)))
		}
		name := names[idx]
		if name == "" {
			name = "интерфейс " + idx
		}
		out = append(out, RouterNet{p, name})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Prefix.String()+out[i].Iface < out[j].Prefix.String()+out[j].Iface })
	return out
}

func routeNets(rows map[string][]gosnmp.SnmpPDU) []RouterNet {
	out := []RouterNet{}
	add := func(ip, mask string) {
		if p, ok := prefix(ip, mask); ok {
			out = append(out, RouterNet{Prefix: p})
		}
	}
	for idx := range leaf(rows[oidCidrRoute], oidCidrRoute) {
		if p := strings.Split(idx, "."); len(p) >= 8 {
			add(strings.Join(p[:4], "."), strings.Join(p[4:8], "."))
		}
	}
	for idx := range leaf(rows[oidInetCidrRoute], oidInetCidrRoute) {
		// тип.длина.a.b.c.d.префикс…
		if p := strings.Split(idx, "."); len(p) >= 7 && p[0] == "1" && p[1] == "4" {
			if n, err := strconv.Atoi(p[6]); err == nil && n <= 32 {
				add(strings.Join(p[2:6], "."), net.IP(net.CIDRMask(n, 32)).String())
			}
		}
	}
	for ip, v := range leaf(rows[oidOldRoute], oidOldRoute) {
		add(ip, str(v))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Prefix.String() < out[j].Prefix.String() })
	return out
}

func prefix(ip, mask string) (netip.Prefix, bool) {
	a, err := netip.ParseAddr(ip)
	m := net.ParseIP(mask).To4()
	if err != nil || !a.Is4() || m == nil {
		return netip.Prefix{}, false
	}
	ones, bits := net.IPMask(m).Size()
	if bits == 0 { // маска с дырами
		return netip.Prefix{}, false
	}
	return netip.PrefixFrom(a, ones).Masked(), true
}
