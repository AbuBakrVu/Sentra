package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func addServiceForTest(t *testing.T, s *Server, protocol, target string, want int) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{"name": "Проверка службы", "protocol": protocol, "target": target, "interval": 10})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/services", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	s.addService(res, req, nil)
	if res.Code != want {
		t.Fatalf("%s: got HTTP %d, want %d: %s", target, res.Code, want, res.Body)
	}
	var out struct{ ID string }
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.ID
}

func serviceViewForTest(t *testing.T, s *Server, id, want string) hostView {
	t.Helper()
	h, err := s.st.Host(id)
	if err != nil {
		t.Fatal(err)
	}
	problems, err := s.st.OpenProblemsForHost(id)
	if err != nil {
		t.Fatal(err)
	}
	v := view(h, problems)
	if v.Status != want {
		t.Fatalf("got state %s, want %s: %v", v.Status, want, v.Issues)
	}
	return v
}

func TestHTTPSServiceIncidentAndRecovery(t *testing.T) {
	st := testStore(t)
	s := &Server{st: st, eng: NewEngine(st)}
	var status atomic.Int32
	var redirectHits atomic.Int32
	status.Store(302)
	site := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/other" {
			redirectHits.Add(1)
			return
		}
		w.Header().Set("Location", "/other")
		w.WriteHeader(int(status.Load()))
	}))
	defer site.Close()

	ctx := context.Background()
	targetURL := site.URL + "/health"
	id := addServiceForTest(t, s, "http", targetURL, 201)
	addServiceForTest(t, s, "http", targetURL, 409)
	addServiceForTest(t, s, "http", "ftp://example.com", 400)
	addServiceForTest(t, s, "http", "https://monitor:secret@example.com/health", 400)
	addServiceForTest(t, s, "tcp", "[::ffff:169.254.169.254]:80", 400)
	serviceViewForTest(t, s, id, "waiting")

	targets, err := st.dueServices(ctx, time.Now().Unix())
	if err != nil || len(targets) != 1 || targets[0].id != id {
		t.Fatalf("unexpected due checks: %+v, %v", targets, err)
	}
	client := newServiceClient()
	target := targets[0]
	if got := checkService(ctx, client, target.serviceConfig)["service_error"]; got != "Ошибка проверки сертификата HTTPS" {
		t.Fatalf("untrusted certificate was accepted or not reported: %v", got)
	}
	transport := client.Transport.(*http.Transport)
	transport.TLSClientConfig = &tls.Config{RootCAs: site.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs}

	s.pollService(ctx, client, target)
	v := serviceViewForTest(t, s, id, "ok")
	if v.LastMetrics["service_http_status"] != float64(302) || redirectHits.Load() != 0 {
		t.Fatalf("redirect followed or status lost: %v, hits %d", v.LastMetrics, redirectHits.Load())
	}
	if due, err := st.dueServices(ctx, v.LastSeen+9); err != nil || len(due) != 0 {
		t.Fatalf("check was scheduled before its interval: %+v, %v", due, err)
	}
	if due, err := st.dueServices(ctx, v.LastSeen+10); err != nil || len(due) != 1 {
		t.Fatalf("check wasn't scheduled after its interval: %+v, %v", due, err)
	}

	status.Store(503)
	for attempt := 0; attempt < 2; attempt++ {
		s.pollService(ctx, client, target)
		v = serviceViewForTest(t, s, id, "offline")
		if len(v.Problems) != 1 || v.Problems[0].Kind != "down" || v.Problems[0].Title != "Служба недоступна · HTTP 503" {
			t.Fatalf("expected a single outage after attempt %d, got %+v", attempt+1, v.Problems)
		}
	}
	incident := v.Problems[0].ID
	status.Store(204)
	s.pollService(ctx, client, target)
	v = serviceViewForTest(t, s, id, "ok")
	if len(v.Problems) != 0 {
		t.Fatal("outage stayed open after recovery")
	}
	if problem, err := st.Problem(incident); err != nil || problem.ClosedAt == nil {
		t.Fatalf("missing resolved incident: %+v, %v", problem, err)
	}
}

func TestTCPServiceCheck(t *testing.T) {
	st := testStore(t)
	s := &Server{st: st, eng: NewEngine(st)}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	addr := listener.Addr().String()
	id := addServiceForTest(t, s, "tcp", addr, 201)
	ctx := context.Background()
	client := newServiceClient()
	target := serviceTarget{id, serviceConfig{Protocol: "tcp", Target: addr, Interval: 10}}
	s.pollService(ctx, client, target)
	v := serviceViewForTest(t, s, id, "ok")
	if _, ok := v.LastMetrics["service_rtt_ms"].(float64); !ok {
		t.Fatal("missing TCP connection time")
	}

	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	s.pollService(ctx, client, target)
	v = serviceViewForTest(t, s, id, "offline")
	if len(v.Problems) != 1 || v.Problems[0].Kind != "down" {
		t.Fatal("closed TCP port did not create an outage")
	}

	listener, err = net.Listen("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	s.pollService(ctx, client, target)
	if v := serviceViewForTest(t, s, id, "ok"); len(v.Problems) != 0 {
		t.Fatal("TCP outage stayed open after recovery")
	}
}
