// Package netmap находит устройства в сети и строит карту их соединений.
//
// Порядок такой: ping и TCP по всем адресам, имена (DNS и NetBIOS), открытые
// порты, SNMP. С устройств, которые ответили по SNMP, читаются соседи
// (LLDP, CDP, MNDP), таблицы MAC-адресов и ARP. По ним Build восстанавливает,
// что к чему подключено.
package netmap

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"sentra/internal/netprobe"
	"sentra/internal/snmp"
)

const (
	// MaxAddrs — предел адресов за одно сканирование: 64 сети /24.
	MaxAddrs = 16384
	minBits  = 20 // самая крупная сеть
)

// Known — устройство, которое Sentra уже наблюдает.
type Known struct {
	ID, Name, Kind string
	IPs            []string
	ParentID       string // узел виртуализации, на котором стоит машина
	SNMPAddr       string
	SNMP           *snmp.Auth
}

// Device — найденный адрес со всем, что о нём удалось узнать.
type Device struct {
	IP       string
	Alive    bool // отвечает на ping или TCP
	RTT      float64
	Name     string
	NameFrom string // откуда имя: netbios, smb, rdp, dns, mdns, cert, web
	MAC      string
	Ports    []int
	HasSNMP  bool
	Topology *snmp.Topology
	kind     string // тип, если он уже известен по карте
}

type Config struct {
	Networks []netip.Prefix
	Auths    []snmp.Auth // доступы, которые пробуем на всех адресах
	Known    []Known
	Extra    []string // адреса, добавленные вручную
	DNS      string   // свой сервер DNS для имён, необязательно
}

// Progress вызывается по ходу работы: этап, сделано, всего.
type Progress func(stage string, done, total int)

// порты, по которым понятно назначение устройства
var ports = []int{22, 23, 80, 443, 445, 3389, 1433, 1541, 5432, 8006, 8007, 8291, 9100, 554, 5060, 902, 53}

// ParseNetworks разбирает список сетей и отдельных адресов. Только частные
// диапазоны: сканировать чужие сети Sentra не должна.
func ParseNetworks(in []string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	seen := map[netip.Prefix]bool{}
	total := 0
	for _, raw := range in {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		p, err := netip.ParsePrefix(raw)
		if err != nil {
			a, aerr := netip.ParseAddr(raw)
			if aerr != nil {
				return nil, fmt.Errorf("«%s»: укажите сеть в виде 192.168.1.0/24 или один адрес", raw)
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		p = p.Masked()
		if !p.Addr().Is4() {
			return nil, fmt.Errorf("«%s»: пока поддерживается только IPv4", raw)
		}
		if !private(p) {
			return nil, fmt.Errorf("«%s»: сканировать можно только внутренние сети (10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 100.64.0.0/10)", raw)
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		if TooBig(p) {
			return nil, fmt.Errorf("«%s»: слишком большая сеть, самая крупная — /20", raw)
		}
		total += 1 << (32 - p.Bits())
		if total > MaxAddrs {
			return nil, fmt.Errorf("слишком много адресов: за один раз можно проверить не больше %d", MaxAddrs)
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, errors.New("укажите хотя бы одну сеть")
	}
	return out, nil
}

func private(p netip.Prefix) bool {
	for _, s := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10"} {
		n := netip.MustParsePrefix(s)
		if n.Contains(p.Addr()) && p.Bits() >= n.Bits() {
			return true
		}
	}
	return false
}

func addrs(nets []netip.Prefix) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range nets {
		first := p.Addr()
		n := 1 << (32 - p.Bits())
		a := first
		for i := 0; i < n; i++ {
			// адрес сети и широковещательный пропускаем, кроме /31 и /32
			if s := a.String(); (p.Bits() >= 31 || (i > 0 && i < n-1)) && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
			a = a.Next()
		}
	}
	return out
}

// each выполняет f для всех элементов не более чем в limit потоков.
func each[T any](ctx context.Context, list []T, limit int, f func(T), tick func(done int)) {
	var wg sync.WaitGroup
	var done atomic.Int64
	sem := make(chan struct{}, limit)
	for _, x := range list {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return
		}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done(); tick(int(done.Add(1))) }()
			f(x)
		}()
	}
	wg.Wait()
}

