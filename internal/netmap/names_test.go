package netmap

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"

	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"testing"
	"time"
	"unicode/utf16"

	"sentra/internal/snmp"
)

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		"BUH-PC1": "BUH-PC1", " HP LaserJet M404\n  192.168.1.5 ": "HP LaserJet M404", "Касса 2": "Касса 2",
		"localhost": "", "Login": "", "404 Not Found": "", "192.168.1.5": "", "host-192-168-1-5.isp.ru": "", "*.company.ru": "",
		"Авторизация": "", "\xcf\xf0\xe8": "", "Welcome to nginx!": "", "10.0.0.1": "", "gw.office.lan": "gw.office.lan",
	} {
		if got := cleanName(in, "192.168.1.5"); got != want {
			t.Errorf("%q: %q, ожидалось %q", in, got, want)
		}
	}
}

func TestNTLMName(t *testing.T) {
	build := func(netbios, dns string) []byte {
		var info []byte
		add := func(id uint16, s string) {
			u := utf16.Encode([]rune(s))
			info = binary.LittleEndian.AppendUint16(info, id)
			info = binary.LittleEndian.AppendUint16(info, uint16(2*len(u)))
			for _, c := range u {
				info = binary.LittleEndian.AppendUint16(info, c)
			}
		}
		add(2, "OFFICE")
		add(1, netbios)
		add(3, dns)
		info = append(info, 0, 0, 0, 0)
		b := make([]byte, 56)
		copy(b, "NTLMSSP\x00\x02")
		binary.LittleEndian.PutUint16(b[40:], uint16(len(info)))
		binary.LittleEndian.PutUint32(b[44:], 56)
		return append([]byte("заголовок"), append(b, info...)...)
	}
	if n := ntlmName(build("BUH-PC1", "buh-pc1.office.lan")); n != "buh-pc1.office.lan" {
		t.Error(n)
	}
	b := build("BUH-PC1", "BUH-PC1")
	if n := ntlmName(b); n != "BUH-PC1" {
		t.Error(n)
	}
	for i := range b {
		ntlmName(b[:i]) // обрезанный ответ не роняет разбор
	}
}

func cert(t *testing.T, cn string) tls.Certificate {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: cn}, NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func TestRDPAndCertName(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	c := cert(t, "KASSA-2.office.lan")
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		io.ReadFull(conn, make([]byte, 19))
		conn.Write([]byte{3, 0, 0, 19, 14, 0xd0, 0, 0, 0x12, 0x34, 0, 2, 0, 8, 0, 2, 0, 0, 0})
		tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{c}}).Handshake()
	}()
	if n := rdpName(context.Background(), l.Addr().String()); n != "KASSA-2.office.lan" {
		t.Errorf("RDP: %q", n)
	}
}

func TestWebName(t *testing.T) {
	h := func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			http.Redirect(w, r, "/start", 302)
		default:
			io.WriteString(w, "<html><TITLE>\n Kyocera&nbsp;ECOSYS M2040dn </title>")
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(h))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	if n := cleanName(webName(context.Background(), "127.0.0.1", port), "127.0.0.1"); n != "Kyocera ECOSYS M2040dn" {
		t.Errorf("заголовок: %q", n)
	}
}

func TestDNSServers(t *testing.T) {
	d := []*Device{{IP: "10.0.0.1", Ports: []int{53, 80}}, {IP: "10.0.0.5", Ports: []int{53, 445}}, {IP: "10.0.0.9", Ports: []int{80}}}
	if got := dnsServers(d, "10.0.0.8"); !slices.Equal(got, []string{"10.0.0.8", "10.0.0.5", "10.0.0.1"}) {
		t.Error(got)
	}
}

func TestManual(t *testing.T) {
	m := scanAt(1000, network())
	one := func(d ...*Device) *Map { return Build(nil, d, nil) }

	// новое устройство из проверенной сети встаёт к своей сети
	n, _ := m.Insert("10.0.0.77", one(&Device{IP: "10.0.0.77", Alive: true, Name: "cam", NameFrom: "web", Ports: []int{554}}))
	if n.Type != "camera" || n.State != "up" || find(t, m, "10.0.0.77", "net:10.0.0.0/24").Kind != "guess" {
		t.Errorf("%+v", n)
	}
	// коммутатор, который сам назвал соседа, подключается к нему
	sw := &Device{IP: "10.5.0.2", Alive: true, HasSNMP: true, Topology: &snmp.Topology{MACs: []string{"02:00:00:00:09:09"}, IPs: []string{"10.5.0.2"},
		Neighbors: []snmp.Neighbor{{Proto: "lldp", LocalPort: "sfp1", RemotePort: "Gi0/7", Name: "core", MAC: mCore}}}}
	m.Insert("10.5.0.2", one(sw))
	if l := find(t, m, "10.5.0.2", "10.0.0.2"); l.Via != "lldp" {
		t.Errorf("%+v", l)
	}
	// молчащий адрес тоже остаётся
	if n, _ := m.Insert("10.0.0.200", one()); n.State != "gone" {
		t.Errorf("%+v", n)
	}
	// повторная проверка обновляет сведения, но не связи
	links := len(m.Links)
	if n, _ := m.Insert("10.0.0.11", one(&Device{IP: "10.0.0.11", Alive: true, Name: "buh-1", NameFrom: "rdp"})); n.Name != "buh-1" || len(m.Links) != links {
		t.Errorf("%+v", n)
	}
	// второй адрес маршрутизатора — то же устройство
	if n, _ := m.Insert("10.0.1.1", one(&Device{IP: "10.0.1.1", Alive: true})); n.ID != "10.0.0.1" {
		t.Errorf("%+v", n)
	}

	// после сканирования ручные адреса на месте и не устаревают
	m.KeepManual([]string{"10.5.0.2", "10.0.0.200"})
	next := scanAt(1000+40*86400, network())
	Merge(m, next)
	next.KeepManual([]string{"10.5.0.2", "10.0.0.200", "203.0.113.5"})
	for _, ip := range []string{"10.5.0.2", "10.0.0.200", "203.0.113.5"} {
		if n := node(t, next, ip); !n.Manual || n.State != "gone" {
			t.Errorf("%+v", n)
		}
	}
	find(t, next, "10.5.0.2", "10.0.0.2")
}

