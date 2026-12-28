package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"sentra/internal/netmap"
	"sentra/internal/remote"
)

// Консоль устройства в браузере. Подключается сам сервер Sentra, только к
// устройствам, которые есть на карте. Пароли не сохраняются и в журнал не пишутся.

const (
	hostKeysKey     = "terminal_host_keys"
	terminalMax     = 30 // открытых консолей на весь сервер
	terminalIdle    = 30 * time.Minute
	terminalRecheck = 20 * time.Second // не закрыли ли доступ тому, кто сидит в консоли
)

type terminals struct {
	mu   sync.Mutex
	open int
	keys sync.Mutex
}

func (t *terminals) enter() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.open >= terminalMax {
		return false
	}
	t.open++
	return true
}

func (t *terminals) leave() {
	t.mu.Lock()
	t.open--
	t.mu.Unlock()
}

// termMsg — служебное сообщение. Сам ввод и вывод консоли идут двоичными кадрами.
type termMsg struct {
	Type string `json:"type"` // open, trust, answer, resize → ← hostkey, prompt, ready, error, closed

	Proto    string `json:"proto,omitempty"`
	Port     int    `json:"port,omitempty"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	Cols     int    `json:"cols,omitempty"`
	Rows     int    `json:"rows,omitempty"`

	OK   bool   `json:"ok,omitempty"`
	Text string `json:"text,omitempty"`
	Echo bool   `json:"echo,omitempty"`

	Key     *remote.HostKey `json:"key,omitempty"`
	Changed bool            `json:"changed,omitempty"`
}

func termSize(cols, rows int) (int, int) {
	return min(max(cols, 20), 500), min(max(rows, 5), 300)
}

func (s *Server) hostKeys() map[string]remote.HostKey {
	out := map[string]remote.HostKey{}
	json.Unmarshal([]byte(s.st.Setting(hostKeysKey)), &out)
	return out
}

func (s *Server) saveHostKey(addr string, k remote.HostKey) error {
	s.term.keys.Lock()
	defer s.term.keys.Unlock()
	keys := s.hostKeys()
	keys[addr] = k
	raw, _ := json.Marshal(keys)
	return s.st.SetSetting(hostKeysKey, string(raw))
}

func (s *Server) terminal(w http.ResponseWriter, r *http.Request, u *User) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		httpErr(w, 400, "Консоль открывается со страницы карты сети")
		return
	}
	// чужая страница могла бы открыть консоль от имени вошедшего человека
	if o := r.Header.Get("Origin"); o == "" || !strings.HasSuffix(o, "://"+r.Host) {
		httpErr(w, 403, "запрос с чужого адреса")
		return
	}
	id := r.PathValue("id")
	m := s.netmapData()
	i := slices.IndexFunc(m.Nodes, func(n *netmap.Node) bool { return n.ID == id && n.IP != "" })
	if i < 0 {
		httpErr(w, 404, "Устройства нет на карте")
		return
	}
	ip := m.Nodes[i].IP
	if !s.term.enter() {
		httpErr(w, 503, "Открыто слишком много консолей")
		return
	}
	defer s.term.leave()
	c, err := websocket.Accept(w, r, nil) // сам отвечает на ошибку
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(1 << 20)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	t := &termConn{s: s, c: c, ctx: ctx, cancel: cancel, control: make(chan termMsg, 4)}
	t.touch()
	go t.read()
	go t.guard(r, u)
	t.run(ip, u)
}

type termConn struct {
	s       *Server
	c       *websocket.Conn
	ctx     context.Context
	cancel  context.CancelFunc
	control chan termMsg

	mu   sync.Mutex
	sess remote.Session
	last time.Time
	why  string // почему закрыли мы сами
}

func (t *termConn) touch() {
	t.mu.Lock()
	t.last = time.Now()
	t.mu.Unlock()
}

func (t *termConn) send(m termMsg) error {
	raw, _ := json.Marshal(m)
	return t.write(websocket.MessageText, raw)
}

func (t *termConn) write(kind websocket.MessageType, p []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return t.c.Write(ctx, kind, p)
}

// read принимает всё, что присылает браузер. Закрытая вкладка отменяет ctx.
func (t *termConn) read() {
	defer t.cancel()
	for {
		kind, p, err := t.c.Read(t.ctx)
		if err != nil {
			return
		}
		t.touch()
		t.mu.Lock()
		sess := t.sess
		t.mu.Unlock()
		if kind == websocket.MessageBinary {
			if sess != nil {
				if _, err := sess.Write(p); err != nil {
					return
				}
			}
			continue
		}
		var m termMsg
		if json.Unmarshal(p, &m) != nil {
			return
		}
		if m.Type == "resize" {
			if sess != nil {
				sess.Resize(termSize(m.Cols, m.Rows))
			}
			continue
		}
		select {
		case t.control <- m:
		default: // отвечать не на что
		}
	}
}

// guard закрывает консоль, когда человек вышел, потерял права или ушёл.
func (t *termConn) guard(r *http.Request, u *User) {
	token := ""
	if c, err := r.Cookie(cookieName); err == nil {
		token = c.Value
	}
	tick := time.NewTicker(terminalRecheck)
	defer tick.Stop()
	for {
		select {
		case <-t.ctx.Done():
			return
		case <-tick.C:
		}
		now, err := t.s.st.SessionUser(token)
		t.mu.Lock()
		idle := time.Since(t.last) > terminalIdle
		switch {
		case err != nil || now.ID != u.ID:
			t.why = "Сеанс в Sentra завершён, консоль закрыта"
		case !now.can(roleEngineer):
			t.why = "Ваша роль больше не даёт доступа к консоли"
		case idle:
			t.why = "Консоль закрыта: полчаса не было ввода"
		}
		stop := t.why != ""
		t.mu.Unlock()
		if !stop {
			pctx, cancel := context.WithTimeout(t.ctx, 15*time.Second)
			stop = t.c.Ping(pctx) != nil
			cancel()
		}
		if stop {
			t.mu.Lock()
			sess := t.sess
			t.mu.Unlock()
			if sess != nil {
				sess.Close() // run дочитает конец и попрощается с браузером
			} else {
				t.cancel()
			}
			return
		}
	}
}

// ask ждёт ответа человека на вопрос.
func (t *termConn) ask(q termMsg, want string) (termMsg, error) {
	if err := t.send(q); err != nil {
		return termMsg{}, err
	}
	timeout := time.After(2 * time.Minute)
	for {
		select {
		case <-t.ctx.Done():
			return termMsg{}, t.ctx.Err()
		case <-timeout:
			return termMsg{}, errors.New("Ответа не было две минуты, подключение отменено")
		case m := <-t.control:
			if m.Type == want {
				return m, nil
			}
		}
	}
}

func (t *termConn) run(ip string, u *User) {
	var in termMsg
	select {
	case <-t.ctx.Done():
		return
	case <-time.After(30 * time.Second):
		return
	case in = <-t.control:
	}
	in.User = strings.TrimSpace(in.User)
	cols, rows := termSize(in.Cols, in.Rows)
	addr := net.JoinHostPort(ip, strconv.Itoa(in.Port))
	var sess remote.Session
	var err error
	switch {
	case in.Type != "open" || in.Proto != "ssh" && in.Proto != "telnet":
		err = errors.New("Неизвестный способ подключения")
	case in.Port < 1 || in.Port > 65535:
		err = errors.New("Порт должен быть от 1 до 65535")
	case in.Proto == "telnet":
		sess, err = remote.DialTelnet(t.ctx, addr, cols, rows)
	case in.User == "" || len(in.User) > 200:
		err = errors.New("Укажите логин")
	default:
		sess, err = t.ssh(addr, in, cols, rows)
	}
	who := addr
	if in.Proto == "ssh" {
		who = strconv.Quote(in.User) + " на " + addr
	}
	if err != nil {
		if t.ctx.Err() == nil {
			log.Printf("консоль: %s не подключился по %s, %s: %v", u.Login, in.Proto, who, err)
			t.send(termMsg{Type: "error", Text: err.Error()})
			t.c.Close(websocket.StatusNormalClosure, "")
		}
		return
	}
	defer sess.Close()
	stop := context.AfterFunc(t.ctx, func() { sess.Close() })
	defer stop()
	t.mu.Lock()
	t.sess = sess
	t.mu.Unlock()
	started := time.Now()
	log.Printf("консоль: %s подключился по %s, %s", u.Login, in.Proto, who)
	defer func() {
		log.Printf("консоль: %s отключился, %s, %s", u.Login, who, time.Since(started).Round(time.Second))
	}()
	if t.send(termMsg{Type: "ready"}) != nil {
		return
	}
	buf := make([]byte, 32<<10)
	for {
		n, err := sess.Read(buf)
		if n > 0 && t.write(websocket.MessageBinary, buf[:n]) != nil {
			return
		}
		if err != nil {
			t.mu.Lock()
			why := t.why
			t.mu.Unlock()
			if why == "" {
				why = "Устройство завершило сеанс"
				if !errors.Is(err, io.EOF) {
					why = "Связь с устройством прервалась"
				}
			}
			t.send(termMsg{Type: "closed", Text: why})
			t.c.Close(websocket.StatusNormalClosure, "")
			return
		}
	}
}

func (t *termConn) ssh(addr string, in termMsg, cols, rows int) (remote.Session, error) {
	o := remote.SSHOptions{User: in.User, Password: in.Password, Cols: cols, Rows: rows}
	if k, ok := t.s.hostKeys()[addr]; ok {
		o.Known = &k
	}
	o.Verify = func(k remote.HostKey) error {
		if o.Known != nil && *o.Known == k {
			return nil
		}
		m, err := t.ask(termMsg{Type: "hostkey", Key: &k, Changed: o.Known != nil}, "trust")
		if err != nil {
			return err
		}
		if !m.OK {
			return errors.New("Подключение отменено: ключ устройства не подтверждён")
		}
		if err := t.s.saveHostKey(addr, k); err != nil {
			return errors.New("Не удалось запомнить ключ устройства")
		}
		return nil
	}
	o.Ask = func(q string, echo bool) (string, error) {
		m, err := t.ask(termMsg{Type: "prompt", Text: q, Echo: echo}, "answer")
		return m.Text, err
	}
	return remote.DialSSH(t.ctx, addr, o)
}
