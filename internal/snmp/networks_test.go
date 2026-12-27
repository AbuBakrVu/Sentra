package snmp

import (
	"slices"
	"testing"

	"github.com/gosnmp/gosnmp"
)

func TestNetworks(t *testing.T) {
	pdu := func(name string, v any) gosnmp.SnmpPDU { return gosnmp.SnmpPDU{Name: name, Value: v} }
	rows := map[string][]gosnmp.SnmpPDU{
		oidIfXTable + ".1":    {pdu(oidIfXTable+".1.3", []byte("vlan10"))},
		oidIPAddrTable + ".2": {pdu(oidIPAddrTable+".2.192.168.10.1", 3)},
		oidIPAddrTable + ".3": {pdu(oidIPAddrTable+".3.192.168.10.1", "255.255.255.0"), pdu(oidIPAddrTable+".3.10.0.0.1", "255.0.255.0")},
		oidCidrRoute:          {pdu(oidCidrRoute+".10.5.0.0.255.255.252.0.0.192.168.10.2", "10.5.0.0"), pdu(oidCidrRoute+".0.0.0.0.0.0.0.0.0.1.1.1.1", "0.0.0.0")},
		oidInetCidrRoute:      {pdu(oidInetCidrRoute+".1.4.10.6.0.0.24.2.0.0.1.4.192.168.10.2", 3), pdu(oidInetCidrRoute+".2.16.1.2", 3)},
		oidOldRoute:           {pdu(oidOldRoute+".10.7.0.0", "255.255.255.0")},
	}
	if n := ifaceNets(rows, ifNames(rows)); len(n) != 1 || n[0].Prefix.String() != "192.168.10.0/24" || n[0].Iface != "vlan10" {
		t.Errorf("интерфейсы: %+v", n)
	}
	var got []string
	for _, n := range routeNets(rows) {
		got = append(got, n.Prefix.String())
	}
	if !slices.Equal(got, []string{"0.0.0.0/0", "10.5.0.0/22", "10.6.0.0/24", "10.7.0.0/24"}) {
		t.Errorf("маршруты: %v", got)
	}
}
