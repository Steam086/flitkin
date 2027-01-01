//go:build !darwin

package beacon

import "errors"

func IsWorker([]string) bool { return false }
func Worker() error          { return errors.ErrUnsupported }
