package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"sentra/internal/proto"
)

func TestWindowsAgentRegistrationAndEvents(t *testing.T) {
	st := testStore(t)
	s := &Server{st: st}
	handler := s.Handler()
	request := func(method, path, agentKey string, session *http.Cookie, body any, want int) *httptest.ResponseRecorder {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		if agentKey != "" {
			req.Header.Set("Authorization", "Bearer "+agentKey)
		}
		if session != nil {
			req.AddCookie(session)
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.Code, want, res.Body)
		}
		return res
	}

	token, _, err := st.newEnrollToken(windowsEnrollPrefix, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	input := proto.RegisterRequest{Token: token, Inventory: proto.Inventory{Hostname: "laptop", OS: "linux"}}
	request(http.MethodPost, "/api/agent/register", "", nil, input, http.StatusForbidden)
	input.Inventory.OS = "windows"
	res := request(http.MethodPost, "/api/agent/register", "", nil, input, http.StatusOK)
	var agent proto.RegisterResponse
	if err := json.Unmarshal(res.Body.Bytes(), &agent); err != nil {
		t.Fatal(err)
	}
	request(http.MethodPost, "/api/agent/register", "", nil, input, http.StatusForbidden)

	const ingest = "/api/agent/windows-events"
	key := agent.HostID + ":" + agent.Key
	now := time.Now().UnixMilli()
	event := proto.WindowsEvent{Channel: "System", RecordID: 42, EventID: 11, Level: 2, Provider: "fixture", Timestamp: now, Message: "Событие для проверки"}
	request(http.MethodPost, ingest, "", nil, []proto.WindowsEvent{event}, http.StatusUnauthorized)
	request(http.MethodPost, ingest, key, nil, []proto.WindowsEvent{event}, http.StatusNoContent)
	request(http.MethodPost, ingest, key, nil, []proto.WindowsEvent{event}, http.StatusNoContent)
	event.Timestamp++ // номер записи может повториться после очистки журнала
	request(http.MethodPost, ingest, key, nil, []proto.WindowsEvent{event}, http.StatusNoContent)
	event.Channel = "Security"
	request(http.MethodPost, ingest, key, nil, []proto.WindowsEvent{event}, http.StatusBadRequest)

	if _, err := st.db.Exec(`INSERT INTO users(id, login, pass_hash, role, created_at) VALUES(1,'admin','fixture','admin',0),(2,'viewer','fixture','viewer',0)`); err != nil {
		t.Fatal(err)
	}
	admin, err := st.NewSession(1)
	if err != nil {
		t.Fatal(err)
	}
	viewer, err := st.NewSession(2)
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/hosts/" + agent.HostID + "/windows-events"
	request(http.MethodGet, path, "", &http.Cookie{Name: cookieName, Value: viewer}, nil, http.StatusForbidden)
	res = request(http.MethodGet, path, "", &http.Cookie{Name: cookieName, Value: admin}, nil, http.StatusOK)
	var events []proto.WindowsEvent
	if err := json.Unmarshal(res.Body.Bytes(), &events); err != nil || len(events) != 2 || events[0].Timestamp != now+1 || events[1].Timestamp != now {
		t.Fatalf("unexpected stored events: %s (%v)", res.Body, err)
	}
}
