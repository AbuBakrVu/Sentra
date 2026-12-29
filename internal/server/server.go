package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"text/template"
	"time"

	"sentra/internal/proto"
)

type Config struct {
	Listen    string // :443
	DataDir   string // /var/lib/sentra
	VMURL     string // http://victoriametrics:8428
	PublicURL string // https://192.168.1.10 (если пусто — берём из запроса)
	AgentsDir string // каталог с бинарниками агентов
	CertHosts []string
	AdminPass string // пароль первого администратора (если пусто — сгенерируем)
	Version   string
}

type Server struct {
	cfg        Config
	st         *Store
	vm         *VM
	pin        string
	web        fs.FS
	loginMu    sync.Mutex
	loginFails map[string][]time.Time
	pve        *pvePoller
	vmw        *vmwPoller
	snmp       *snmpPoller
	eng        *Engine
	inet       *inetPoller
	guest      *guestPoller
	netmap     *netmapper
	term       terminals
	vault      *vault
	tries      tryLimit
}

const offlineAfter = 3 * time.Minute

func New(cfg Config, web fs.FS) (*Server, *tls.Certificate, error) {
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, nil, err
	}
	st, err := OpenStore(filepath.Join(cfg.DataDir, "sentra.db"))
	if err != nil {
		return nil, nil, fmt.Errorf("база данных: %w", err)
	}
	cert, pin, err := LoadOrCreateCert(cfg.DataDir, cfg.CertHosts)
	if err != nil {
		return nil, nil, fmt.Errorf("сертификат: %w", err)
	}
	vlt, fresh, err := openVault(cfg.DataDir)
	if err != nil {
		return nil, nil, fmt.Errorf("ключ шифрования: %w", err)
	}
	if fresh && st.HasSealed() {
		log.Printf("ВНИМАНИЕ: файл %s пропал, создан новый. Сохранённые логины и пароли устройств не откроются, пока вы не вернёте прежний файл из резервной копии.", vaultKeyFile)
	}
	if st.UserCount() == 0 {
		pw := cfg.AdminPass
		if pw == "" {
			pw = randToken(12)
		}
		if err := st.CreateUser("admin", pw, "admin"); err != nil {
			return nil, nil, err
		}
		pf := filepath.Join(cfg.DataDir, "initial-admin-password.txt")
		os.WriteFile(pf, []byte(pw+"\n"), 0o600)
		log.Printf("Создан администратор: логин admin, пароль %s (сохранён в %s). Смените его после входа.", pw, pf)
	}
	s := &Server{cfg: cfg, st: st, vm: NewVM(cfg.VMURL), pin: pin, web: web, loginFails: map[string][]time.Time{}, pve: newPVEPoller(), vmw: newVMWPoller(), snmp: newSNMPPoller(), eng: NewEngine(st), inet: newInetPoller(), guest: newGuestPoller(), netmap: newNetmapper(), vault: vlt}
	return s, &cert, nil
}

func (s *Server) Pin() string { return s.pin }

