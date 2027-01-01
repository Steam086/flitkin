package files

import (
	"net"
	"slices"
	"testing"
)

func TestPairingIPv6(t *testing.T) {
	address := func(index int, ip string, state ipv6State) pairIPv6 {
		return pairIPv6{net.Interface{Index: index}, &net.IPNet{IP: net.ParseIP(ip), Mask: net.CIDRMask(64, 128)}, state}
	}
	stable := address(1, "2001:db8:1:2::1", ipv6Stable)
	second := address(1, "2001:db8:1:2::2", ipv6Stable)
	temp := address(1, "2001:db8:1:2::3", ipv6Temporary)
	rotated := address(1, "2001:db8:1:2::4", ipv6Temporary)
	otherPrefix := address(1, "2001:db8:1:3::1", ipv6Temporary)
	otherLink := address(2, "2001:db8:1:2::5", ipv6Temporary)
	unknown := address(1, "2001:db8:1:2::6", ipv6Unknown)
	unready := address(1, "2001:db8:1:2::7", ipv6Unavailable)

	for _, tt := range []struct {
		name       string
		candidates []pairIPv6
		want       []*net.IPNet
	}{
		{"stable wins even if last", []pairIPv6{temp, rotated, stable}, []*net.IPNet{stable.addr}},
		{"keep distinct stable addresses", []pairIPv6{stable, temp, second}, []*net.IPNet{stable.addr, second.addr}},
		{"one fallback per link and prefix", []pairIPv6{otherLink, otherPrefix, stable, temp}, []*net.IPNet{stable.addr, otherLink.addr, otherPrefix.addr}},
		{"temporary only", []pairIPv6{unready, temp, rotated}, []*net.IPNet{temp.addr}},
		{"no usable address", []pairIPv6{unready}, nil},
		{"unknown flags do not hide addresses", []pairIPv6{temp, unknown}, []*net.IPNet{unknown.addr, temp.addr}},
		{"prefer known stable", []pairIPv6{unknown, stable}, []*net.IPNet{stable.addr, unknown.addr}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := pairingIPv6(tt.candidates); !slices.Equal(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}
