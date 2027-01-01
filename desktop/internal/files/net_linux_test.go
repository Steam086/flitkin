package files

import (
	"net"
	"slices"
	"testing"
)

func TestDockerBridgePriority(t *testing.T) {
	var links []net.Interface
	nets := make(map[string][]net.Addr)
	add := func(name string, ips ...string) {
		links = append(links, net.Interface{Index: len(links) + 1, Name: name, Flags: net.FlagUp})
		for _, ip := range ips {
			nets[name] = append(nets[name], &net.IPNet{IP: net.ParseIP(ip)})
		}
	}
	add("docker0", "172.17.0.1", "2001:db8:17::1")
	add("br-012345abcdef", "172.18.0.1")
	add("br-012345abcde2", "172.19.0.1")
	add("br-012345abcde3", "172.20.0.1")
	add("wlan0", "192.168.1.5", "2001:db8:1::5")
	add("br-lan", "192.168.2.5")
	add("eth0", "10.0.0.5")
	add("br-localnetwork", "192.168.3.5")
	addrs := func(link *net.Interface) ([]net.Addr, error) { return nets[link.Name], nil }
	check := func(links []net.Interface, pairing bool, on net.IP, want ...string) {
		t.Helper()
		var got []string
		for _, n := range interfaceAddresses(slices.Clone(links), addrs, pairing, on) {
			got = append(got, n.IP.String())
		}
		if !slices.Equal(got, want) {
			t.Errorf("pairing=%t, on=%v: got %v, want %v", pairing, on, got, want)
		}
	}
	for _, pairing := range []bool{false, true} {
		check(links, pairing, nil, "192.168.1.5", "192.168.2.5", "10.0.0.5", "192.168.3.5",
			"172.17.0.1", "172.18.0.1", "172.19.0.1", "172.20.0.1", "2001:db8:1::5", "2001:db8:17::1")
		check(links[:2], pairing, nil, "172.17.0.1", "172.18.0.1", "2001:db8:17::1")
	}
	check(links, true, net.ParseIP("172.17.0.1"), "172.17.0.1", "2001:db8:17::1")
}
