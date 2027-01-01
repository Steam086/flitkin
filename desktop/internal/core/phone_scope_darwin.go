package core

import (
	"context"
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

// Binding the source IP alone can still route LAN traffic through a VPN.
func scopeLANControl(local net.IP) (func(string, string, syscall.RawConn) error, error) {
	if local == nil || local.IsLoopback() {
		return nil, nil
	}
	link, err := net.InterfaceByName(interfaceName(local))
	if err != nil {
		return nil, err
	}
	level, option := unix.IPPROTO_IPV6, unix.IPV6_BOUND_IF
	if local.To4() != nil {
		level, option = unix.IPPROTO_IP, unix.IP_BOUND_IF
	}
	return func(_, _ string, raw syscall.RawConn) error {
		var setErr error
		if err := raw.Control(func(fd uintptr) {
			setErr = unix.SetsockoptInt(int(fd), level, option, link.Index)
		}); err != nil {
			return err
		}
		return setErr
	}, nil
}

func scopePhoneDial(d *net.Dialer, r route) error {
	if r.local == nil || r.local.IsLoopback() || r.local.Equal(r.remote) {
		return nil
	}
	control, err := scopeLANControl(r.local)
	if err != nil {
		return err
	}
	d.Control = control
	return nil
}

func listenPhoneLAN(ctx context.Context, ip net.IP) (*net.TCPListener, error) {
	var lc net.ListenConfig
	if control, err := scopeLANControl(ip); err == nil && control != nil {
		lc.Control = control
	}
	network := "tcp6"
	if ip.To4() != nil {
		network = "tcp4"
	}
	ln, err := lc.Listen(ctx, network, (&net.TCPAddr{IP: ip}).String())
	if err != nil {
		return nil, err
	}
	return ln.(*net.TCPListener), nil
}