// Scan проверяет сети. Возвращает найденные устройства, по одному на адрес.
func Scan(ctx context.Context, cfg Config, progress Progress) ([]*Device, error) {
	targets := addrs(cfg.Networks)
	for _, ip := range cfg.Extra {
		if !slices.Contains(targets, ip) {
			targets = append(targets, ip)
		}
	}
	inScope := map[string]bool{}
	for _, a := range targets {
		inScope[a] = true
	}
	var mu sync.Mutex
	found := map[string]*Device{}
	step := func(stage string, total int) func(int) {
		progress(stage, 0, total)
		return func(done int) { progress(stage, done, total) }
	}

	prober := netprobe.New()
	quiet := map[string][]int{} // без ответа на ping → открытые порты
	noPing := 0
	each(ctx, targets, 128, func(ip string) {
		d := &Device{IP: ip}
		if r, err := prober.Echo(ctx, ip); err == nil && r.Up() {
			d.Alive, d.RTT = true, math.Round(r.AvgMs*10)/10
		} else {
			// ping закрыт: ищем открытый порт. Отказ в соединении не считаем
			// ответом, его может прислать межсетевой экран за пустой адрес.
			open := openPorts(ctx, ip, []int{443, 445, 22, 80, 3389, 9100})
			mu.Lock()
			noPing++
			if len(open) > 0 {
				quiet[ip] = open
			}
			mu.Unlock()
		}
		if d.Alive {
			mu.Lock()
			found[ip] = d
			mu.Unlock()
		}
	}, step("ping", len(targets)))
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	fake := intercepted(quiet, noPing)
	for ip, open := range quiet {
		if slices.ContainsFunc(open, func(p int) bool { return !fake[p] }) {
			found[ip] = &Device{IP: ip, Alive: true}
		}
	}

	known := map[string]Known{}
	for _, k := range cfg.Known {
		if k.SNMP == nil {
			continue
		}
		host, _, err := net.SplitHostPort(k.SNMPAddr)
		if err != nil || !inScope[host] {
			continue
		}
		known[host] = k
		if found[host] == nil {
			found[host] = &Device{IP: host}
		}
	}

	list := sorted(found)
	each(ctx, list, 32, func(d *Device) {
		d.Ports = slices.DeleteFunc(openPorts(ctx, d.IP, ports), func(p int) bool { return fake[p] })
	}, step("identify", len(list)))
	dns := dnsServers(list, cfg.DNS)
	each(ctx, list, 48, func(d *Device) { identify(ctx, d, dns) }, step("names", len(list)))

	each(ctx, list, 24, func(d *Device) {
		readTopology(ctx, d, known[d.IP], cfg.Auths)
	}, step("snmp", len(list)))
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	// из ARP узнаём MAC-адреса и устройства, которые не отвечают на проверки:
	// чаще всего это ПК с закрытым брандмауэром
	arpOnly := map[string]string{}
	for _, d := range list {
		if d.Topology == nil {
			continue
		}
		for ip, mac := range d.Topology.ARP {
			if x := found[ip]; x != nil {
				if x.MAC == "" {
					x.MAC = mac
				}
			} else if inScope[ip] {
				arpOnly[ip] = mac
			}
		}
	}
	for ip, mac := range arpOnly {
		found[ip] = &Device{IP: ip, MAC: mac}
	}
	var silent []*Device
	for ip := range arpOnly {
		silent = append(silent, found[ip])
	}
	each(ctx, silent, 48, func(d *Device) { identify(ctx, d, dns) }, func(int) {})
	out := list[:0]
	for _, d := range sorted(found) {
		if d.Alive || d.MAC != "" {
			out = append(out, d)
		}
	}
	return out, nil
}

