package main

import (
	"net"
	"net/netip"
	"testing"
)

func TestMatchLocalInterface(t *testing.T) {
	interfaces := []localInterface{
		{index: 3, name: "Wi-Fi", ips: []netip.Addr{netip.MustParseAddr("192.168.1.20"), netip.MustParseAddr("fe80::1")}},
		{index: 7, name: "Ethernet", ips: []netip.Addr{netip.MustParseAddr("192.168.1.21"), netip.MustParseAddr("fe80::1")}},
	}
	for _, tc := range []struct {
		ip, name string
		index    int
	}{
		{"192.168.1.20", "Wi-Fi", 3},
		{"192.168.1.21", "Ethernet", 7},
		// Matching a shared subnet is insufficient to identify the adapter.
		{"192.168.1.22", "", 0},
		{"::ffff:192.168.1.20", "Wi-Fi", 3},
		{"fe80::1%7", "Ethernet", 7},
		{"fe80::1%Wi-Fi", "Wi-Fi", 3},
		{"fe80::1%9", "", 0},
		{"fe80::1", "", 0},
	} {
		t.Run(tc.ip, func(t *testing.T) {
			info, index := matchLocalInterface(netip.MustParseAddr(tc.ip), interfaces)
			if info.Name != tc.name || index != tc.index || info.LocalIP != tc.ip {
				t.Fatalf("got %+v, index %d; want %s, index %d", info, index, tc.name, tc.index)
			}
		})
	}
}

func TestConnectionInterfaceUnavailable(t *testing.T) {
	if got := connectionInterface(nil); got != (InterfaceInfo{}) || got.Label() != "本机网卡：未知" {
		t.Fatalf("nil connection: %+v", got)
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if got := connectionInterface(a); got != (InterfaceInfo{}) {
		t.Fatalf("non-TCP connection: %+v", got)
	}
}
