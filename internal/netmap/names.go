package netmap

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// Как узнаём имя, от самого точного способа к запасному. Ни один не требует
// пароля: устройства сообщают это всем, кто к ним подключается.
const (
	fromNetBIOS = "netbios"
	fromSMB     = "smb"
	fromRDP     = "rdp"
	fromDNS     = "dns"
	fromMDNS    = "mdns"
	fromCert    = "cert"
	fromWeb     = "web"
)

// identify узнаёт имя устройства. dns — серверы, у которых спрашиваем обратную зону.
func identify(ctx context.Context, d *Device, dns []string) {
	set := func(name, from string) bool {
		if name = cleanName(name, d.IP); name == "" || d.Name != "" {
			return d.Name != ""
		}
		d.Name, d.NameFrom = name, from
		return true
	}
	has := func(p int) bool { return slices.Contains(d.Ports, p) }

	name, mac := netbios(ctx, d.IP)
	if mac != "" {
		d.MAC = mac
	}
	if set(name, fromNetBIOS) {
		return
	}
	if has(445) && set(smbName(ctx, net.JoinHostPort(d.IP, "445")), fromSMB) {
		return
	}
	if has(3389) && set(rdpName(ctx, net.JoinHostPort(d.IP, "3389")), fromRDP) {
		return
	}
	if set(reverse(ctx, d.IP, "", 53), fromDNS) {
		return
	}
	for _, s := range dns {
		if set(reverse(ctx, d.IP, s, 53), fromDNS) {
			return
		}
	}
	if set(strings.TrimSuffix(reverse(ctx, d.IP, d.IP, 5353), ".local"), fromMDNS) {
		return
	}
	for _, p := range []int{8006, 8007, 443} {
		if has(p) && set(certName(ctx, net.JoinHostPort(d.IP, strconv.Itoa(p))), fromCert) {
			return
		}
	}
	for _, p := range []int{80, 443} {
		if has(p) && set(webName(ctx, d.IP, p), fromWeb) {
			return
		}
	}
}

// имена, которые ничего не говорят об устройстве
var (
	genericName = regexp.MustCompile(`(?i)^(localhost|localdomain|router|gateway|device|default(\..*)?|unknown|user|index|home|main|login|log ?in|sign ?in|welcome.*|untitled.*|document|web|web ?(ui|server|interface|manager)|admin.*|administration|loading.*|redirect.*|error.*|test ?page.*|it works.*|apache.*|nginx.*|iis.*|.*not found.*|.*unauthorized.*|.*forbidden.*|.*bad request.*|\d{3}\b.*|вход.*|авторизация|главная|добро пожаловать.*)$`)
	spaces      = regexp.MustCompile(`\s+`)
)

func cleanName(s, ip string) string {
	if !utf8.ValidString(s) {
		return ""
	}
	s = strings.ReplaceAll(s, ip, "")
	s = spaces.ReplaceAllString(strings.Map(func(r rune) rune {
		if r < 32 || r == 127 || r == utf8.RuneError {
			return ' '
		}
		return r
	}, s), " ")
	s = strings.Trim(s, " .-–—|:,()[]")
	if s == "" || genericName.MatchString(s) || strings.Contains(s, "*") {
		return ""
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return ""
	}
	// провайдерские заглушки вида 192-168-1-5.lan
	if strings.Contains(s, strings.ReplaceAll(ip, ".", "-")) {
		return ""
	}
	if r := []rune(s); len(r) > 60 {
		s = strings.TrimSpace(string(r[:60])) + "…"
	}
	return s
}

// reverse спрашивает имя по адресу. Пустой server — системный DNS. На порту
// 5353 само устройство отвечает по mDNS: принтеры, Mac, часть Linux.
func reverse(ctx context.Context, ip, server string, port int) string {
	ctx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
	defer cancel()
	r := net.DefaultResolver
	if server != "" {
		r = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "udp4", net.JoinHostPort(server, strconv.Itoa(port)))
		}}
	}
	names, err := r.LookupAddr(ctx, ip)
	if err != nil || len(names) == 0 {
		return ""
	}
	return strings.TrimSuffix(names[0], ".")
}

