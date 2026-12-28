package remote

import (
	"bytes"
	"context"
	"net"
	"sync"
	"time"
)

// команды и возможности протокола Telnet (RFC 854, 857, 858, 1073, 1091)
const (
	iac, dont, do, wont, will, sb, se = 255, 254, 253, 252, 251, 250, 240

	optEcho, optSGA, optTType, optNAWS = 1, 3, 24, 31
)

type telnetSession struct {
	conn net.Conn

	mu         sync.Mutex // запись в соединение и всё ниже
	cols, rows int
	naws       bool
	replied    map[[2]byte]byte // на что уже ответили: {наша сторона?, возможность} → ответ

	// разбор входящего потока, только из Read
	state byte // 0 — данные, iac — после IAC, do… — ждём код возможности, sb — внутри подкоманды, se — IAC внутри неё
	sub   []byte
	cr    bool
	buf   [4096]byte
}

// DialTelnet открывает консоль по Telnet. Логин и пароль спрашивает само устройство.
func DialTelnet(ctx context.Context, addr string, cols, rows int) (Session, error) {
	d := net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, dialError(err)
	}
	return newTelnet(conn, cols, rows), nil
}

func newTelnet(conn net.Conn, cols, rows int) *telnetSession {
	return &telnetSession{conn: conn, cols: cols, rows: rows, replied: map[[2]byte]byte{}}
}

func (t *telnetSession) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		n, err := t.conn.Read(t.buf[:min(len(p), len(t.buf))])
		out := 0
		for _, b := range t.buf[:n] {
			if t.step(b) {
				p[out] = b
				out++
			}
		}
		if out > 0 || err != nil {
			return out, err
		}
	}
}

// step разбирает один байт и говорит, показывать ли его.
func (t *telnetSession) step(b byte) bool {
	switch t.state {
	case 0:
		if b == iac {
			t.state = iac
			return false
		}
		skip := t.cr && b == 0 // CR NUL — это просто CR
		t.cr = b == '\r'
		return !skip
	case iac:
		switch b {
		case iac: // удвоенный 255 — обычный байт
			t.state = 0
			return true
		case do, dont, will, wont:
			t.state = b
		case sb:
			t.state, t.sub = sb, t.sub[:0]
		default:
			t.state = 0
		}
	case do, dont, will, wont:
		t.negotiate(t.state, b)
		t.state = 0
	case sb:
		if b == iac {
			t.state = se
		} else if len(t.sub) < 256 {
			t.sub = append(t.sub, b)
		}
	case se:
		if b == iac {
			t.state = sb
			if len(t.sub) < 256 {
				t.sub = append(t.sub, b)
			}
			return false
		}
		t.state = 0
		if b == se && len(t.sub) == 2 && t.sub[0] == optTType && t.sub[1] == 1 {
			t.mu.Lock()
			t.send(slicesConcat([]byte{iac, sb, optTType, 0}, []byte("XTERM"), []byte{iac, se}))
			t.mu.Unlock()
		}
	}
	return false
}

func (t *telnetSession) negotiate(cmd, opt byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	ours := byte(0)
	answer := byte(dont)
	switch cmd {
	case will:
		if opt == optEcho || opt == optSGA {
			answer = do
		}
	case do, dont:
		ours, answer = 1, wont
		if cmd == do && (opt == optSGA || opt == optTType || opt == optNAWS) {
			answer = will
		}
	}
	key := [2]byte{ours, opt}
	// отвечаем только на перемены, иначе две стороны будут отвечать друг другу вечно
	prev, seen := t.replied[key]
	if seen && prev == answer || !seen && (cmd == dont || cmd == wont) {
		return
	}
	t.replied[key] = answer
	t.send([]byte{iac, answer, opt})
	if opt == optNAWS && ours == 1 {
		t.naws = answer == will
		t.sendSize()
	}
}

func (t *telnetSession) send(p []byte) error {
	t.conn.SetWriteDeadline(time.Now().Add(dialTimeout))
	_, err := t.conn.Write(p)
	return err
}

func (t *telnetSession) sendSize() {
	if !t.naws {
		return
	}
	size := []byte{byte(t.cols >> 8), byte(t.cols), byte(t.rows >> 8), byte(t.rows)}
	t.send(slicesConcat([]byte{iac, sb, optNAWS}, bytes.ReplaceAll(size, []byte{iac}, []byte{iac, iac}), []byte{iac, se}))
}

func (t *telnetSession) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := bytes.ReplaceAll(p, []byte{iac}, []byte{iac, iac})
	out = bytes.ReplaceAll(out, []byte{'\r'}, []byte{'\r', 0})
	if err := t.send(out); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (t *telnetSession) Resize(cols, rows int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cols, t.rows = cols, rows
	t.sendSize()
}

func (t *telnetSession) Close() error { return t.conn.Close() }

func slicesConcat(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
