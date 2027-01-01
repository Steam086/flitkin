package core

import (
	"encoding/binary"
	"net"
	"slices"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func TestMonitorLinuxPointToPoint(t *testing.T) {
	data, err := binary.Append(nil, binary.NativeEndian, syscall.IfAddrmsg{Family: syscall.AF_INET, Prefixlen: 32, Index: 7})
	must(t, err)
	for _, kind := range []uint16{syscall.IFA_ADDRESS, syscall.IFA_LOCAL} {
		data, err = binary.Append(data, binary.NativeEndian, syscall.RtAttr{Len: 8, Type: kind})
		must(t, err)
		data = append(data, 100, 64, 0, byte(kind))
	}
	msgs := []syscall.NetlinkMessage{
		{Header: syscall.NlMsghdr{Type: syscall.RTM_NEWADDR}, Data: data},
		{Header: syscall.NlMsghdr{Type: syscall.NLMSG_DONE}},
	}
	addrs := monitorAddressTable(msgs)[7]
	clear(data)
	if len(addrs) != 1 || addrs[0].String() != "100.64.0.2/32" {
		t.Fatal("expected the local endpoint, independent of the dump buffer")
	}
}

func TestMonitorLinuxAddressDump(t *testing.T) {
	links, err := net.Interfaces()
	must(t, err)
	dump, err := syscall.NetlinkRIB(syscall.RTM_GETADDR, syscall.AF_UNSPEC)
	must(t, err)
	msgs, err := syscall.ParseNetlinkMessage(dump)
	must(t, err)
	table := monitorAddressTable(msgs)
	if table == nil {
		t.Fatal("could not read address dump")
	}
	for _, l := range links {
		addrs, err := l.Addrs()
		must(t, err)
		if !slices.EqualFunc(addrs, table[l.Index], func(a, b net.Addr) bool { return a.String() == b.String() }) {
			// Do not fail for an interface change between system calls.
			second, err := syscall.NetlinkRIB(syscall.RTM_GETADDR, syscall.AF_UNSPEC)
			must(t, err)
			if !slices.Equal(dump, second) {
				t.Skip("network changed during comparison")
			}
			t.Fatal("bulk lookup differs from Interface.Addrs")
		}
	}
	for _, invalid := range [][]syscall.NetlinkMessage{
		nil,
		{{Header: syscall.NlMsghdr{Type: syscall.NLMSG_DONE, Flags: unix.NLM_F_DUMP_INTR}}},
		{{Header: syscall.NlMsghdr{Type: syscall.NLMSG_DONE}, Data: []byte{1, 0, 0, 0}}},
		{{Header: syscall.NlMsghdr{Type: syscall.RTM_NEWADDR}}, {Header: syscall.NlMsghdr{Type: syscall.NLMSG_DONE}}},
	} {
		if monitorAddressTable(invalid) != nil {
			t.Fatal("accepted incomplete address dump")
		}
	}
}