func dial(ctx context.Context, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: 1500 * time.Millisecond}
	c, err := d.DialContext(ctx, "tcp4", addr)
	if err == nil {
		c.SetDeadline(time.Now().Add(3 * time.Second))
	}
	return c, err
}

// Имя читаем до проверки подлинности и ничего не отправляем в ответ, поэтому
// самоподписанный сертификат здесь не помеха.
func tlsConfig() *tls.Config {
	return &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS10}
}

func certOf(c net.Conn) string {
	t := tls.Client(c, tlsConfig())
	if t.Handshake() != nil {
		return ""
	}
	certs := t.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return ""
	}
	if cn := certs[0].Subject.CommonName; cn != "" {
		return cn
	}
	if n := certs[0].DNSNames; len(n) > 0 {
		return n[0]
	}
	return ""
}

func certName(ctx context.Context, addr string) string {
	c, err := dial(ctx, addr)
	if err != nil {
		return ""
	}
	defer c.Close()
	// имя вида «Router Self-Signed» именем устройства не считаем
	if cn := certOf(c); !strings.Contains(cn, " ") {
		return cn
	}
	return ""
}

// rdpName: сертификат удалённого рабочего стола Windows выпускает сама себе на
// полное имя компьютера.
func rdpName(ctx context.Context, addr string) string {
	c, err := dial(ctx, addr)
	if err != nil {
		return ""
	}
	defer c.Close()
	// запрос соединения X.224 с предложением TLS и CredSSP
	if _, err := c.Write([]byte{3, 0, 0, 19, 14, 0xe0, 0, 0, 0, 0, 0, 1, 0, 8, 0, 3, 0, 0, 0}); err != nil {
		return ""
	}
	b := make([]byte, 19)
	if _, err := io.ReadFull(c, b); err != nil || b[5] != 0xd0 || b[11] != 2 {
		return ""
	}
	return certOf(c)
}

// smbName: в самом начале входа в общие папки Windows и Samba называют себя.
// Дальше первого шага не идём, попытки входа нет.
func smbName(ctx context.Context, addr string) string {
	c, err := dial(ctx, addr)
	if err != nil {
		return ""
	}
	defer c.Close()
	send := func(cmd uint16, id uint64, body []byte) ([]byte, bool) {
		h := make([]byte, 64)
		copy(h, "\xfeSMB")
		binary.LittleEndian.PutUint16(h[4:], 64)
		binary.LittleEndian.PutUint16(h[12:], cmd)
		binary.LittleEndian.PutUint16(h[14:], 31)
		binary.LittleEndian.PutUint64(h[24:], id)
		msg := append(h, body...)
		out := binary.BigEndian.AppendUint32(nil, uint32(len(msg)))
		if _, err := c.Write(append(out, msg...)); err != nil {
			return nil, false
		}
		l := make([]byte, 4)
		if _, err := io.ReadFull(c, l); err != nil {
			return nil, false
		}
		n := binary.BigEndian.Uint32(l) & 0xffffff
		if n < 64 || n > 1<<16 {
			return nil, false
		}
		r := make([]byte, n)
		_, err := io.ReadFull(c, r)
		return r, err == nil && bytes.HasPrefix(r, []byte("\xfeSMB"))
	}

	neg := make([]byte, 36)
	neg[0], neg[2], neg[4] = 36, 4, 1 // четыре версии протокола, подпись возможна
	copy(neg[12:], "sentra-discovery")
	for _, v := range []uint16{0x0202, 0x0210, 0x0300, 0x0302} {
		neg = binary.LittleEndian.AppendUint16(neg, v)
	}
	if _, ok := send(0, 0, neg); !ok {
		return ""
	}
	ntlm := append([]byte("NTLMSSP\x00\x01\x00\x00\x00"), 0x07, 0x82, 0x08, 0xa2)
	ntlm = append(ntlm, make([]byte, 24)...)
	ntlm = ntlm[:40]
	token := spnego(ntlm)
	setup := make([]byte, 24)
	setup[0], setup[3] = 25, 1
	binary.LittleEndian.PutUint16(setup[12:], 88)
	binary.LittleEndian.PutUint16(setup[14:], uint16(len(token)))
	r, ok := send(1, 1, append(setup, token...))
	if !ok {
		return ""
	}
	return ntlmName(r)
}

