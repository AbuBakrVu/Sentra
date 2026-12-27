package server

import (
	"context"
	"fmt"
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

	// расписание
	do(s.putNetmapSchedule, "PUT", `{"schedule":"hourly","hour":3}`, 400, admin)
	do(s.putNetmapSchedule, "PUT", `{"schedule":"daily","hour":24}`, 400, admin)
	other := (time.Now().Hour() + 5) % 24
	do(s.putNetmapSchedule, "PUT", fmt.Sprintf(`{"schedule":"daily","hour":%d}`, other), 200, admin)
	at := time.Date(2026, 12, 29, other, 0, 30, 0, time.Local)
	if s.autoNetmap(at.Add(-2*time.Hour)) || !s.autoNetmap(at) {
		t.Error("запуск только в назначенный час")
	}
	wait()
	if s.autoNetmap(at.Add(5 * time.Minute)) {
		t.Error("второй запуск в тот же день")
	}
	if !s.autoNetmap(at.AddDate(0, 0, 1)) {
		t.Error("нет запуска на следующий день")
	}
	wait()
	do(s.startNetmap, "POST", `{"networks":["192.168.7.0/24"]}`, 202, admin)
	wait()
	if c := s.netmapConfig(); c.Schedule != "daily" || c.Hour != other {
		t.Errorf("ручной запуск сбросил расписание: %+v", c)
	}
	do(s.findNetworks, "POST", `{}`, 400, admin)
	do(s.findNetworks, "POST", `{"addr":"8.8.8.8"}`, 400, admin)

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

func TestNextNetmap(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 30, 0, 0, time.UTC) // воскресенье
	for _, c := range []struct {
		mode string
		hour int
		want string
	}{{"daily", 11, "2026-12-28 11"}, {"daily", 15, "2026-12-27 15"}, {"daily", 12, "2026-12-28 12"}, {"weekly", 11, "2026-12-28 11"}} {
		if got := nextNetmap(netmapConfig{Networks: []string{"x"}, Schedule: c.mode, Hour: c.hour}, now).Format("2006-01-02 15"); got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
	if !nextNetmap(netmapConfig{Networks: []string{"x"}}, now).IsZero() {
		t.Error("без расписания")
	}
}
