//go:build !darwin

package core

import (
	"context"
	"net"
)

func scopePhoneDial(*net.Dialer, route) error { return nil }

func listenPhoneLAN(ctx context.Context, ip net.IP) (*net.TCPListener, error) {
	var lc net.ListenConfig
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
