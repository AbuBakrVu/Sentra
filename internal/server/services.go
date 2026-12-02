package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	kindService    = "service"
	serviceTimeout = 5 * time.Second
	serviceWorkers = 16
)

type serviceConfig struct {
	Protocol string `json:"protocol"`
	Target   string `json:"target"`
	Interval int    `json:"interval"`
}

var errServiceAddress = errors.New("адрес недоступен для проверки")
var forbiddenServiceIPv6 = netip.MustParseAddr("fd00:ec2::254")

func allowedServiceIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsValid() && ip.Zone() == "" && !ip.IsUnspecified() && !ip.IsMulticast() &&
		!ip.IsLinkLocalUnicast() && ip.String() != "255.255.255.255" && ip != forbiddenServiceIPv6
}

func validServiceHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return allowedServiceIP(ip)
	}
	for _, label := range strings.Split(strings.TrimSuffix(host, "."), ".") {
		if len(label) > 63 || !hostnameRe.MatchString(label) {
			return false
		}
	}
	return len(host) <= 254
}

func servicePort(port string) (int, bool) {
	for _, ch := range port {
		if ch < '0' || ch > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(port)
	return n, err == nil && n > 0 && n <= 65535
}

func (c *serviceConfig) validate() error {
	c.Target = strings.TrimSpace(c.Target)
	if len(c.Target) > 2048 {
		return errors.New("адрес проверки до 2048 символов")
	}
	switch c.Interval {
	case 10, 30, 60, 300, 600:
	default:
		return errors.New("выберите интервал от 10 секунд до 10 минут")
	}
	switch c.Protocol {
	case "http":
		u, err := url.Parse(c.Target)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !validServiceHost(u.Hostname()) ||
			u.User != nil || strings.Contains(c.Target, "#") || strings.HasSuffix(u.Host, ":") {
			return errors.New("укажите полный URL http:// или https:// без учётных данных и фрагмента")
		}
		port, hasPort := servicePort(u.Port())
		if u.Port() != "" && !hasPort {
			return errors.New("порт должен быть от 1 до 65535")
		}
		host := strings.ToLower(u.Hostname())
		if ip, err := netip.ParseAddr(host); err == nil {
			host = ip.Unmap().String()
		}
		u.Host = host
		if hasPort && !(u.Scheme == "http" && port == 80 || u.Scheme == "https" && port == 443) {
			u.Host = net.JoinHostPort(host, strconv.Itoa(port))
		} else if strings.Contains(host, ":") {
			u.Host = "[" + host + "]"
		}
		if u.Path == "" {
			u.Path = "/"
		}
		c.Target = u.String()
	case "tcp":
		host, port, err := net.SplitHostPort(c.Target)
		n, ok := servicePort(port)
		if err != nil || !ok || !validServiceHost(host) {
			return errors.New("укажите адрес и порт, например 192.168.1.10:443")
		}
		if ip, err := netip.ParseAddr(host); err == nil {
			host = ip.Unmap().String()
		}
		c.Target = net.JoinHostPort(strings.ToLower(host), strconv.Itoa(n))
	default:
		return errors.New("выберите HTTP/HTTPS или TCP")
	}
	return nil
}

func (s *Server) addService(w http.ResponseWriter, r *http.Request, _ *User) {
	var in struct {
		serviceConfig
		Name string `json:"name"`
	}
	if err := readJSON(r, &in, 8192); err != nil {
		httpErr(w, 400, "Проверьте параметры службы")
		return
	}
	if err := in.validate(); err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len([]rune(name)) > 100 {
		httpErr(w, 400, "Название службы от 1 до 100 символов")
		return
	}

	id := "service-" + strings.ToLower(randToken(12))
	meta, _ := json.Marshal(in.serviceConfig)
	res, err := s.st.db.ExecContext(r.Context(), `INSERT INTO hosts(id,name,key_hash,kind,source_id,ext_id,meta,created_at)
 VALUES(?,?,'-',?,?,?,?,?) ON CONFLICT(source_id,ext_id) WHERE source_id!='' DO NOTHING`,
		id, name, kindService, kindService, in.Protocol+":"+in.Target, string(meta), time.Now().Unix())
	if err != nil {
		httpErr(w, 500, "Не удалось сохранить службу")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		httpErr(w, 409, "Эта служба уже проверяется")
		return
	}
	writeJSON(w, 201, map[string]string{"id": id, "name": name})
}

// Проверяем разрешённые IP и подключаемся по IP без повторного DNS-запроса.
func dialService(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{ip}
	} else if ips, err = net.DefaultResolver.LookupNetIP(ctx, "ip", host); err != nil {
		return nil, err
	}
	// Делим время между разрешёнными DNS-адресами, чтобы первый не исчерпал весь тайм-аут.
	var allowed []netip.Addr
	for _, ip := range ips {
		if allowedServiceIP(ip) {
			allowed = append(allowed, ip.Unmap())
		}
	}
	if len(allowed) == 0 {
		return nil, errServiceAddress
	}
	dialer := net.Dialer{}
	var lastErr error
	for i, ip := range allowed {
		if deadline, ok := ctx.Deadline(); ok {
			dialer.Timeout = time.Until(deadline) / time.Duration(len(allowed)-i)
		}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func newServiceClient() *http.Client {
	return &http.Client{
		Timeout: serviceTimeout,
		Transport: &http.Transport{
			DialContext:            dialService,
			DisableKeepAlives:      true,
			MaxResponseHeaderBytes: 64 << 10,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func serviceFailure(err error) string {
	var netErr net.Error
	var dnsErr *net.DNSError
	var certErr *tls.CertificateVerificationError
	switch {
	case errors.Is(err, errServiceAddress):
		return "Адрес недоступен для проверки"
	case errors.As(err, &netErr) && netErr.Timeout():
		return "Истекло время ожидания ответа"
	case errors.As(err, &dnsErr):
		return "DNS не разрешил имя службы"
	case errors.As(err, &certErr):
		return "Ошибка проверки сертификата HTTPS"
	default:
		return "Не удалось подключиться к службе"
	}
}

func checkService(ctx context.Context, client *http.Client, config serviceConfig) map[string]any {
	ctx, cancel := context.WithTimeout(ctx, serviceTimeout)
	defer cancel()
	start := time.Now()

	result := map[string]any{}
	if config.Protocol == "tcp" {
		conn, err := dialService(ctx, "tcp", config.Target)
		if err != nil {
			result["service_error"] = serviceFailure(err)
			return result
		}
		conn.Close()
	} else {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, config.Target, nil)
		if err != nil {
			result["service_error"] = "Некорректный URL службы"
			return result
		}
		resp, err := client.Do(req)
		if err != nil {
			result["service_error"] = serviceFailure(err)
			return result
		}
		resp.Body.Close()
		result["service_http_status"] = resp.StatusCode
		if resp.StatusCode < 200 || resp.StatusCode >= 400 {
			result["service_error"] = fmt.Sprintf("HTTP %d", resp.StatusCode)
			return result
		}
	}
	result["service_rtt_ms"] = float64(time.Since(start)) / float64(time.Millisecond)
	return result
}

func serviceCondition(h *Host, now time.Time) (string, string) {
	interval, _ := h.Meta["interval"].(float64)
	if h.LastSeen == 0 || now.Unix()-h.LastSeen >= int64(2*interval)+int64(serviceTimeout/time.Second) {
		return "waiting", "Ожидается проверка службы"
	}
	if message, _ := h.LastMetrics["service_error"].(string); message != "" {
		return "offline", message
	}
	return "ok", ""
}

type serviceTarget struct {
	id string
	serviceConfig
}

func (s *Store) dueServices(ctx context.Context, now int64) ([]serviceTarget, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,meta FROM hosts WHERE kind=?
 AND last_seen + CAST(json_extract(meta,'$.interval') AS INTEGER) <= ? ORDER BY last_seen,id`, kindService, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var targets []serviceTarget
	for rows.Next() {
		var t serviceTarget
		var meta string
		if err := rows.Scan(&t.id, &meta); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(meta), &t.serviceConfig); err != nil {
			return nil, err
		}
		targets = append(targets, t)
	}
	return targets, rows.Err()
}

func (s *Server) pollServices(ctx context.Context) {
	client := newServiceClient()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	done := make(chan string, serviceWorkers)
	active := make(map[string]bool)
	var workers sync.WaitGroup
	defer workers.Wait()

	schedule := func() {
		if len(active) >= serviceWorkers {
			return
		}
		targets, err := s.st.dueServices(ctx, time.Now().Unix())
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("проверки служб: %v", err)
			}
			return
		}
		for _, t := range targets {
			if len(active) >= serviceWorkers {
				break
			}
			if active[t.id] {
				continue
			}
			active[t.id] = true
			workers.Add(1)
			go func() {
				defer workers.Done()
				defer func() { done <- t.id }()
				s.pollService(ctx, client, t)
			}()
		}
	}

	schedule()
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-done:
			delete(active, id)
		case <-ticker.C:
			schedule()
		}
	}
}

func (s *Server) pollService(ctx context.Context, client *http.Client, target serviceTarget) {
	result := checkService(ctx, client, target.serviceConfig)
	if ctx.Err() != nil {
		return
	}
	now := time.Now()
	if err := s.st.TouchHost(target.id, now.Unix(), result, nil); err != nil {
		log.Printf("проверка службы %s: %v", target.id, err)
		return
	}
	if h, err := s.st.Host(target.id); err == nil && h.Kind == kindService {
		s.eng.Eval(h, now)
	}
}