// Устройство, добавленное по IP, сразу встаёт на свой порт: о нём спрашивают
// коммутаторы, которые уже есть на карте.
func TestInsertAtPort(t *testing.T) {
	net := network()
	var switches []*Device
	for _, d := range net {
		if d.Topology != nil {
			switches = append(switches, d)
		}
	}
	without := func(ips ...string) *Map {
		return Build([]netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")}, slices.DeleteFunc(slices.Clone(net), func(d *Device) bool { return slices.Contains(ips, d.IP) }), nil)
	}
	add := func(m *Map, d *Device) (*Node, bool) {
		return m.Insert(d.IP, m.Around(d.IP, []*Device{d}, switches, nil))
	}

	// один на порту
	m := without("10.0.0.11")
	n, ok := add(m, &Device{IP: "10.0.0.11", Alive: true, MAC: mPC1})
	if l := find(t, m, "10.0.0.11", "10.0.0.3"); !ok || l.Kind != "direct" || l.Via != "fdb" {
		t.Errorf("%v %+v", ok, l)
	}
	if to, port := m.Place(n); to == nil || to.ID != "10.0.0.3" || port != "1" {
		t.Errorf("%+v %s", to, port)
	}
	// второй на том же порту: появляется коммутатор без управления, сосед переезжает за него
	m = without("10.0.0.13")
	find(t, m, "10.0.0.12", "10.0.0.3")
	n, _ = add(m, &Device{IP: "10.0.0.13", MAC: mPC3})
	hub := hubID("10.0.0.3", "2")
	find(t, m, hub, "10.0.0.3")
	find(t, m, hub, "10.0.0.12")
	find(t, m, hub, "10.0.0.13")
	if to, port := m.Place(n); to == nil || to.ID != "10.0.0.3" || port != "2" {
		t.Errorf("%+v %s", to, port)
	}
	for _, l := range m.Links {
		if l.A == "10.0.0.3" && l.B == "10.0.0.12" || l.B == "10.0.0.3" && l.A == "10.0.0.12" {
			t.Error("осталась старая связь")
		}
	}
	// машина на узле виртуализации
	m = without("10.0.0.21")
	add(m, &Device{IP: "10.0.0.21", Alive: true, MAC: mVM})
	if l := find(t, m, "10.0.0.21", "10.0.0.20"); l.Kind != "vm" {
		t.Errorf("%+v", l)
	}
	// MAC узнаём у маршрутизатора, даже если само устройство молчит
	m = without("10.0.0.11")
	net[0].Topology.ARP = map[string]string{"10.0.0.11": mPC1}
	n, ok = m.Insert("10.0.0.11", m.Around("10.0.0.11", nil, switches, nil))
	if !ok || n.State != "silent" || n.MAC != mPC1 {
		t.Errorf("%v %+v", ok, n)
	}
	// было «где-то в сети», при повторной проверке нашёлся порт
	m = without("10.0.0.11")
	m.Insert("10.0.0.11", Build(nil, []*Device{{IP: "10.0.0.11", Alive: true}}, nil))
	find(t, m, "10.0.0.11", "net:10.0.0.0/24")
	if _, ok = add(m, &Device{IP: "10.0.0.11", Alive: true}); !ok {
		t.Error("место не нашлось")
	}
	find(t, m, "10.0.0.11", "10.0.0.3")
	for _, l := range m.Links {
		if l.Kind == "guess" && (l.A == "10.0.0.11" || l.B == "10.0.0.11") {
			t.Error("осталась догадка")
		}
	}
	// ничего не знаем — как раньше, к сети
	m = without()
	if _, ok = add(m, &Device{IP: "10.0.0.77", Alive: true}); ok {
		t.Error("место придумано")
	}
	find(t, m, "10.0.0.77", "net:10.0.0.0/24")
}