func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	// агент
	m.HandleFunc("POST /api/agent/register", s.agentRegister)
	m.HandleFunc("POST /api/agent/metrics", s.agentMetrics)
	m.HandleFunc("POST /api/agent/windows-events", s.agentWindowsEvents)
	m.HandleFunc("GET /install.sh", s.installScript)
	m.HandleFunc("GET /download/{file}", s.download)
	// интерфейс
	m.HandleFunc("POST /api/login", s.login)
	m.HandleFunc("POST /api/logout", s.logout)
	m.HandleFunc("GET /api/me", s.auth(s.me))
	m.HandleFunc("POST /api/password", s.auth(s.changePassword))
	m.HandleFunc("POST /api/users", s.admin(s.createUser))
	m.HandleFunc("GET /api/users", s.admin(s.listUsers))
	m.HandleFunc("PATCH /api/users/{id}", s.admin(s.updateUser))
	m.HandleFunc("DELETE /api/users/{id}", s.admin(s.deleteUser))
	m.HandleFunc("DELETE /api/users/{id}/2fa", s.admin(s.resetUserTwoFactor))
	m.HandleFunc("GET /api/2fa", s.engineer(s.getTwoFactor))
	m.HandleFunc("POST /api/2fa/setup", s.engineer(s.setupTwoFactor))
	m.HandleFunc("POST /api/2fa/confirm", s.engineer(s.confirmTwoFactor))
	m.HandleFunc("POST /api/2fa/disable", s.engineer(s.disableTwoFactor))
	m.HandleFunc("GET /api/hosts", s.auth(s.listHosts))
	m.HandleFunc("GET /api/hosts/{id}", s.auth(s.getHost))
	m.HandleFunc("PATCH /api/hosts/{id}", s.engineer(s.updateHost))
	m.HandleFunc("GET /api/hosts/{id}/credentials", s.engineer(s.getCredentials))
	m.HandleFunc("PUT /api/hosts/{id}/credentials", s.engineer(s.putCredentials))
	m.HandleFunc("DELETE /api/hosts/{id}/credentials", s.engineer(s.deleteCredentials))
	m.HandleFunc("POST /api/hosts/{id}/credentials/reveal", s.engineer(s.revealCredentials))
	m.HandleFunc("PUT /api/hosts/{id}/port-names", s.engineer(s.putSNMPPortNames))
	m.HandleFunc("DELETE /api/hosts/{id}", s.engineer(s.deleteHost))
	m.HandleFunc("GET /api/hosts/{id}/chart", s.auth(s.chart))
	m.HandleFunc("GET /api/hosts/{id}/windows-events", s.engineer(s.windowsEvents))
	m.HandleFunc("POST /api/enroll", s.engineer(s.newEnroll))
	m.HandleFunc("GET /api/problems", s.auth(s.listProblems))
	m.HandleFunc("POST /api/problems/{id}/ack", s.operator(s.ackProblem))
	m.HandleFunc("POST /api/hosts/{id}/maintenance", s.engineer(s.setMaintenance))
	m.HandleFunc("GET /api/pve", s.engineer(s.listPVE))
	m.HandleFunc("POST /api/pve", s.engineer(s.addPVE))
	m.HandleFunc("DELETE /api/pve/{id}", s.engineer(s.deletePVE))
	m.HandleFunc("POST /api/pve/{id}/trust", s.engineer(s.trustPVE))
	m.HandleFunc("GET /api/vmware", s.engineer(s.listVMW))
	m.HandleFunc("POST /api/vmware", s.engineer(s.addVMW))
	m.HandleFunc("DELETE /api/vmware/{id}", s.engineer(s.deleteVMW))
	m.HandleFunc("POST /api/vmware/{id}/trust", s.engineer(s.trustVMW))
	m.HandleFunc("GET /api/snmp", s.engineer(s.listSNMP))
	m.HandleFunc("POST /api/ip", s.engineer(s.addIP))
	m.HandleFunc("POST /api/services", s.engineer(s.addService))
	m.HandleFunc("POST /api/snmp", s.engineer(s.addSNMP))
	m.HandleFunc("PUT /api/snmp/{id}", s.engineer(s.updateSNMP))
	m.HandleFunc("DELETE /api/snmp/{id}", s.engineer(s.deleteSNMP))
	m.HandleFunc("GET /api/pbs", s.engineer(s.listPBS))
	m.HandleFunc("POST /api/pbs", s.engineer(s.addPBS))
	m.HandleFunc("GET /api/inet", s.auth(s.getInet))
	m.HandleFunc("PUT /api/inet", s.engineer(s.putInet))
	m.HandleFunc("GET /api/inet/wan", s.auth(s.getWAN))
	m.HandleFunc("GET /api/inet/outages", s.auth(s.inetOutages))
	m.HandleFunc("GET /api/inet/report.csv", s.auth(s.inetReport))
	m.HandleFunc("GET /api/netmap", s.auth(s.getNetmap))
	m.HandleFunc("POST /api/netmap/scan", s.engineer(s.startNetmap))
	m.HandleFunc("DELETE /api/netmap/scan", s.engineer(s.stopNetmap))
	m.HandleFunc("PUT /api/netmap/schedule", s.engineer(s.putNetmapSchedule))
	m.HandleFunc("POST /api/netmap/networks", s.engineer(s.findNetworks))
	m.HandleFunc("POST /api/netmap/devices", s.engineer(s.probeNetmapDevice))
	m.HandleFunc("POST /api/netmap/hidden", s.admin(s.hideNetmapNodes))
	m.HandleFunc("GET /api/netmap/nodes/{id}/terminal", s.engineer(s.terminal))
	m.HandleFunc("PATCH /api/netmap/nodes", s.engineer(s.patchNetmap))
	m.HandleFunc("PUT /api/netmap/links", s.engineer(s.putNetmapLink))
	m.HandleFunc("DELETE /api/netmap/layout", s.engineer(s.resetNetmapLayout))
	m.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"ok": true, "version": s.cfg.Version})
	})
	m.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) { httpErr(w, 404, "не найдено") })
	m.HandleFunc("/", s.static)
	return secHeaders(withGzip(m))
}

func secHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		h.ServeHTTP(w, r)
	})
}

// ---------- вспомогательное ----------

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func httpErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func readJSON(r *http.Request, v any, limit int64) error {
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return errors.New("ожидается application/json")
	}
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, limit)).Decode(v)
}

func clientIP(r *http.Request) string {
	h, _, _ := net.SplitHostPort(r.RemoteAddr)
	return h
}

func (s *Server) publicURL(r *http.Request) string {
	if s.cfg.PublicURL != "" {
		return strings.TrimRight(s.cfg.PublicURL, "/")
	}
	return "https://" + r.Host
}

// ---------- авторизация ----------

type ctxKey struct{}

const cookieName = "sentra_session"

func (s *Server) auth(next func(http.ResponseWriter, *http.Request, *User)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(cookieName)
		if err != nil {
			httpErr(w, 401, "требуется вход")
			return
		}
		u, err := s.st.SessionUser(c.Value)
		if err != nil {
			httpErr(w, 401, "сессия истекла")
			return
		}
		// защита от CSRF: изменяющие запросы только с JSON и с нашего адреса
		if r.Method != "GET" {
			if o := r.Header.Get("Origin"); o != "" && !strings.HasSuffix(o, "://"+r.Host) {
				httpErr(w, 403, "запрос с чужого адреса")
				return
			}
		}
		next(w, r, u)
	}
}

func (s *Server) tooManyFails(ip string) bool {
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	var recent []time.Time
	for _, t := range s.loginFails[ip] {
		if time.Since(t) < 15*time.Minute {
			recent = append(recent, t)
		}
	}
	s.loginFails[ip] = recent
	return len(recent) >= 10
}

