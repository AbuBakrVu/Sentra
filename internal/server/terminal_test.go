package server

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

// fakeSSH — устройство с логином root и паролем secret. С code спрашивает ещё и код.
func fakeSSH(t *testing.T, addr string, code bool) string {
	t.Helper()
	_, key, _ := ed25519.GenerateKey(nil)
	signer, _ := ssh.NewSignerFromKey(key)
	cfg := &ssh.ServerConfig{KeyboardInteractiveCallback: func(c ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
		a, err := ask("", "", []string{"Password: "}, []bool{false})
		if err != nil || c.User() != "root" || a[0] != "secret" {
			return nil, errors.New("нет")
		}
		if code {
			if a, err = ask("", "", []string{"Код: "}, []bool{true}); err != nil || a[0] != "42" {
				return nil, errors.New("нет")
			}
		}
		return nil, nil
	}}
	cfg.AddHostKey(signer)
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			nc, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := ssh.NewServerConn(nc, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for nch := range chans {
					ch, in, _ := nch.Accept()
					go func() {
						for r := range in {
							if r.Type == "pty-req" || r.Type == "window-change" {
								p := r.Payload
								if r.Type == "pty-req" {
									p = p[4+int(p[3]):]
								}
								fmt.Fprintf(ch, "<%dx%d>", int(p[2])<<8|int(p[3]), int(p[6])<<8|int(p[7]))
							}
							r.Reply(true, nil)
						}
					}()
					go func() {
						b := make([]byte, 100)
						for {
							n, err := ch.Read(b)
							if err != nil || string(b[:n]) == "exit" {
								ch.Close()
								return
							}
							ch.Write([]byte("эхо:" + string(b[:n])))
						}
					}()
				}
			}()
		}
	}()
	return l.Addr().String()
}

type termClient struct {
	t *testing.T
	c *websocket.Conn
}

func (c termClient) send(m termMsg) {
	raw, _ := json.Marshal(m)
	c.c.Write(context.Background(), websocket.MessageText, raw)
}

func (c termClient) recv(want string) termMsg {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		kind, p, err := c.c.Read(ctx)
		if err != nil {
			c.t.Fatalf("ждали %s: %v", want, err)
		}
		if kind == websocket.MessageBinary {
			continue
		}
		var m termMsg
		json.Unmarshal(p, &m)
		if m.Type != want {
			c.t.Fatalf("ждали %s, пришло %s", want, p)
		}
		return m
	}
}

func (c termClient) output(want string) {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got := ""
	for !strings.Contains(got, want) {
		_, p, err := c.c.Read(ctx)
		if err != nil {
			c.t.Fatalf("ждали %q, есть %q: %v", want, got, err)
		}
		got += string(p)
	}
}

func TestTerminal(t *testing.T) {
	rc, _, st := roleServer(t)
	srv := httptest.NewServer(rc.h)
	defer srv.Close()
	st.SetSetting(netmapDataKey, `{"nodes":[{"id":"srv","ip":"127.0.0.1","type":"server"},{"id":"net:x","type":"net"}],"links":[],"networks":[],"scanned":1}`)

	dial := func(as, origin, id string) (*websocket.Conn, int) {
		h := http.Header{}
		if k := rc.cookies[as]; k != nil {
			h.Set("Cookie", k.Name+"="+k.Value)
		}
		if origin != "" {
			h.Set("Origin", origin)
		}
		h.Set("Accept-Encoding", "gzip")
		c, res, err := websocket.Dial(context.Background(), strings.Replace(srv.URL, "http", "ws", 1)+"/api/netmap/nodes/"+id+"/terminal", &websocket.DialOptions{HTTPHeader: h})
		if err != nil {
			return nil, res.StatusCode
		}
		t.Cleanup(func() { c.CloseNow() })
		return c, 101
	}
	for _, c := range []struct {
		as, origin, id string
		code           int
	}{
		{"", srv.URL, "srv", 401}, {"viewer", srv.URL, "srv", 403}, {"operator", srv.URL, "srv", 403},
		{"engineer", "https://evil.example", "srv", 403}, {"engineer", "", "srv", 403},
		{"engineer", srv.URL, "10.0.0.1", 404}, {"engineer", srv.URL, "net:x", 404}, {"engineer", srv.URL, "srv", 101},
	} {
		if _, code := dial(c.as, c.origin, c.id); code != c.code {
			t.Errorf("%+v: %d", c, code)
		}
	}
	port := func(addr string) int { _, p, _ := net.SplitHostPort(addr); n, _ := strconv.Atoi(p); return n }
	open := func(addr, pw string) termClient {
		c, _ := dial("engineer", srv.URL, "srv")
		tc := termClient{t, c}
		tc.send(termMsg{Type: "open", Proto: "ssh", Port: port(addr), User: "root", Password: pw, Cols: 100, Rows: 30})
		return tc
	}

	addr := fakeSSH(t, "127.0.0.1:0", false)
	c := open(addr, "secret")
	if k := c.recv("hostkey"); k.Changed || !strings.HasPrefix(k.Key.Fingerprint, "SHA256:") {
		t.Errorf("%+v", k)
	}
	c.send(termMsg{Type: "trust"}) // отказ
	if m := c.recv("error"); !strings.Contains(m.Text, "не подтверждён") {
		t.Error(m.Text)
	}
	c = open(addr, "secret")
	c.recv("hostkey")
	c.send(termMsg{Type: "trust", OK: true})
	c.recv("ready")
	c.output("<100x30>")
	c.c.Write(context.Background(), websocket.MessageBinary, []byte("привет"))
	c.output("эхо:привет")
	c.send(termMsg{Type: "resize", Cols: 120, Rows: 50})
	c.output("<120x50>")
	c.c.Write(context.Background(), websocket.MessageBinary, []byte("exit"))
	if m := c.recv("closed"); m.Text != "Устройство завершило сеанс" {
		t.Error(m.Text)
	}
	// ключ уже знаком, пароль неверный
	if m := open(addr, "нет").recv("error"); !strings.Contains(m.Text, "логин или пароль") {
		t.Error(m.Text)
	}
	if raw := st.Setting(hostKeysKey); strings.Contains(raw, "secret") || !strings.Contains(raw, addr) {
		t.Error(raw)
	}

	// по знакомому адресу отвечает другой ключ; заодно второй вопрос при входе
	addr2 := fakeSSH(t, "127.0.0.1:0", true)
	st.SetSetting(hostKeysKey, fmt.Sprintf(`{%q:{"type":"ssh-ed25519","fingerprint":"SHA256:old"}}`, addr2))
	c = open(addr2, "secret")
	if !c.recv("hostkey").Changed {
		t.Error("не предупредили о смене ключа")
	}
	c.send(termMsg{Type: "trust", OK: true})
	if q := c.recv("prompt"); q.Text != "Код: " || !q.Echo {
		t.Errorf("%+v", q)
	}
	c.send(termMsg{Type: "answer", Text: "42"})
	c.recv("ready")

	// telnet
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	defer l.Close()
	go func() {
		nc, _ := l.Accept()
		io.WriteString(nc, "login: ")
		b := make([]byte, 10)
		n, _ := nc.Read(b)
		fmt.Fprintf(nc, "[%s]", b[:n])
		nc.Close()
	}()
	ws, _ := dial("engineer", srv.URL, "srv")
	c = termClient{t, ws}
	c.send(termMsg{Type: "open", Proto: "telnet", Port: port(l.Addr().String())})
	c.recv("ready")
	c.output("login: ")
	c.c.Write(context.Background(), websocket.MessageBinary, []byte("root"))
	c.output("[root]")
	c.recv("closed")
}
