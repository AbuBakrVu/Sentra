package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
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
	// у карты без конечных устройств свои места, сбрасываются они отдельно
	do(s.patchNetmap, "PATCH", `{"192.168.7.5":{"x":10,"y":20,"cx":30,"cy":40}}`, 200, admin)
	do(s.patchNetmap, "PATCH", `{"192.168.7.5":{"cx":30}}`, 400, admin)
	do(s.patchNetmap, "PATCH", `{"192.168.7.5":{"cx":1e9,"cy":0}}`, 400, admin)
	if b := do(s.resetNetmapLayout, "DELETE", "", 200, admin); strings.Contains(b, `"x"`) || !strings.Contains(b, `"cx":30`) {
		t.Errorf("сброс полной карты: %s", b)
	}
	do(s.patchNetmap, "PATCH", `{"192.168.7.5":{"x":10,"y":20,"cx":30,"cy":40,"name":"Касса"}}`, 200, admin)
	core := httptest.NewRecorder()
	s.resetNetmapLayout(core, httptest.NewRequest("DELETE", "/api/netmap/layout?view=core", nil), admin)
	if b := core.Body.String(); core.Code != 200 || strings.Contains(b, `"cx"`) || !strings.Contains(b, `"x":10`) {
		t.Errorf("сброс карты без конечных устройств: %s", b)
	}

	// расписание
	for _, bad := range []string{`{"mode":"hourly"}`, `{"mode":"interval","every":0,"unit":"day"}`, `{"mode":"interval","every":13,"unit":"month"}`,
		`{"mode":"interval","every":1,"unit":"year"}`, `{"mode":"weekdays","days":[]}`, `{"mode":"weekdays","days":[0,3]}`, `{"mode":"weekdays","days":[1],"minute":1440}`} {
		do(s.putNetmapSchedule, "PUT", bad, 400, admin)
	}
	do(s.putNetmapSchedule, "PUT", `{"mode":"interval","every":2,"unit":"day","minute":690}`, 200, admin)
	next := time.Unix(s.netmapNext(), 0)
	if want := time.Now().AddDate(0, 0, 2); next.Day() != want.Day() || next.Hour() != 11 || next.Minute() != 30 {
		t.Errorf("следующий запуск: %s", next)
	}
	if s.autoNetmap(next.Add(-time.Minute)) || !s.autoNetmap(next.Add(20*time.Second)) {
		t.Error("запуск только в свой срок")
	}
	wait()
	if s.autoNetmap(next.Add(5*time.Minute)) || s.netmapNext() != next.AddDate(0, 0, 2).Unix() {
		t.Error("после запуска срок сдвигается на два дня")
	}
	// сервер был выключен: запуск в ближайшие 11:30, а не через два дня
	late := next.AddDate(0, 0, 5).Add(3 * time.Hour)
	if s.autoNetmap(late) || s.netmapNext() != next.AddDate(0, 0, 6).Unix() {
		t.Errorf("пропущенный срок: %s", time.Unix(s.netmapNext(), 0))
	}
	do(s.startNetmap, "POST", `{"networks":["192.168.7.0/24"]}`, 202, admin)
	wait()
	if c := s.netmapConfig().Schedule; c.Mode != "interval" || c.Every != 2 {
		t.Errorf("ручной запуск сбросил расписание: %+v", c)
	}
	do(s.putNetmapSchedule, "PUT", `{"mode":""}`, 200, admin)
	if s.netmapNext() != 0 || s.autoNetmap(late.AddDate(1, 0, 0)) {
		t.Error("расписание отключено")
	}
	do(s.findNetworks, "POST", `{}`, 400, admin)
	do(s.findNetworks, "POST", `{"addr":"8.8.8.8"}`, 400, admin)

	// устройство, добавленное вручную
	scan := s.netmap.scan
	s.netmap.scan = func(_ context.Context, c netmap.Config, _ netmap.Progress) ([]*netmap.Device, error) {
		if c.Extra[0] == "10.9.9.9" {
			return []*netmap.Device{{IP: "10.9.9.9", Alive: true, Name: "filial"}}, nil
		}
		return nil, nil
	}
	for _, bad := range []string{"", "abc", "127.0.0.1", "224.0.0.1", "10.0.0.0/24"} {
		do(s.probeNetmapDevice, "POST", `{"ip":"`+bad+`","add":true}`, 400, admin)
	}
	do(s.probeNetmapDevice, "POST", `{"ip":"10.9.9.9"}`, 404, admin)
	if b := do(s.probeNetmapDevice, "POST", `{"ip":"10.9.9.9","add":true}`, 200, admin); !strings.Contains(b, `"name":"filial"`) || !strings.Contains(b, `"alive":true`) {
		t.Error(b)
	}
	do(s.probeNetmapDevice, "POST", `{"ip":"10.9.9.8","add":true}`, 200, admin)
	do(s.patchNetmap, "PATCH", `{"10.9.9.9":{"parent":"10.9.9.9"}}`, 400, admin)
	do(s.patchNetmap, "PATCH", `{"10.9.9.9":{"parent":"192.168.7.1","port":"ether5"}}`, 200, admin)
	if b := do(s.resetNetmapLayout, "DELETE", "", 200, admin); !strings.Contains(b, "ether5") {
		t.Errorf("сброс раскладки снял ручное подключение: %s", b)
	}
	// подпись и порты линии
	for _, bad := range []string{`{"a":"10.9.9.9","b":"10.9.9.9","label":"x"}`, `{"a":"10.9.9.9","b":"192.168.7.1","label":"` + strings.Repeat("я", 101) + `"}`,
		`{"a":"10.9.9.9","b":"192.168.7.1","a_port":"` + strings.Repeat("1", 41) + `"}`} {
		do(s.putNetmapLink, "PUT", bad, 400, admin)
	}
	do(s.putNetmapLink, "PUT", `{"a":"10.9.9.9","b":"1.1.1.1","label":"x"}`, 404, admin)
	if b := do(s.putNetmapLink, "PUT", `{"a":"192.168.7.1","b":"10.9.9.9","label":" Оптика \n 10G ","a_port":"1","b_port":"3"}`, 200, admin); !strings.Contains(b, `"Оптика 10G"`) || strings.Contains(b, "ether5") {
		t.Errorf("подпись линии: %s", b)
	}
	do(s.putNetmapLink, "PUT", `{"a":"10.9.9.9","b":"192.168.7.1","label":"Резерв","a_port":"3"}`, 200, admin) // та же линия с другого конца
	if l := s.netmapLinks(); len(l) != 1 || l[0].Label != "Резерв" || l[0].BPort != "" {
		t.Errorf("линия раздвоилась: %+v", l)
	}
	s.netmap.scan = scan
	do(s.startNetmap, "POST", `{"networks":["192.168.7.0/24"]}`, 202, admin)
	wait()
	if b := do(s.getNetmap, "GET", "", 200, admin); !strings.Contains(b, `"10.9.9.9"`) || !strings.Contains(b, `"10.9.9.8"`) {
		t.Errorf("ручные устройства пропали после сканирования: %s", b)
	}

	if b := do(s.getNetmap, "GET", "", 200, viewer); !strings.Contains(b, `"label":"Резерв"`) {
		t.Errorf("подпись пропала после сканирования: %s", b)
	}
	do(s.putNetmapLink, "PUT", `{"a":"192.168.7.1","b":"10.9.9.9"}`, 200, admin)
	if l := s.netmapLinks(); len(l) != 0 {
		t.Errorf("пустая правка осталась: %+v", l)
	}

	// удалённое администратором не возвращается после сканирования
	do(s.hideNetmapNodes, "POST", `{"ids":[],"hidden":true}`, 400, admin)
	do(s.hideNetmapNodes, "POST", `{"ids":["10.1.1.1"],"hidden":true}`, 404, admin)
	do(s.hideNetmapNodes, "POST", `{"ids":["10.9.9.9","192.168.7.5"],"hidden":true}`, 200, admin)
	if l := s.netmapManual(); len(l) != 1 || l[0] != "10.9.9.8" {
		t.Errorf("удалённое ещё проверяется: %v", l)
	}
	do(s.startNetmap, "POST", `{"networks":["192.168.7.0/24"]}`, 202, admin)
	wait()
	if l := hiddenIDs(s.netmapData(), s.netmapHidden()); !slices.Contains(l, "192.168.7.5") {
		t.Errorf("удалённое вернулось: %v", l)
	}
	do(s.probeNetmapDevice, "POST", `{"ip":"192.168.7.5","add":true}`, 403, &User{Login: "eng", Role: roleEngineer})
	do(s.probeNetmapDevice, "POST", `{"ip":"192.168.7.5","add":true}`, 200, admin)
	if l := hiddenIDs(s.netmapData(), s.netmapHidden()); len(l) != 1 || l[0] != "10.9.9.9" {
		t.Errorf("добавленное заново осталось удалённым: %v", l)
	}
	do(s.hideNetmapNodes, "POST", `{"ids":["192.168.7.5"],"hidden":true}`, 200, admin)
	do(s.hideNetmapNodes, "POST", `{"ids":["192.168.7.5"],"hidden":false}`, 200, admin)
	if l := s.netmapManual(); len(s.netmapHidden()) != 1 || !slices.Contains(l, "192.168.7.5") {
		t.Errorf("не вернулось: %v", l)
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

func TestNetmapSchedule(t *testing.T) {
	const f = "2006-01-02 15:04"
	for _, c := range []struct {
		s          netmapSchedule
		from, want string
	}{
		{netmapSchedule{Mode: "interval", Every: 6, Unit: "hour"}, "2026-12-27 20:15", "2026-12-28 02:15"},
		{netmapSchedule{Mode: "interval", Every: 1, Unit: "day", Minute: 660}, "2026-12-27 09:00", "2026-12-28 11:00"},
		{netmapSchedule{Mode: "interval", Every: 2, Unit: "week", Minute: 660}, "2026-12-27 11:00", "2027-01-10 11:00"},
		{netmapSchedule{Mode: "interval", Every: 1, Unit: "month", MonthDay: 31}, "2027-01-31 00:00", "2027-02-28 00:00"},
		{netmapSchedule{Mode: "interval", Every: 1, Unit: "month", MonthDay: 31}, "2027-02-28 00:00", "2027-03-31 00:00"},
		{netmapSchedule{Mode: "interval", Every: 3, Unit: "month", MonthDay: 27}, "2026-12-27 00:00", "2027-03-27 00:00"},
		// 27 декабря 2026 — воскресенье
		{netmapSchedule{Mode: "weekdays", Days: []int{3, 5}, Minute: 570}, "2026-12-27 12:00", "2026-12-30 09:30"},
		{netmapSchedule{Mode: "weekdays", Days: []int{7}, Minute: 570}, "2026-12-27 09:30", "2027-01-03 09:30"},
		{netmapSchedule{Mode: "weekdays", Days: []int{7}, Minute: 570}, "2026-12-27 09:00", "2026-12-27 09:30"},
	} {
		from, _ := time.Parse(f, c.from)
		if got := c.s.after(from).Format(f); got != c.want {
			t.Errorf("%+v от %s: %s, ожидалось %s", c.s, c.from, got, c.want)
		}
	}
	if !(netmapSchedule{}).after(time.Now()).IsZero() {
		t.Error("без расписания")
	}
}

// Удалённое узнаём по MAC: адрес мог перейти к другому компьютеру.
func TestHiddenMatch(t *testing.T) {
	m := &netmap.Map{Nodes: []*netmap.Node{{ID: "10.0.0.5", MAC: "aa"}, {ID: "10.0.0.6", MAC: "bb"}, {ID: "10.0.0.7"}, {ID: "net:10.0.0.0/24", Type: "net"}}}
	for _, c := range []struct {
		h    hiddenNode
		want string
	}{
		{hiddenNode{ID: "10.0.0.5", MAC: "aa"}, "10.0.0.5"},
		{hiddenNode{ID: "10.0.0.5", MAC: "bb"}, "10.0.0.6"},
		{hiddenNode{ID: "10.0.0.5", MAC: "cc"}, ""},
		{hiddenNode{ID: "10.0.0.7", MAC: "cc"}, "10.0.0.7"},
		{hiddenNode{ID: "10.0.0.6"}, "10.0.0.6"},
		{hiddenNode{ID: "net:10.0.0.0/24"}, ""},
	} {
		if got := strings.Join(hiddenIDs(m, []hiddenNode{c.h}), ","); got != c.want {
			t.Errorf("%+v: %q", c.h, got)
		}
	}
}
