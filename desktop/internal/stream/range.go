package stream

import (
	"net/http"
	"strconv"
	"strings"
)

// The returned end is exclusive. A malformed range must never start a full download.
func byteRange(values []string, size int64) (int64, int64, int) {
	if len(values) == 0 {
		return 0, size, http.StatusOK
	}
	unit, value, ok := strings.Cut(values[0], "=")
	from, to, dash := strings.Cut(value, "-")
	if len(values) != 1 || !ok || !strings.EqualFold(unit, "bytes") || !dash || from == "" && to == "" {
		return 0, 0, http.StatusBadRequest
	}
	number := func(s string) (int64, bool) {
		v, err := strconv.ParseUint(s, 10, 63)
		return int64(v), err == nil
	}
	if from == "" {
		n, valid := number(to)
		if !valid {
			return 0, 0, http.StatusBadRequest
		}
		if n == 0 {
			return 0, 0, http.StatusRequestedRangeNotSatisfiable
		}
		return max(0, size-n), size, http.StatusPartialContent
	}
	start, valid := number(from)
	if !valid {
		return 0, 0, http.StatusBadRequest
	}
	last := size - 1
	if to != "" {
		last, valid = number(to)
		if !valid {
			return 0, 0, http.StatusBadRequest
		}
	}
	if start >= size || last < start {
		return 0, 0, http.StatusRequestedRangeNotSatisfiable
	}
	return start, min(last, size-1) + 1, http.StatusPartialContent
}
