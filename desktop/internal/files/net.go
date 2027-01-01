package files

import (
	"net"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

func Interfaces() []*net.IPNet { return interfaces(false, nil) }

// LANAddresses applies the normal LAN policy to a monitor's private interface list.
func LANAddresses(links []net.Interface, addresses func(*net.Interface) ([]net.Addr, error)) []*net.IPNet {
	return interfaceAddresses(links, addresses, false, nil)
}

func PairingInterfaces() []*net.IPNet { return interfaces(true, nil) }

func PairingIPv6For(primary net.IP) *net.IPNet {
	if primary.To4() != nil {
		for _, n := range interfaces(true, primary) {
			if n.IP.To4() == nil {
				return n
			}
		}
	}
	return nil
}

func interfaces(pairing bool, on net.IP) []*net.IPNet {
	links, _ := net.Interfaces()
	return interfaceAddresses(links, (*net.Interface).Addrs, pairing, on)
}

func bridgeRank(name string) int {
	if name == "docker0" {
		return 1
	}
	if id, ok := strings.CutPrefix(name, "br-"); ok && len(id) == 12 {
		if _, err := strconv.ParseUint(id, 16, 48); err == nil {
			return 1
		}
	}
	return 0
}

func interfaceAddresses(links []net.Interface, addresses func(*net.Interface) ([]net.Addr, error), pairing bool, on net.IP) []*net.IPNet {
	if runtime.GOOS == "linux" {
		// Reconnect tickets have limited slots. Keep Docker bridges available for explicit selection.
		slices.SortStableFunc(links, func(a, b net.Interface) int {
			return bridgeRank(a.Name) - bridgeRank(b.Name)
		})
	}
	var v4, v6 []*net.IPNet
	var candidates []pairIPv6
	for _, link := range links {
		if link.Flags&net.FlagUp == 0 || link.Flags&(net.FlagLoopback|net.FlagPointToPoint) != 0 {
			continue
		}
		addrs, _ := addresses(&link)
		if on != nil {
			found := false
			for _, a := range addrs {
				if n, ok := a.(*net.IPNet); ok && n.IP.Equal(on) {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		for _, a := range addrs {
			n, ok := a.(*net.IPNet)
			if !ok || !n.IP.IsGlobalUnicast() {
				continue
			}
			if n.IP.To4() != nil && n.IP.IsPrivate() {
				v4 = append(v4, n)
			} else if n.IP.To4() == nil && n.IP[0]&0xe0 == 0x20 {
				if pairing {
					candidates = append(candidates, pairIPv6{link: link, addr: n})
				} else {
					v6 = append(v6, n)
				}
			}
		}
	}
	if len(candidates) > 0 {
		classifyIPv6(candidates)
		v6 = pairingIPv6(candidates)
	}
	return append(v4, v6...)
}

type ipv6State uint8

const (
	ipv6Unknown ipv6State = iota
	ipv6Stable
	ipv6Temporary
	ipv6Unavailable
)

type pairIPv6 struct {
	link  net.Interface
	addr  *net.IPNet
	state ipv6State
}

func pairingIPv6(candidates []pairIPv6) []*net.IPNet {
	type subnet struct {
		index  int
		prefix [8]byte
	}
	covered := make(map[subnet]bool)
	var result []*net.IPNet
	for _, state := range []ipv6State{ipv6Stable, ipv6Unknown, ipv6Temporary} {
		for _, c := range candidates {
			if c.state != state {
				continue
			}
			key := subnet{c.link.Index, [8]byte(c.addr.IP)}
			if state == ipv6Temporary && covered[key] {
				continue
			}
			if state != ipv6Unknown {
				covered[key] = true
			}
			result = append(result, c.addr)
		}
	}
	return result
}

func CampusIPv6(local *net.IPNet, peer net.IP) bool {
	subnet := net.IPNet{IP: local.IP, Mask: net.CIDRMask(47, 128)}
	return len(local.IP) == net.IPv6len && local.IP[0]&0xe0 == 0x20 && subnet.Contains(peer)
}
