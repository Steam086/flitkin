package files

import (
	"encoding/hex"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func classifyIPv6(candidates []pairIPv6) {
	data, err := os.ReadFile("/proc/net/if_inet6")
	if err != nil {
		return
	}
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) != 6 {
			continue
		}
		flags, err := strconv.ParseUint(fields[4], 16, 32)
		if err != nil {
			continue
		}
		for i, c := range candidates {
			if c.link.Name != fields[5] || hex.EncodeToString(c.addr.IP) != fields[0] {
				continue
			}
			switch {
			case flags&(unix.IFA_F_TENTATIVE|unix.IFA_F_OPTIMISTIC|unix.IFA_F_DADFAILED|unix.IFA_F_DEPRECATED) != 0:
				candidates[i].state = ipv6Unavailable
			case flags&unix.IFA_F_TEMPORARY != 0:
				candidates[i].state = ipv6Temporary
			default:
				candidates[i].state = ipv6Stable
			}
		}
	}
}
