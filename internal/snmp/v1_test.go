package snmp

import (
	"context"
	"net"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"
)

type v1Agent struct {
	addr     string
	requests atomic.Int32
	maxVars  int // больше значений в ответ не помещается, 0 — без предела
}

// startV1 — старое устройство: понимает только v1 с community public и ведёт
// себя по RFC 1157, то есть отвергает запрос целиком из-за одного лишнего OID.
func startV1(t *testing.T, mib map[string]gosnmp.SnmpPDU, maxVars int) *v1Agent {
	t.Helper()
	c, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	a := &v1Agent{addr: c.LocalAddr().String(), maxVars: maxVars}
	var oids []string
	for oid := range mib {
		oids = append(oids, oid)
	}
	sort.Slice(oids, func(i, j int) bool { return oidAfter(oids[j], oids[i]) })
	go func() {
		buf := make([]byte, 65535)
		g := &gosnmp.GoSNMP{Version: gosnmp.Version1}
		for {
			n, from, err := c.ReadFrom(buf)
			if err != nil {
				return
			}
			p, err := g.SnmpDecodePacket(buf[:n])
			if err != nil || p.Version != gosnmp.Version1 || p.Community != "public" {
				continue
			}
			a.requests.Add(1)
			out := make([]gosnmp.SnmpPDU, len(p.Variables))
			for i, v := range p.Variables {
				name, ok := v.Name, true
				if p.PDUType == gosnmp.GetNextRequest {
					k := sort.Search(len(oids), func(k int) bool { return oidAfter(oids[k], v.Name) })
					if ok = k < len(oids); ok {
						name = oids[k]
					}
				}
				pdu, found := mib[name]
				if !ok || !found {
					p.Error, p.ErrorIndex = gosnmp.NoSuchName, uint8(i+1)
					break
				}
				pdu.Name = name
				out[i] = pdu
			}
			if p.Error == gosnmp.NoError && a.maxVars > 0 && len(out) > a.maxVars {
				p.Error = gosnmp.TooBig
			}
			if p.Error == gosnmp.NoError {
				p.Variables = out
			}
			p.PDUType = gosnmp.GetResponse
			if raw, err := p.MarshalMsg(); err == nil {
				c.WriteTo(raw, from)
			}
		}
	}()
	return a
}

func oldSwitch() map[string]gosnmp.SnmpPDU {
	text := func(s string) gosnmp.SnmpPDU { return gosnmp.SnmpPDU{Type: gosnmp.OctetString, Value: []byte(s)} }
	integer := func(n int) gosnmp.SnmpPDU { return gosnmp.SnmpPDU{Type: gosnmp.Integer, Value: n} }
	counter := func(n uint32) gosnmp.SnmpPDU { return gosnmp.SnmpPDU{Type: gosnmp.Counter32, Value: n} }
	mib := map[string]gosnmp.SnmpPDU{
		oidSysDescr:    text("Old switch"),
		oidSysObjectID: {Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.4.1.9.1.1"},
		oidSysUpTime:   {Type: gosnmp.TimeTicks, Value: uint32(12300)},
		oidSysName:     text("sw-old"),
		// hrSystemUptime, sysContact, sysLocation, UCD и ifXTable нет
		oidBasePort + ".1":                integer(1),
		oidFdb + ".2.2.17.34.51.68.85":    integer(1),
		oidFdb + ".3.2.17.34.51.68.85":    integer(3),
		oidIPAddrTable + ".1.192.168.1.2": {Type: gosnmp.IPAddress, Value: "192.168.1.2"},
		oidIPAddrTable + ".2.192.168.1.2": integer(1),
		oidIPAddrTable + ".3.192.168.1.2": {Type: gosnmp.IPAddress, Value: "255.255.255.0"},
		".1.3.6.1.2.1.99.1.0":             integer(1),
	}
	for i, idx := range []string{".1", ".2", ".10"} {
		for col, v := range map[string]gosnmp.SnmpPDU{
			".1": integer([]int{1, 2, 10}[i]), ".2": text("Fa0/" + idx[1:]), ".3": integer(6), ".4": integer(1500),
			".5": {Type: gosnmp.Gauge32, Value: uint32(1e8)}, ".6": text("\x02\x00\x00\x00\x00" + string(rune(i+1))),
			".7": integer(1), ".8": integer(1), ".10": counter(1000), ".16": counter(2000),
		} {
			mib[oidIfTable+col+idx] = v
		}
	}
	return mib
}

func TestV1OldDevice(t *testing.T) {
	ctx := context.Background()
	auth := Auth{Version: "1", Community: "public"}
	for name, maxVars := range map[string]int{"обычный": 0, "маленькие пакеты": 3} {
		t.Run(name, func(t *testing.T) {
			a := startV1(t, oldSwitch(), maxVars)
			if _, sys, err := Probe(ctx, a.addr, auth); err != nil || sys.Name != "sw-old" || sys.Uptime != 123 {
				t.Fatalf("Probe: %+v, %v", sys, err)
			}
			a.requests.Store(0)
			s, err := Poll(ctx, a.addr, auth)
			if err != nil {
				t.Fatal(err)
			}
			if len(s.Ifaces) != 3 || s.CPU != -1 || s.MemTotal != 0 {
				t.Fatalf("Poll: %+v", s)
			}
			if f := s.Ifaces[2]; f.Index != 10 || f.Name != "Fa0/10" || !f.Physical || !f.Counters || f.HC || f.In != 1000 || f.Out != 2000 {
				t.Errorf("порт: %+v", f)
			}
			// три порта по девять колонок: по ячейке вышло бы за тридцать запросов
			if n := a.requests.Load(); maxVars == 0 && n > 30 {
				t.Errorf("слишком много запросов: %d", n)
			}
			f, up, err := PollInterface(ctx, a.addr, auth, 2)
			if err != nil || f.Name != "Fa0/2" || f.In != 1000 || up != 12300 {
				t.Errorf("PollInterface: %+v, %d, %v", f, up, err)
			}
			top, err := ReadTopology(ctx, a.addr, auth)
			if err != nil || len(top.FDB) != 1 || top.FDB[0] != (FDBEntry{"02:11:22:33:44:55", "Fa0/1"}) {
				t.Errorf("ReadTopology: %+v, %v", top, err)
			}
			_, nets, err := ReadNetworks(ctx, a.addr, auth)
			if err != nil || len(nets) != 1 || nets[0].Prefix.String() != "192.168.1.0/24" || nets[0].Iface != "Fa0/1" {
				t.Errorf("ReadNetworks: %+v, %v", nets, err)
			}
		})
	}
}

func TestDetectFallsBackToV1(t *testing.T) {
	a := startV1(t, oldSwitch(), 0)
	got, err := Detect(context.Background(), a.addr, Auth{Version: "2c", Community: "public"})
	if err != nil || got.Version != "1" {
		t.Fatalf("%+v, %v", got, err)
	}
	start := time.Now()
	if _, err := Detect(context.Background(), a.addr, Auth{Version: "2c", Community: "wrong"}); err == nil {
		t.Fatal("чужой community принят")
	}
	if d := time.Since(start); d > 4*time.Second {
		t.Errorf("молчащее устройство заняло %v: версии проверяются по очереди", d)
	}
}
