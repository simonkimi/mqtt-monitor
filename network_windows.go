package main

import "golang.org/x/sys/windows"

func interfaceType(index int) string {
	row := windows.MibIfRow2{InterfaceIndex: uint32(index)}
	if err := windows.GetIfEntry2Ex(windows.MibIfEntryNormalWithoutStatistics, &row); err != nil {
		return "未知"
	}
	return windowsInterfaceType(row.Type, row.InterfaceAndOperStatusFlags&1 != 0)
}

func windowsInterfaceType(kind uint32, hardware bool) string {
	switch kind {
	case windows.IF_TYPE_SOFTWARE_LOOPBACK:
		return "本机回环"
	case windows.IF_TYPE_TUNNEL, windows.IF_TYPE_PPP:
		return "隧道 / VPN"
	case windows.IF_TYPE_ETHERNET_CSMACD, windows.IF_TYPE_IEEE80211:
		if !hardware {
			return "虚拟网卡"
		}
		if kind == windows.IF_TYPE_IEEE80211 {
			return "Wi-Fi"
		}
		return "有线网"
	default:
		return "其他"
	}
}