func spnego(ntlm []byte) []byte {
	der := func(tag byte, parts ...[]byte) []byte {
		body := bytes.Join(parts, nil)
		return append([]byte{tag, byte(len(body))}, body...) // короче 128 байт
	}
	mech := der(0xa0, der(0x30, []byte{6, 10, 0x2b, 6, 1, 4, 1, 0x82, 0x37, 2, 2, 10}))
	return der(0x60, []byte{6, 6, 0x2b, 6, 1, 5, 5, 2}, der(0xa0, der(0x30, mech, der(0xa2, der(4, ntlm)))))
}

// ntlmName достаёт из ответа NTLM имя компьютера.
func ntlmName(b []byte) string {
	i := bytes.Index(b, []byte("NTLMSSP\x00\x02\x00\x00\x00"))
	if i < 0 || len(b) < i+48 {
		return ""
	}
	b = b[i:]
	n, off := int(binary.LittleEndian.Uint16(b[40:])), int(binary.LittleEndian.Uint32(b[44:]))
	if off < 48 || off > len(b) || n > len(b)-off {
		return ""
	}
	netbios, dns := "", ""
	for info := b[off : off+n]; len(info) >= 4; {
		id, l := binary.LittleEndian.Uint16(info), int(binary.LittleEndian.Uint16(info[2:]))
		if id == 0 || len(info) < 4+l {
			break
		}
		u := make([]uint16, l/2)
		for j := range u {
			u[j] = binary.LittleEndian.Uint16(info[4+2*j:])
		}
		switch id {
		case 1:
			netbios = string(utf16.Decode(u))
		case 3:
			dns = string(utf16.Decode(u))
		}
		info = info[4+l:]
	}
	if strings.Contains(dns, ".") || netbios == "" {
		return dns
	}
	return netbios
}

var (
	titleRe = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	realmRe = regexp.MustCompile(`(?i)realm="([^"]+)"`)
	entity  = strings.NewReplacer("&nbsp;", " ", "&amp;", "&", "&quot;", `"`, "&#39;", "'", "&lt;", "<", "&gt;", ">", "&reg;", "", "&trade;", "")
)

// webName — заголовок страницы управления: у принтеров, камер и роутеров там
// обычно модель.
func webName(ctx context.Context, ip string, port int) string {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	scheme := "http"
	if port == 443 {
		scheme = "https"
	}
	tr := &http.Transport{TLSClientConfig: tlsConfig(), DisableKeepAlives: true,
		// перенаправление на другой адрес не должно увести сканер наружу
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			_, p, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			var d net.Dialer
			return d.DialContext(ctx, "tcp4", net.JoinHostPort(ip, p))
		}}
	client := http.Client{Transport: tr, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 3 || r.URL.Hostname() != ip {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, "GET", scheme+"://"+net.JoinHostPort(ip, strconv.Itoa(port))+"/", nil)
	if err != nil {
		return ""
	}
	res, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	if m := realmRe.FindStringSubmatch(res.Header.Get("WWW-Authenticate")); m != nil {
		return m[1]
	}
	if res.StatusCode != 200 {
		return ""
	}
	body, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if m := titleRe.FindSubmatch(body); m != nil {
		return entity.Replace(string(m[1]))
	}
	return ""
}

// dnsServers — найденные в сети серверы DNS: контроллер домена знает имена
// всех компьютеров, даже если они сами не отвечают.
func dnsServers(devices []*Device, own string) []string {
	var out []string
	if own != "" {
		out = append(out, own)
	}
	for pass := range 2 { // сначала Windows Server, потом остальные
		for _, d := range devices {
			if slices.Contains(d.Ports, 53) && slices.Contains(d.Ports, 445) == (pass == 0) && !slices.Contains(out, d.IP) && len(out) < 4 {
				out = append(out, d.IP)
			}
		}
	}
	return out
}
