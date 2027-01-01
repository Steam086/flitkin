//go:build linux || darwin

package core

import (
	"golang.org/x/sys/unix"
	"os"
	"syscall"
)

func sameDisk(part *os.File, root *os.Root) bool {
	a, e1 := part.Stat()
	b, e2 := root.Stat(".")
	return e1 == nil && e2 == nil && a.Sys().(*syscall.Stat_t).Dev == b.Sys().(*syscall.Stat_t).Dev
}

// Link relative to the verified directory descriptor to prevent path swaps.
func linkPart(part *os.File, root *os.Root, name string) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	return unix.Linkat(unix.AT_FDCWD, part.Name(), int(dir.Fd()), name, 0)
}
