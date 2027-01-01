package files

import (
	"os"
	"syscall"
)

func platformHidden(info os.FileInfo) bool {
	const ufHidden = 0x8000 // UF_HIDDEN in sys/stat.h
	return info.Sys().(*syscall.Stat_t).Flags&ufHidden != 0
}
