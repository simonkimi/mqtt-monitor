package main

import (
	"net"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsInterfaceType(t *testing.T) {
	for _, tc := range []struct {
		kind     uint32
		hardware bool
		want     string
	}{
		{windows.IF_TYPE_IEEE80211, true, "Wi-Fi"},
		{windows.IF_TYPE_ETHERNET_CSMACD, true, "有线网"},
		{windows.IF_TYPE_ETHERNET_CSMACD, false, "虚拟网卡"},
		{windows.IF_TYPE_IEEE80211, false, "虚拟网卡"},
		{windows.IF_TYPE_SOFTWARE_LOOPBACK, false, "本机回环"},
		{windows.IF_TYPE_TUNNEL, false, "隧道 / VPN"},
		{windows.IF_TYPE_PPP, false, "隧道 / VPN"},
		{windows.IF_TYPE_OTHER, true, "其他"},
	} {
		if got := windowsInterfaceType(tc.kind, tc.hardware); got != tc.want {
			t.Errorf("type %d, hardware %t: got %q, want %q", tc.kind, tc.hardware, got, tc.want)
		}
	}
	if got := interfaceType(0); got != "未知" {
		t.Errorf("invalid interface: %q", got)
	}
}

func TestWindowsSystemInterfaces(t *testing.T) {
	adapters, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, adapter := range adapters {
		kind := interfaceType(adapter.Index)
		if kind == "未知" {
			t.Errorf("could not read system type for %s (index %d)", adapter.Name, adapter.Index)
		}
		t.Logf("%s (index %d): %s", adapter.Name, adapter.Index, kind)
	}
}
