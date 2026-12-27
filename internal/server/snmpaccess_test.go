package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gosnmp/gosnmp"

	"sentra/internal/snmp"
)

// fakeSNMP отвечает по v2c с community public, на остальное молчит.
func fakeSNMP(t *testing.T) string {
	t.Helper()
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	go func() {
		buf := make([]byte, 65535)
		g := &gosnmp.GoSNMP{Version: gosnmp.Version2c}
		for {
			n, from, err := c.ReadFrom(buf)
			if err != nil {
				return
			}
			p, err := g.SnmpDecodePacket(buf[:n])
			if err != nil || p.Version != gosnmp.Version2c || p.Community != "public" {
				continue
			}
			p.PDUType = gosnmp.GetResponse
			for i, v := range p.Variables {
				p.Variables[i] = gosnmp.SnmpPDU{Name: v.Name, Type: gosnmp.OctetString, Value: []byte("mikrotik")}
				if strings.HasSuffix(v.Name, ".1.2.0") {
					p.Variables[i] = gosnmp.SnmpPDU{Name: v.Name, Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.4.1.14988.1"}
				} else if strings.HasSuffix(v.Name, ".1.3.0") {
					p.Variables[i] = gosnmp.SnmpPDU{Name: v.Name, Type: gosnmp.TimeTicks, Value: uint32(100)}
				}
			}
			if out, err := p.MarshalMsg(); err == nil {
				c.WriteTo(out, from)
			}
		}
	}()
	return c.LocalAddr().String()
}

// На устройстве перестал работать SNMPv3: доступ меняется на v2c, а само
// устройство с историей остаётся прежним. Второе такое же не заводится.
func TestSNMPAccessKeepsDevice(t *testing.T) {
	addr := fakeSNMP(t)
	st := testStore(t)
	s := &Server{st: st, snmp: newSNMPPoller(), eng: NewEngine(st)}
	id, err := st.AddSNMP("MikroTik", addr, snmp.Auth{Version: "3", User: "sentra", AuthProto: "SHA", AuthPass: "authpass123"})
	if err != nil {
		t.Fatal(err)
	}
	host, err := st.UpsertPVEHost(id, "dev", kindSNMP, "MikroTik", 100, nil, map[string]any{"addr": addr})
	if err != nil {
		t.Fatal(err)
	}
	call := func(h func(http.ResponseWriter, *http.Request, *User), id, body string) (int, map[string]any) {
		r := httptest.NewRequestWithContext(context.Background(), "POST", "/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.SetPathValue("id", id)
		w := httptest.NewRecorder()
		h(w, r, &User{Login: "admin"})
		out := map[string]any{}
		json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	v2 := `{"addr":"` + addr + `","version":"2c","community":"public"}`

	code, out := call(s.addSNMP, "", v2)
	if code != 409 || out["code"] != "snmp_exists" || out["id"] != id {
		t.Fatalf("повторное добавление: %d %v", code, out)
	}
	if code, out = call(s.updateSNMP, id, v2); code != 200 {
		t.Fatalf("смена доступа: %d %v", code, out)
	}
	ds, _ := st.SNMPDevices()
	d, _ := st.SNMPDevice(id)
	if len(ds) != 1 || d.Auth.Version != "2c" || d.Auth.Community != "public" || d.Auth.AuthPass != "" {
		t.Fatalf("доступ не сменился: %+v", d)
	}
	hs, _ := st.Hosts()
	if len(hs) != 1 || hs[0].ID != host {
		t.Fatalf("устройство стало другим: %+v", hs)
	}

	// второе уже завели раньше: старую запись всё равно можно починить,
	// а перевести на занятый адрес третью — нельзя
	st.AddSNMP("MikroTik новый", addr, snmp.Auth{Version: "2c", Community: "public"})
	if code, out = call(s.updateSNMP, id, v2); code != 200 {
		t.Fatalf("старая запись рядом с новой: %d %v", code, out)
	}
	third, _ := st.AddSNMP("Другое", "127.0.0.1:9", snmp.Auth{Version: "2c", Community: "public"})
	if code, _ = call(s.updateSNMP, third, v2); code != 409 {
		t.Fatalf("занятый адрес принят: %d", code)
	}
}
