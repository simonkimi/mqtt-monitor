package main

import (
	"net"
	"net/netip"
	"strconv"
)

// InterfaceInfo identifies the local IP's adapter, not the remote client's medium
// or the physical path of individual packets (which may cross routers or VPNs).
type InterfaceInfo struct {
	Name, Type, LocalIP string
}

func (i InterfaceInfo) Label() string {
	kind := i.Type
	if kind == "" {
		kind = "未知"
	}
	if i.Name != "" {
		return "本机网卡：" + kind + " · " + i.Name
	}
	return "本机网卡：" + kind
}

type localInterface struct {
	index int
	name  string
	ips   []netip.Addr
}

func connectionInterface(conn net.Conn) InterfaceInfo {
	if conn == nil {
		return InterfaceInfo{}
	}
	addr, ok := conn.LocalAddr().(*net.TCPAddr)
	if !ok || addr == nil {
		return InterfaceInfo{}
	}
	ip, ok := netip.AddrFromSlice(addr.IP)
	if !ok {
		return InterfaceInfo{}
	}
	ip = ip.Unmap().WithZone(addr.Zone)
	// Loopback traffic never traverses a physical adapter, including when a
	// local client connects to another address in 127.0.0.0/8.
	if ip.IsLoopback() {
		return InterfaceInfo{Type: "本机回环", LocalIP: ip.String()}
	}
	adapters, _ := net.Interfaces()
	var interfaces []localInterface
	for _, adapter := range adapters {
		addresses, err := adapter.Addrs()
		if err != nil {
			continue
		}
		item := localInterface{index: adapter.Index, name: adapter.Name}
		for _, address := range addresses {
			if prefix, err := netip.ParsePrefix(address.String()); err == nil {
				item.ips = append(item.ips, prefix.Addr().Unmap())
			}
		}
		interfaces = append(interfaces, item)
	}
	info, index := matchLocalInterface(ip, interfaces)
	if index != 0 {
		info.Type = interfaceType(index)
	}
	return info
}

func matchLocalInterface(ip netip.Addr, interfaces []localInterface) (InterfaceInfo, int) {
	info := InterfaceInfo{LocalIP: ip.String()}
	index := 0
	for _, adapter := range interfaces {
		if ip.Zone() != "" && ip.Zone() != adapter.name && ip.Zone() != strconv.Itoa(adapter.index) {
			continue
		}
		for _, address := range adapter.ips {
			if address.Unmap().WithZone("") == ip.Unmap().WithZone("") {
				// An unscoped address assigned to multiple adapters is ambiguous.
				if info.Name != "" {
					return InterfaceInfo{LocalIP: ip.String()}, 0
				}
				info.Name = adapter.name
				index = adapter.index
				break
			}
		}
	}
	return info, index
}
