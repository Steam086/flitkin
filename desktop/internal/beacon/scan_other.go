//go:build !darwin && !linux && !windows

package beacon

import "context"

var ScanPairs func(context.Context, string, func([16]byte, []byte)) error
