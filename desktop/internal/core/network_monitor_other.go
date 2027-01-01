//go:build !linux

package core

import "net"

func monitorLookup() func(*net.Interface) ([]net.Addr, error) {
	return (*net.Interface).Addrs
}
