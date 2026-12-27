package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"sentra/internal/netmap"
)

func TestNetmap(t *testing.T) {
	st := testStore(t)
	s := &Server{st: st, netmap: newNetmapper()}
	do := func(h func(http.ResponseWriter, *http.Request, *User), method, body string, code int, u *User) string {
		t.Helper()
		res := httptest.NewRecorder()
		req := httptest.NewRequest(method, "http://192.168.7.2/api/netmap", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		h(res, req, u)
		if res.Code != code {
			t.Fatalf("%s: %d %s", body, res.Code, res.Body)
		}
		return res.Body.String()
	}
	wait := func() {
		t.Helper()
		for i := 0; i < 200; i++ {
			s.netmap.mu.Lock()
			run := s.netmap.state.Running
			s.netmap.mu.Unlock()
			if !run {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("сканирование не закончилось")
	}
	admin, viewer := &User{Role: "admin"}, &User{Role: "viewer"}
	s.netmap.scan = func(_ context.Context, c netmap.Config, _ netmap.Progress) ([]*netmap.Device, error) {
		if len(c.Auths) != 1 || c.Auths[0].Community != "tajna" {
			t.Errorf("доступы: %+v", c.Auths)
		}
		return []*netmap.Device{{IP: "192.168.7.1", Alive: true}, {IP: "192.168.7.5", Alive: true}}, nil
	}
	do(s.startNetmap, "POST", `{"networks":["8.8.8.0/24"]}`, 400, admin)
	do(s.startNetmap, "POST", `{"networks":["192.168.7.0/24"],"community":"tajna"}`, 202, admin)
	wait()
	do(s.startNetmap, "POST", `{"networks":["192.168.7.0/24"]}`, 202, admin) // community сохранён
	wait()

	if b := do(s.getNetmap, "GET", "", 200, viewer); !strings.Contains(b, `"192.168.7.5"`) || strings.Contains(b, "config") {
		t.Errorf("просмотр: %s", b)
	}
	if b := do(s.getNetmap, "GET", "", 200, admin); strings.Contains(b, "tajna") || !strings.Contains(b, `"has_community":true`) || !strings.Contains(b, `"suggest":["192.168.7.0/24"]`) {
		t.Errorf("администратор: %s", b)
	}
	do(s.patchNetmap, "PATCH", `{"192.168.7.5":{"x":10,"y":20,"name":"Касса","type":"pc"}}`, 200, admin)
	do(s.patchNetmap, "PATCH", `{"1.1.1.1":{"x":10,"y":20}}`, 404, admin)
	do(s.patchNetmap, "PATCH", `{"192.168.7.5":{"type":"ufo"}}`, 400, admin)
	if b := do(s.resetNetmapLayout, "DELETE", "", 200, admin); !strings.Contains(b, "Касса") || strings.Contains(b, `"x"`) {
		t.Errorf("сброс раскладки: %s", b)
	}

	// остановка сохраняет прежнюю карту
	s.netmap.scan = func(ctx context.Context, _ netmap.Config, _ netmap.Progress) ([]*netmap.Device, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	do(s.startNetmap, "POST", `{"networks":["192.168.7.0/24"]}`, 202, admin)
	do(s.startNetmap, "POST", `{"networks":["192.168.7.0/24"]}`, 409, admin)
	do(s.stopNetmap, "DELETE", "", 200, admin)
	wait()
	if b := do(s.getNetmap, "GET", "", 200, admin); !strings.Contains(b, "остановлено") || !strings.Contains(b, `"192.168.7.5"`) {
		t.Errorf("после остановки: %s", b)
	}
}
