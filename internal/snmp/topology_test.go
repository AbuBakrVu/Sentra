package snmp

import (
	"testing"

	"github.com/gosnmp/gosnmp"
)

func TestParseTopology(t *testing.T) {
	pdu := func(name string, v any) gosnmp.SnmpPDU { return gosnmp.SnmpPDU{Name: name, Value: v} }
	pc := []byte{2, 0, 0, 0, 1, 1}
	sw := []byte{2, 0, 0, 0, 0, 2}
	rows := map[string][]gosnmp.SnmpPDU{
		oidIfTable + ".2":  {pdu(oidIfTable+".2.10", []byte("GigabitEthernet0/1")), pdu(oidIfTable+".2.11", []byte("GigabitEthernet0/2"))},
		oidIfTable + ".6":  {pdu(oidIfTable+".6.10", sw)},
		oidIfXTable + ".1": {pdu(oidIfXTable+".1.10", []byte("Gi0/1"))},
		oidARP:             {pdu(oidARP+".10.192.168.1.5", pc)},
		oidBasePort:        {pdu(oidBasePort+".1", 10), pdu(oidBasePort+".2", 11)},
		oidQFdb: {
			pdu(oidQFdb+".2.1.2.0.0.0.1.1", 1), pdu(oidQFdb+".3.1.2.0.0.0.1.1", 3), // найден на порту 1
			pdu(oidQFdb+".2.1.2.0.0.0.0.2", 2), pdu(oidQFdb+".3.1.2.0.0.0.0.2", 4), // собственный
		},
		oidLldpLocPort: {pdu(oidLldpLocPort+".2.2", 5), pdu(oidLldpLocPort+".3.2", []byte("Gi0/2"))},
		oidLldpRem: {
			pdu(oidLldpRem+".4.0.2.1", 4), pdu(oidLldpRem+".5.0.2.1", []byte{2, 0, 0, 0, 0, 9}),
			pdu(oidLldpRem+".6.0.2.1", 5), pdu(oidLldpRem+".7.0.2.1", []byte("ether1")), pdu(oidLldpRem+".9.0.2.1", []byte("gw")),
		},
		oidLldpRemAddr: {pdu(oidLldpRemAddr+".3.0.2.1.1.4.192.168.1.1", 2)},
		oidMNDP: {pdu(oidMNDP+".2.1", "192.168.1.9"), pdu(oidMNDP+".3.1", []byte{2, 0, 0, 0, 0, 8}),
			pdu(oidMNDP+".6.1", []byte("cap")), pdu(oidMNDP+".8.1", 10)},
	}
	top := parseTopology(System{}, rows, map[string]gosnmp.SnmpPDU{oidIPForwarding: pdu(oidIPForwarding, 1)})
	if !top.Forwarding || top.ARP["192.168.1.5"] != "02:00:00:00:01:01" {
		t.Errorf("ARP: %+v", top)
	}
	if len(top.FDB) != 1 || top.FDB[0] != (FDBEntry{"02:00:00:00:01:01", "Gi0/1"}) {
		t.Errorf("FDB: %+v", top.FDB)
	}
	want := []Neighbor{
		{Proto: "lldp", LocalPort: "Gi0/2", RemotePort: "ether1", Name: "gw", MAC: "02:00:00:00:00:09", IP: "192.168.1.1"},
		{Proto: "mndp", LocalPort: "Gi0/1", Name: "cap", MAC: "02:00:00:00:00:08", IP: "192.168.1.9"},
	}
	if len(top.Neighbors) != 2 || top.Neighbors[0] != want[0] || top.Neighbors[1] != want[1] {
		t.Errorf("соседи: %+v", top.Neighbors)
	}
}