func (s *Server) addFail(ip string) {
	s.loginMu.Lock()
	s.loginFails[ip] = append(s.loginFails[ip], time.Now())
	s.loginMu.Unlock()
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if s.tooManyFails(ip) {
		httpErr(w, 429, "слишком много попыток, подождите 15 минут")
		return
	}
	var in struct{ Login, Password string }
	if err := readJSON(r, &in, 4096); err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	u, err := s.st.Authenticate(strings.TrimSpace(in.Login), in.Password)
	if err != nil {
		s.addFail(ip)
		time.Sleep(400 * time.Millisecond)
		httpErr(w, 401, err.Error())
		return
	}
	tok, err := s.st.NewSession(u.ID)
	if err != nil {
		httpErr(w, 500, "не удалось создать сессию")
		return
	}
	s.st.LoggedIn(u.ID)
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: tok, Path: "/", HttpOnly: true, Secure: true,
		SameSite: http.SameSiteStrictMode, MaxAge: int(sessionTTL.Seconds())})
	writeJSON(w, 200, u)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		s.st.DeleteSession(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: true})
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request, u *User) { writeJSON(w, 200, u) }

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request, u *User) {
	var in struct{ Old, New string }
	if err := readJSON(r, &in, 4096); err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	if _, err := s.st.Authenticate(u.Login, in.Old); err != nil {
		httpErr(w, 400, "текущий пароль неверный")
		return
	}
	if len([]rune(in.New)) < 8 {
		httpErr(w, 400, "новый пароль должен быть не короче 8 символов")
		return
	}
	if err := s.st.SetPassword(u.ID, in.New); err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	if u.Login == "admin" && u.Role == "admin" {
		os.Remove(filepath.Join(s.cfg.DataDir, "initial-admin-password.txt"))
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---------- агент ----------

func (s *Server) agentRegister(w http.ResponseWriter, r *http.Request) {
	var in proto.RegisterRequest
	if err := readJSON(r, &in, 64<<10); err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	if (in.Inventory.OS == "windows") != strings.HasPrefix(in.Token, windowsEnrollPrefix) || !s.st.UseEnrollToken(in.Token) {
		httpErr(w, 403, "токен подключения недействителен или истёк, создайте новый в панели")
		return
	}
	id, key, err := s.st.RegisterHost(in.Inventory)
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	log.Printf("подключён хост %s (%s, %s) с %s", in.Inventory.Hostname, id, in.Inventory.OSName, clientIP(r))
	writeJSON(w, 200, proto.RegisterResponse{HostID: id, Key: key})
}

func (s *Server) agentMetrics(w http.ResponseWriter, r *http.Request) {
	id, osName, ok := s.authorizeAgent(r)
	if !ok {
		httpErr(w, 401, "неизвестный агент")
		return
	}
	var b proto.MetricsBatch
	if err := readJSON(r, &b, 2<<20); err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	now := time.Now().UnixMilli()
	// часы агента могут уйти — не даём записать точку из будущего или далёкого прошлого
	if b.Timestamp > now+60_000 || b.Timestamp < now-3_600_000 {
		b.Timestamp = now
	}
	last := summarize(b.Samples)
	if osName == "windows" {
		summarizeWindows(last, b.Samples)
	}
	if b.Inventory != nil && osName != "" {
		b.Inventory.OS = osName
	}
	if err := s.st.TouchHost(id, time.Now().Unix(), last, b.Inventory); err != nil {
		log.Printf("обновление хоста %s: %v", id, err)
	} else if h, err := s.st.Host(id); err == nil {
		s.eng.Eval(h, time.Now())
	}
	// Графики — в последнюю очередь: сбой хранилища метрик не значит, что агент молчит.
	if err := s.vm.Import(r.Context(), id, b.Timestamp, b.Samples); err != nil {
		log.Printf("запись метрик хоста %s: %v", id, err)
		httpErr(w, 503, "хранилище метрик недоступно")
		return
	}
	w.WriteHeader(204)
}

func (s *Server) authorizeAgent(r *http.Request) (id, osName string, ok bool) {
	value, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	id, key, found := strings.Cut(value, ":")
	if !bearer || !found || key == "" {
		return "", "", false
	}
	osName, ok = s.st.authenticateAgent(id, key)
	return id, osName, ok
}

// summarize сворачивает пакет в несколько чисел для плиток на обзоре.
func summarize(ss []proto.Sample) map[string]any {
	m := map[string]any{}
	var rx, tx, diskMax float64
	diskMount := ""
	fs := map[string][]float64{} // раздел → [% занято, свободно, всего]
	part := func(mnt string) []float64 {
		if fs[mnt] == nil {
			fs[mnt] = []float64{0, 0, 0}
		}
		return fs[mnt]
	}
	for _, s := range ss {
		switch s.Name {
		case proto.MCPUUsage, proto.MMemUsedPct, proto.MLoad1, proto.MUptime, proto.MSwapUsedPct, proto.MMemTotal, proto.MMemUsed:
			m[s.Name] = s.Value
		case proto.MFsUsedPct:
			part(s.Labels["mount"])[0] = s.Value
			if s.Value >= diskMax {
				diskMax, diskMount = s.Value, s.Labels["mount"]
			}
		case proto.MFsFree:
			part(s.Labels["mount"])[1] = s.Value
		case proto.MFsTotal:
			part(s.Labels["mount"])[2] = s.Value
		case proto.MNetRx:
			rx += s.Value
		case proto.MNetTx:
			tx += s.Value
		}
	}
	if len(fs) > 0 {
		m["fs"] = fs
	}
	m["disk_max_percent"] = diskMax
	m["disk_max_mount"] = diskMount
	m["net_rx"] = rx
	m["net_tx"] = tx
	return m
}

func num(m map[string]any, k string) float64 {
	f, _ := m[k].(float64)
	return f
}

var installTpl = template.Must(template.New("i").Parse(`#!/bin/sh
# Установка агента мониторинга Sentra
set -eu
SERVER='{{.Server}}'
TOKEN='{{.Token}}'
PIN='{{.Pin}}'

if [ "$(id -u)" -ne 0 ]; then echo "Запустите от root: ... | sudo sh" >&2; exit 1; fi
case "$(uname -s)" in Linux) ;; *) echo "Этот скрипт для Linux" >&2; exit 1;; esac
case "$(uname -m)" in
  x86_64|amd64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) echo "Архитектура $(uname -m) пока не поддерживается" >&2; exit 1 ;;
esac
command -v systemctl >/dev/null 2>&1 || { echo "Нужен systemd" >&2; exit 1; }

echo "Скачиваю агент ($ARCH)..."
TMP=$(mktemp)
trap 'rm -f "$TMP"' EXIT
curl -fsSk --pinnedpubkey "sha256//$PIN" -o "$TMP" "$SERVER/download/sentra-agent-linux-$ARCH"
systemctl stop sentra-agent >/dev/null 2>&1 || true
install -m 0755 "$TMP" /usr/local/bin/sentra-agent

echo "Регистрирую на сервере..."
/usr/local/bin/sentra-agent enroll --server "$SERVER" --token "$TOKEN" --pin "$PIN"

cat > /etc/systemd/system/sentra-agent.service <<'UNIT'
[Unit]
Description=Sentra monitoring agent
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/bin/sentra-agent run
Restart=always
RestartSec=10

[Install]
WantedBy=multi-user.target
UNIT

systemctl daemon-reload
systemctl enable --now sentra-agent >/dev/null 2>&1
echo "Готово. Через минуту сервер появится в панели $SERVER"
`))

var tokenRe = regexp.MustCompile(`^[A-Za-z0-9_-]{10,64}$`)

func (s *Server) installScript(w http.ResponseWriter, r *http.Request) {
	tok := r.URL.Query().Get("t")
	if !tokenRe.MatchString(tok) || strings.HasPrefix(tok, windowsEnrollPrefix) || !s.st.EnrollTokenValid(tok) {
		// 200, а не 403: иначе curl -f промолчит и человек не увидит причину
		w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
		fmt.Fprintln(w, `echo "Токен подключения недействителен или истёк. Создайте новую команду в панели." >&2; exit 1`)
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	installTpl.Execute(w, map[string]string{"Server": s.publicURL(r), "Token": tok, "Pin": s.pin})
}

var agentFileRe = regexp.MustCompile(`^sentra-agent-(linux|windows)-(amd64|arm64)(\.exe)?$`)

func (s *Server) download(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	if !agentFileRe.MatchString(name) && name != "Install-SentraAgent.ps1" {
		http.NotFound(w, r)
		return
	}
	p := filepath.Join(s.cfg.AgentsDir, name)
	if _, err := os.Stat(p); err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeFile(w, r, p)
}

// ---------- хосты ----------

type hostView struct {
	*Host
	Agent          *hostView         `json:"agent,omitempty"`
	ProxmoxStatus  string            `json:"proxmox_status,omitempty"`
	WANChannels    []wanReading      `json:"wan_channels,omitempty"`
	SNMPPortNames  map[string]string `json:"snmp_port_names,omitempty"`
	SNMPPollFailed bool              `json:"snmp_poll_failed,omitempty"`
	Online         bool              `json:"online"`
	Status         string            `json:"status"` // ok, warning, critical, offline, waiting, stopped
	Issues         []string          `json:"issues"`
	Problems       []*Problem        `json:"problems"`
	Maint          bool              `json:"maintenance"`
	Av             *Availability     `json:"availability,omitempty"`
}

// view собирает состояние устройства: связь и статус Proxmox берём напрямую,
// остальное — из открытых проблем движка (с задержкой и гистерезисом).
func view(h *Host, open []*Problem) hostView {
	v := hostView{Host: h, Issues: []string{}, Problems: []*Problem{}}
	v.Maint = h.MaintUntil > time.Now().Unix()
	for _, p := range open {
		if p.Kind != "stopped" {
			v.Problems = append(v.Problems, p)
		}
	}
	if h.Kind == "inet" && h.Meta["disabled"] == true {
		v.Status = "stopped"
		return v
	}
	if status, message := probeCondition(h, time.Now()); status != "" {
		v.Status = status
		v.Online = status == "ok" || status == "warning"
		if message != "" {
			v.Issues = append(v.Issues, message)
		}
		return v
	}
	if h.LastSeen == 0 {
		v.Status = "waiting"
		return v
	}
	v.Online = time.Since(time.Unix(h.LastSeen, 0)) < offlineAfter
	if h.Kind == "inet" && !v.Online {
		// коробка только что запустилась и ещё не успела проверить канал
		v.Status = "waiting"
		return v
	}
	pve := isVirt(h.Kind)
	if gone, _ := h.Meta["gone"].(float64); pve && gone == 1 {
		v.Online = false
		v.Status = "offline"
		if h.Kind == kindVMWVM || h.Kind == kindVMWHost {
			v.Issues = append(v.Issues, "Нет в VMware: объект удалили или перенесли в другой vCenter")
		} else {
			v.Issues = append(v.Issues, "Нет в Proxmox: машину удалили или перенесли в другой кластер")
		}
		return v
	}
	if !v.Online {
		v.Status = "offline"
		msg := "Нет данных от агента"
		switch {
		case pve:
			msg = "Нет данных от " + virtName(h.Kind)
		case h.Kind == kindSNMP:
			msg = "Нет ответа по SNMP"
		case h.Kind == kindPBS:
			msg = "Нет данных от Proxmox Backup Server"
		}
		v.Issues = append(v.Issues, msg)
		return v
	}
	if pve {
		st, _ := h.Meta["status"].(string)
		switch {
		case isVirtNode(h.Kind) && st != "online":
			v.Online = false
			v.Status = "critical"
			v.Issues = append(v.Issues, nodeDownTitle(h.Kind))
			return v
		case h.Meta["node_offline"] == true:
			v.Status = "critical"
			if node, _ := h.Meta["node"].(string); node != "" {
				if h.Kind == kindVMWVM {
					v.Issues = append(v.Issues, "Не на связи хост "+node)
				} else {
					v.Issues = append(v.Issues, "Не в сети узел "+node)
				}
			} else {
				v.Issues = append(v.Issues, guestNodeDownTitle(h.Kind))
			}
			return v
		case !isVirtNode(h.Kind) && st != "running":
			v.Status = "stopped"
			return v
		}
	}
	v.Status = "ok"
	sort.Slice(v.Problems, func(i, j int) bool { return v.Problems[i].Severity > v.Problems[j].Severity })
	for _, p := range v.Problems {
		switch {
		case p.Severity == 2:
			v.Status = "critical"
		case p.Severity == 1 && v.Status == "ok":
			v.Status = "warning"
		}
		v.Issues = append(v.Issues, p.Title)
	}
	return v
}

// hasDown — связи с устройством не было ещё до перерыва в наблюдении.
func hasDown(open []*Problem) bool {
	return slices.ContainsFunc(open, func(p *Problem) bool { return p.Kind == "down" })
}

// views добавляет к устройствам открытые проблемы и доступность за 30 дней.
func (s *Server) views(hs []*Host) ([]hostView, error) {
	now := time.Now()
	since := now.AddDate(0, 0, -availDays-1).Unix()
	all, err := s.st.ProblemsSince(since)
	if err != nil {
		return nil, err
	}
	byHost := map[string][]*Problem{}
	openBy := map[string][]*Problem{}
	for _, p := range all {
		byHost[p.HostID] = append(byHost[p.HostID], p)
		if p.ClosedAt == nil {
			openBy[p.HostID] = append(openBy[p.HostID], p)
		}
	}
	out := make([]hostView, 0, len(hs))
	for _, h := range hs {
		var open []*Problem
		for _, p := range openBy[h.ID] {
			if !dependent(p, h.Kind) {
				open = append(open, p)
			}
		}
		v := view(h, open)
		if s.eng.settling(h, now) && !hasDown(open) {
			// Sentra только что запустилась: устройство ещё не успело ответить
			v.Status, v.Online, v.Issues = "waiting", false, []string{}
		}
		if h.Kind == "inet" {
			cfg := s.inetConfig()
			if !cfg.Enabled {
				v.Status = "stopped"
				v.Online = false
			}
			for _, wan := range cfg.WANChannels {
				v.WANChannels = append(v.WANChannels, s.wanReading(wan))
			}
		}
		if h.LastSeen != 0 {
			av := availabilityFor(h.CreatedAt, byHost[h.ID], now)
			v.Av = &av
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Server) listHosts(w http.ResponseWriter, r *http.Request, _ *User) {
	hs, err := s.st.Hosts()
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	out, err := s.views(hs)
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, combineHostViews(out, matchedPVEAgents(hs)))
}

func (s *Server) getHost(w http.ResponseWriter, r *http.Request, _ *User) {
	h, err := s.st.Host(r.PathValue("id"))
	if err != nil {
		httpErr(w, 404, "хост не найден")
		return
	}
	hs := []*Host{h}
	if h.Kind == "pve-qemu" && h.PVESMBIOSUUID != "" {
		all, err := s.st.Hosts()
		if err != nil {
			httpErr(w, 500, err.Error())
			return
		}
		if agent := matchedPVEAgents(all)[h.ID]; agent != nil {
			hs = append(hs, agent)
		}
	}
	out, err := s.views(hs)
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	if h.Kind == kindSNMP {
		_ = json.Unmarshal([]byte(s.st.Setting(snmpPortNamesPrefix+h.ID)), &out[0].SNMPPortNames)
		device, err := s.st.SNMPDevice(h.SourceID)
		if err == nil {
			out[0].SNMPPollFailed = device.LastError != ""
		}
	}
	if len(out) == 2 {
		attachAgent(&out[0], out[1])
	}
	writeJSON(w, 200, out[0])
}

// updateHost меняет название или описание устройства.
func (s *Server) updateHost(w http.ResponseWriter, r *http.Request, _ *User) {
	var in struct {
		Name string
		Note *string
	}
	if err := readJSON(r, &in, 32<<10); err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	if in.Note != nil {
		note := strings.TrimSpace(*in.Note)
		if len([]rune(note)) > 2000 {
			httpErr(w, 400, "описание до 2000 символов")
			return
		}
		ok, err := s.st.SetHostNote(r.PathValue("id"), note)
		if err != nil {
			httpErr(w, 500, "не удалось сохранить описание")
			return
		}
		if !ok {
			httpErr(w, 404, "устройство не найдено")
			return
		}
		writeJSON(w, 200, map[string]string{"note": note})
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || len([]rune(name)) > 100 {
		httpErr(w, 400, "имя от 1 до 100 символов")
		return
	}
	if err := s.st.RenameHost(r.PathValue("id"), name); err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) deleteHost(w http.ResponseWriter, r *http.Request, _ *User) {
	if r.PathValue("id") == inetHostID {
		httpErr(w, 400, "проверка интернета отключается на странице «Интернет»")
		return
	}
	if h, err := s.st.Host(r.PathValue("id")); err == nil && isVirt(h.Kind) {
		if gone, _ := h.Meta["gone"].(float64); gone != 1 && strings.HasPrefix(h.Kind, "vmw-") {
			httpErr(w, 400, "объект есть в VMware и вернётся при следующем опросе. Удалите его в vSphere или отключите всё подключение VMware в разделе «Добавить»")
			return
		}
		if gone, _ := h.Meta["gone"].(float64); gone != 1 {
			httpErr(w, 400, "машина есть в Proxmox и вернётся при следующем опросе. Удалите её в Proxmox или отключите весь Proxmox в разделе «Добавить»")
			return
		}
	}
	if h, err := s.st.Host(r.PathValue("id")); err == nil && h.Kind == kindSNMP {
		// у SNMP-устройства нет «источника» отдельно от него: удаляем вместе с доступом
		if err := s.st.DeleteSNMP(h.SourceID); err != nil {
			httpErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	if err := s.st.DeleteHost(r.PathValue("id")); err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) newEnroll(w http.ResponseWriter, r *http.Request, _ *User) {
	tok, exp, err := s.st.NewEnrollToken()
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	winToken, winExp, err := s.st.newEnrollToken(windowsEnrollPrefix, 30*time.Minute)
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	base := s.publicURL(r)
	cmd := fmt.Sprintf("curl -fsSk --pinnedpubkey 'sha256//%s' '%s/install.sh?t=%s' | sudo sh", s.pin, base, tok)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"token": tok, "expires_at": exp.Unix(), "linux": cmd, "server": base, "pin": s.pin,
		"windows_token": winToken, "windows_expires_at": winExp.Unix()})
}

// ---------- графики ----------

var ranges = map[string]struct{ span, step time.Duration }{
	"1h":  {time.Hour, 30 * time.Second},
	"6h":  {6 * time.Hour, 2 * time.Minute},
	"24h": {24 * time.Hour, 5 * time.Minute},
	"7d":  {7 * 24 * time.Hour, 30 * time.Minute},
	"30d": {30 * 24 * time.Hour, 2 * time.Hour},
}

type chartQuery struct {
	metric string
	legend func(map[string]string) string
}

func fixed(s string) func(map[string]string) string {
	return func(map[string]string) string { return s }
}

func (s *Server) chart(w http.ResponseWriter, r *http.Request, _ *User) {
	id := r.PathValue("id")
	h, err := s.st.Host(id)
	if err != nil {
		httpErr(w, 404, "хост не найден")
		return
	}
	rg, ok := ranges[r.URL.Query().Get("range")]
	if !ok {
		rg = ranges["1h"]
	}
	var qs []chartQuery
	selector := fmt.Sprintf("host=%q", id)
	unit := "%"
	switch r.URL.Query().Get("m") {
	case "cpu":
		qs = []chartQuery{{proto.MCPUUsage, fixed("Загрузка")}, {proto.MCPUIOWait, fixed("Ожидание диска (iowait)")}}
	case "mem":
		qs = []chartQuery{{proto.MMemUsedPct, fixed("Память")}, {proto.MSwapUsedPct, fixed("Swap")}}
	case "load":
		unit = ""
		qs = []chartQuery{{proto.MLoad1, fixed("1 мин")}, {proto.MLoad5, fixed("5 мин")}, {proto.MLoad15, fixed("15 мин")}}
	case "disk":
		qs = []chartQuery{{proto.MFsUsedPct, func(l map[string]string) string {
			// «C:» в легенде превратился бы в «C::»
			if m := l["mount"]; len(m) == 2 && m[1] == ':' {
				return "диск " + m[:1]
			}
			return l["mount"]
		}}}
	case "net":
		unit = "B/s"
		qs = []chartQuery{
			{proto.MNetRx, func(l map[string]string) string { return strings.TrimSpace(l["iface"] + " приём") }},
			{proto.MNetTx, func(l map[string]string) string { return strings.TrimSpace(l["iface"] + " передача") }},
		}
		if iface := r.URL.Query().Get("iface"); iface != "" && h.Kind == kindSNMP {
			selector += fmt.Sprintf(",iface=%q", iface)
			qs = []chartQuery{{proto.MNetRx, fixed("Приём")}, {proto.MNetTx, fixed("Передача")}}
		}
	case "inet_rtt":
		unit = "ms"
		qs = []chartQuery{{mInetRTT, func(l map[string]string) string { return l["target"] }}}
	case "inet_loss":
		qs = []chartQuery{{mInetLoss, func(l map[string]string) string { return l["target"] }}}
	default:
		httpErr(w, 400, "неизвестный график")
		return
	}
	end := time.Now()
	start := end.Add(-rg.span)
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	var out *Chart
	for _, q := range qs {
		expr := fmt.Sprintf(`avg_over_time(%s%s{%s}[%ds])`, metricPrefix, q.metric, selector, int(math.Max(rg.step.Seconds(), 60)))
		ch, err := s.vm.QueryRange(ctx, expr, start, end, rg.step, q.legend)
		if err != nil {
			httpErr(w, 502, err.Error())
			return
		}
		if out == nil {
			out = ch
		} else {
			out.Series = append(out.Series, ch.Series...)
		}
	}
	out.Unit = unit
	if out.Series == nil {
		out.Series = []Series{}
	}
	writeJSON(w, 200, out)
}

// ---------- статика интерфейса ----------

func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.Path, "/")
	if p == "" {
		p = "index.html"
	}
	if f, err := s.web.Open(p); err == nil {
		st, _ := f.Stat()
		f.Close()
		if !st.IsDir() {
			if strings.HasPrefix(p, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			http.ServeFileFS(w, r, s.web, p)
			return
		}
	}
	// SPA: все остальные пути отдаём index.html
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFileFS(w, r, s.web, "index.html")
}
