package files

import "testing"

func TestDarwinIPv6State(t *testing.T) {
	for flags, want := range map[uint32]ipv6State{
		0: ipv6Stable, 0x440: ipv6Stable, 0xc0: ipv6Temporary,
		0x42: ipv6Unavailable, 0x44: ipv6Unavailable, 0x48: ipv6Unavailable,
		0xd0: ipv6Unavailable, 0x2c0: ipv6Unavailable,
	} {
		if got := darwinIPv6State(flags); got != want {
			t.Errorf("flags %#x: got %v, want %v", flags, got, want)
		}
	}
}
