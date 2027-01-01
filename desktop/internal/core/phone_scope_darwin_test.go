package core

import (
	"context"
	"net"
	"testing"

	"flitkin/internal/files"
	"golang.org/x/sys/unix"
)

func TestPhoneScopeUsesOwner(t *testing.T) {
	nets := files.Interfaces()
	if len(nets) == 0 {
		t.Skip("no LAN interface")
	}
	for _, n := range nets {
		name, level, option := "tcp6", unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF
		if n.IP.To4() != nil {
			name, level, option = "tcp4", unix.IPPROTO_IP, unix.IP_BOUND_IF
		}
		link, err := net.InterfaceByName(interfaceName(n.IP))
		must(t, err)
		d := net.Dialer{}
		must(t, scopePhoneDial(&d, route{local: n.IP}))
		socket, err := net.ListenTCP(name, &net.TCPAddr{IP: n.IP})
		must(t, err)
		defer socket.Close()
		raw, err := socket.SyscallConn()
		must(t, err)
		must(t, d.Control(name, "", raw))
		var index int
		must(t, raw.Control(func(fd uintptr) {
			index, err = unix.GetsockoptInt(int(fd), level, option)
		}))
		must(t, err)
		if index != link.Index {
			t.Fatal("phone route is not scoped to the selected LAN interface")
		}

		scoped, err := listenPhoneLAN(context.Background(), n.IP)
		must(t, err)
		defer scoped.Close()
		scopedRaw, err := scoped.SyscallConn()
		must(t, err)
		var listenIndex int
		must(t, scopedRaw.Control(func(fd uintptr) {
			listenIndex, err = unix.GetsockoptInt(int(fd), level, option)
		}))
		must(t, err)
		if listenIndex != link.Index {
			t.Fatal("LAN reconnect listener is not scoped to the owning interface")
		}
	}
}
