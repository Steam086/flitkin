package core

import (
	"encoding/binary"
	"net"
	"slices"
	"syscall"

	"golang.org/x/sys/unix"
)

// On Linux each Interface.Addrs dumps the entire address table. Keep one
// dump for this poll only, falling back to Go's lookup on any uncertainty.
func monitorLookup() func(*net.Interface) ([]net.Addr, error) {
	data, err := syscall.NetlinkRIB(syscall.RTM_GETADDR, syscall.AF_UNSPEC)
	if err != nil {
		return (*net.Interface).Addrs
	}
	msgs, err := syscall.ParseNetlinkMessage(data)
	if err != nil {
		return (*net.Interface).Addrs
	}
	table := monitorAddressTable(msgs)
	if table == nil {
		return (*net.Interface).Addrs
	}
	return func(l *net.Interface) ([]net.Addr, error) { return table[l.Index], nil }
}

func monitorAddressTable(msgs []syscall.NetlinkMessage) map[int][]net.Addr {
	table := make(map[int][]net.Addr)
	for _, msg := range msgs {
		if msg.Header.Flags&unix.NLM_F_DUMP_INTR != 0 {
			return nil
		}
		if msg.Header.Type == syscall.NLMSG_DONE {
			if len(msg.Data) != 0 && (len(msg.Data) < 4 || binary.NativeEndian.Uint32(msg.Data) != 0) {
				return nil
			}
			return table
		}
		if msg.Header.Type != syscall.RTM_NEWADDR || len(msg.Data) < syscall.SizeofIfAddrmsg {
			return nil
		}
		var header syscall.IfAddrmsg
		if _, err := binary.Decode(msg.Data, binary.NativeEndian, &header); err != nil {
			return nil
		}
		attrs, err := syscall.ParseNetlinkRouteAttr(&msg)
		if err != nil {
			return nil
		}
		var ip net.IP
		for _, attr := range attrs {
			// IFA_ADDRESS can be the remote end of a point-to-point link.
			if attr.Attr.Type == syscall.IFA_LOCAL || attr.Attr.Type == syscall.IFA_ADDRESS && ip == nil {
				ip = attr.Value
			}
		}
		bits := 8 * len(ip)
		switch {
		case header.Family == syscall.AF_INET && len(ip) == net.IPv4len:
			ip = net.IPv4(ip[0], ip[1], ip[2], ip[3])
		case header.Family == syscall.AF_INET6 && len(ip) == net.IPv6len:
			ip = slices.Clone(ip)
		default:
			return nil
		}
		mask := net.CIDRMask(int(header.Prefixlen), bits)
		if mask == nil {
			return nil
		}
		i := int(header.Index)
		table[i] = append(table[i], &net.IPNet{IP: ip, Mask: mask})
	}
	return nil
}