// readTopology спрашивает устройство по SNMP: сначала его собственным доступом,
// потом общими.
func readTopology(ctx context.Context, d *Device, k Known, auths []snmp.Auth) {
	type try struct {
		addr string
		auth snmp.Auth
	}
	var tries []try
	if k.SNMP != nil {
		tries = append(tries, try{k.SNMPAddr, *k.SNMP})
	}
	if a, err := netip.ParseAddr(d.IP); err != nil || !Internal(a) {
		auths = nil // общий доступ SNMP наружу не отправляем
	}
	for _, a := range auths {
		tries = append(tries, try{net.JoinHostPort(d.IP, "161"), a})
	}
	for _, t := range tries {
		auth, err := snmp.Detect(ctx, t.addr, t.auth)
		if err != nil {
			continue
		}
		c, cancel := context.WithTimeout(ctx, 90*time.Second)
		top, err := snmp.ReadTopology(c, t.addr, auth)
		cancel()
		if err == nil {
			d.HasSNMP, d.Topology, d.Alive = true, top, true
			return
		}
	}
}

// intercepted находит порты, за которые отвечает не устройство, а прозрачный
// прокси или межсетевой экран: они «открыты» на большинстве пустых адресов.
func intercepted(quiet map[string][]int, total int) map[int]bool {
	count := map[int]int{}
	for _, open := range quiet {
		for _, p := range open {
			count[p]++
		}
	}
	out := map[int]bool{}
	for p, n := range count {
		if n >= 20 && n*2 > total {
			out[p] = true
		}
	}
	return out
}

func sorted(m map[string]*Device) []*Device {
	out := make([]*Device, 0, len(m))
	for _, d := range m {
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return ipLess(out[i].IP, out[j].IP) })
	return out
}

func ipLess(a, b string) bool {
	x, e1 := netip.ParseAddr(a)
	y, e2 := netip.ParseAddr(b)
	if e1 != nil || e2 != nil {
		return a < b
	}
	return x.Less(y)
}

func openPorts(ctx context.Context, ip string, list []int) []int {
	var mu sync.Mutex
	var wg sync.WaitGroup
	out := []int{}
	for _, p := range list {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d := net.Dialer{Timeout: 900 * time.Millisecond}
			c, err := d.DialContext(ctx, "tcp4", net.JoinHostPort(ip, strconv.Itoa(p)))
			if err != nil {
				return
			}
			c.Close()
			mu.Lock()
			out = append(out, p)
			mu.Unlock()
		}()
	}
	wg.Wait()
	sort.Ints(out)
	return out
}

// netbios спрашивает имя у Windows и Samba (UDP 137, node status).
func netbios(ctx context.Context, ip string) (name, mac string) {
	d := net.Dialer{Timeout: time.Second}
	c, err := d.DialContext(ctx, "udp4", net.JoinHostPort(ip, "137"))
	if err != nil {
		return "", ""
	}
	defer c.Close()
	q := []byte{0x53, 0x4e, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0x20}
	q = append(q, "CKAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"...) // имя «*»
	q = append(q, 0, 0, 0x21, 0, 1)
	c.SetDeadline(time.Now().Add(time.Second))
	if _, err := c.Write(q); err != nil {
		return "", ""
	}
	b := make([]byte, 1500)
	n, err := c.Read(b)
	if err != nil {
		return "", ""
	}
	return parseNetBIOS(b[:n])
}

func parseNetBIOS(b []byte) (name, mac string) {
	const head = 12 + 34 + 10 // заголовок, имя, тип+класс+ttl+длина
	if len(b) < head+1 || binary.BigEndian.Uint16(b) != 0x534e {
		return "", ""
	}
	n := int(b[head])
	names := b[head+1:]
	if len(names) < n*18 {
		return "", ""
	}
	for i := 0; i < n; i++ {
		e := names[i*18 : i*18+18]
		if e[15] == 0 && e[16]&0x80 == 0 { // рабочая станция, не группа
			s := strings.TrimSpace(string(e[:15]))
			if printable(s) {
				name = s
			}
			break
		}
	}
	if rest := names[n*18:]; len(rest) >= 6 {
		if m := net.HardwareAddr(rest[:6]).String(); m != "00:00:00:00:00:00" {
			mac = m
		}
	}
	return name, mac
}

func printable(s string) bool {
	for _, r := range s {
		if r < 33 || r > 126 {
			return false
		}
	}
	return s != ""
}
