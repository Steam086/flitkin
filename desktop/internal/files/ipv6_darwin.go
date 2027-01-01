package files

import (
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

func classifyIPv6(candidates []pairIPv6) {
	fd, err := unix.Socket(unix.AF_INET6, unix.SOCK_DGRAM, 0)
	if err != nil {
		return
	}
	defer unix.Close(fd)
	for i, c := range candidates {
		var req struct {
			name [unix.IFNAMSIZ]byte
			addr unix.RawSockaddrInet6
			_    [272 - unix.SizeofSockaddrInet6]byte
		}
		copy(req.name[:], c.link.Name)
		req.addr.Len = unix.SizeofSockaddrInet6
		req.addr.Family = unix.AF_INET6
		copy(req.addr.Addr[:], c.addr.IP)
		const getFlags = 0xc1206949
		_, _, errno := syscall.Syscall(unix.SYS_IOCTL, uintptr(fd), getFlags, uintptr(unsafe.Pointer(&req)))
		if errno == 0 {
			candidates[i].state = darwinIPv6State(*(*uint32)(unsafe.Pointer(&req.addr)))
		}
	}
}

func darwinIPv6State(flags uint32) ipv6State {
	const (
		tentative  = 0x02
		duplicated = 0x04
		detached   = 0x08
		deprecated = 0x10
		temporary  = 0x80
		optimistic = 0x200
	)
	switch {
	case flags&(tentative|duplicated|detached|deprecated|optimistic) != 0:
		return ipv6Unavailable
	case flags&temporary != 0:
		return ipv6Temporary
	default:
		return ipv6Stable
	}
}
