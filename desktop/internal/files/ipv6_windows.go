package files

import "golang.org/x/sys/windows"

func classifyIPv6(candidates []pairIPv6) {
	for i, c := range candidates {
		row := windows.MibUnicastIpAddressRow{InterfaceIndex: uint32(c.link.Index)}
		row.Address.Family = windows.AF_INET6
		copy(row.Address.Addr[:], c.addr.IP)
		if windows.GetUnicastIpAddressEntry(&row) != nil {
			continue
		}
		switch {
		case row.DadState != windows.IpDadStatePreferred || row.PreferredLifetime == 0 || row.SkipAsSource != 0:
			candidates[i].state = ipv6Unavailable
		case row.PrefixOrigin == windows.IpPrefixOriginRouterAdvertisement && row.SuffixOrigin == windows.IpSuffixOriginRandom:
			candidates[i].state = ipv6Temporary
		default:
			candidates[i].state = ipv6Stable
		}
	}
}
