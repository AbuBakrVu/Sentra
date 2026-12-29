package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type roleClient struct {
	t       *testing.T
	h       http.Handler
	cookies map[string]*http.Cookie
}

func (c *roleClient) do(as, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if k := c.cookies[as]; k != nil {
		req.AddCookie(k)
	}
	res := httptest.NewRecorder()
	c.h.ServeHTTP(res, req)
	return res
}

func (c *roleClient) login(login, pw string) int {
	res := c.do("", "POST", "/api/login", fmt.Sprintf(`{"login":%q,"password":%q}`, login, pw))
	for _, k := range res.Result().Cookies() {
		c.cookies[login] = k
	}
	return res.Code
}

const testPass = "fixture-password"

func roleServer(t *testing.T) (*roleClient, map[string]int64, *Store) {
	st := testStore(t)
	vlt, _, err := openVault(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{st: st, vault: vlt, eng: NewEngine(st), netmap: newNetmapper(), inet: newInetPoller(), pve: newPVEPoller(), vmw: newVMWPoller(),
		snmp: newSNMPPoller(), guest: newGuestPoller(), loginFails: map[string][]time.Time{}, cfg: Config{DataDir: t.TempDir()}}
	c := &roleClient{t, s.Handler(), map[string]*http.Cookie{}}
	ids := map[string]int64{}
	for role := range roleLevel {
		if err := st.CreateUser(role, testPass, role); err != nil {
			t.Fatal(err)
		}
		if code := c.login(role, testPass); code != 200 {
			t.Fatalf("вход %s: %d", role, code)
		}
	}
	list, _ := st.Users()
	for _, u := range list {
		ids[u.Login] = u.ID
		if u.LastLogin == 0 {
			t.Errorf("нет времени входа: %+v", u)
		}
	}
	return c, ids, st
}

// Каждое действие проверяем каждой ролью: ниже нужной — отказ, начиная с неё — допуск.
func TestRoleMatrix(t *testing.T) {
	c, _, _ := roleServer(t)
	routes := map[string][]string{
		roleViewer: {"GET /api/me", "GET /api/hosts", "GET /api/problems", "GET /api/inet", "GET /api/inet/wan", "GET /api/inet/outages",
			"GET /api/inet/report.csv", "GET /api/netmap", "GET /api/hosts/x"},
		roleOperator: {"POST /api/problems/1/ack"},
		roleEngineer: {"GET /api/hosts/x/credentials", "PUT /api/hosts/x/credentials", "DELETE /api/hosts/x/credentials", "POST /api/hosts/x/credentials/reveal",
			"GET /api/2fa", "POST /api/2fa/setup", "POST /api/2fa/confirm", "POST /api/2fa/disable",
			"PATCH /api/hosts/x", "PUT /api/hosts/x/port-names", "DELETE /api/hosts/x", "GET /api/hosts/x/windows-events",
			"POST /api/hosts/x/maintenance", "GET /api/pve", "POST /api/pve", "DELETE /api/pve/x", "POST /api/pve/x/trust",
			"GET /api/vmware", "POST /api/vmware", "DELETE /api/vmware/x", "POST /api/vmware/x/trust", "GET /api/snmp", "POST /api/snmp",
			"PUT /api/snmp/x", "DELETE /api/snmp/x", "POST /api/ip", "POST /api/services", "GET /api/pbs", "POST /api/pbs", "PUT /api/inet",
			"POST /api/netmap/scan", "DELETE /api/netmap/scan", "PUT /api/netmap/schedule", "POST /api/netmap/networks",
			"GET /api/netmap/nodes/x/terminal", "POST /api/netmap/devices", "PATCH /api/netmap/nodes", "DELETE /api/netmap/layout", "PUT /api/netmap/links", "POST /api/enroll"},
		roleAdmin: {"POST /api/netmap/hidden", "GET /api/users", "POST /api/users", "PATCH /api/users/999", "DELETE /api/users/999"},
	}
	for need, list := range routes {
		if need == roleAdmin {
			list = append(list, "DELETE /api/users/999/2fa")
		}
		for _, r := range list {
			method, path, _ := strings.Cut(r, " ")
			if code := c.do("", method, path, "").Code; code != 401 {
				t.Errorf("%s без входа: %d", r, code)
			}
			for role, level := range roleLevel {
				code := c.do(role, method, path, "").Code // пустое тело: до изменений дело не доходит
				if denied := code == 403; denied == (level >= roleLevel[need]) || code == 401 {
					t.Errorf("%s от %s: %d", r, role, code)
				}
			}
		}
	}
	if (&User{Role: "root"}).can(roleViewer) || (&User{Role: "root"}).can("") {
		t.Error("незнакомая роль получила права")
	}
}

func TestManageUsers(t *testing.T) {
	c, ids, st := roleServer(t)
	want := func(as, method, path, body string, code int) string {
		t.Helper()
		res := c.do(as, method, path, body)
		if res.Code != code {
			t.Fatalf("%s %s %s: %d %s", method, path, body, res.Code, res.Body)
		}
		return res.Body.String()
	}
	user := func(login string) string { return fmt.Sprintf("/api/users/%d", ids[login]) }

	if b := want("admin", "GET", "/api/users", "", 200); strings.Contains(b, "hash") || !strings.Contains(b, `"operator"`) {
		t.Errorf("список: %s", b)
	}
	want("admin", "POST", "/api/users", `{"login":"petrov","password":"fixture-password","role":"root"}`, 400)
	want("admin", "POST", "/api/users", `{"login":"petrov","password":"fixture-password","role":"engineer"}`, 201)

	// новая роль действует в уже открытой сессии
	want("viewer", "GET", "/api/pve", "", 403)
	want("admin", "PATCH", user("viewer"), `{"role":"engineer"}`, 200)
	want("viewer", "GET", "/api/pve", "", 200)
	want("admin", "PATCH", user("viewer"), `{"role":"root"}`, 400)
	want("admin", "PATCH", user("viewer"), `{}`, 400)

	// новый пароль закрывает прежние сессии
	want("admin", "PATCH", user("operator"), `{"password":"short"}`, 400)
	want("admin", "PATCH", user("operator"), `{"password":"fixture-new-password"}`, 200)
	want("operator", "GET", "/api/me", "", 401)
	if c.login("operator", testPass) == 200 || c.login("operator", "fixture-new-password") != 200 {
		t.Error("пароль не сменился")
	}

	// удаление
	want("admin", "DELETE", user("engineer"), "", 200)
	want("engineer", "GET", "/api/me", "", 401)
	want("admin", "DELETE", user("engineer"), "", 404)

	// без администратора остаться нельзя
	want("admin", "PATCH", user("admin"), `{"role":"viewer"}`, 400)
	want("admin", "DELETE", user("admin"), "", 400)
	if st.SetRole(ids["admin"], roleViewer) != errLastAdmin || st.DeleteUser(ids["admin"]) != errLastAdmin {
		t.Error("последний администратор не защищён")
	}
	want("admin", "PATCH", user("operator"), `{"role":"admin"}`, 200)
	want("operator", "PATCH", user("admin"), `{"role":"viewer"}`, 200)
	want("admin", "GET", "/api/users", "", 403)
}
