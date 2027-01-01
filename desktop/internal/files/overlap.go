package files

import (
	"os"
	"path/filepath"
)

// Overlaps treats unverifiable boundaries as overlapping.
func Overlaps(path, config string) bool {
	if config == "" {
		return false
	}
	var paths [2]string
	var roots [2]os.FileInfo
	for i, name := range []string{path, config} {
		absolute, err := filepath.Abs(name)
		if err != nil {
			return true
		}
		paths[i], err = filepath.EvalSymlinks(absolute)
		if err != nil {
			return true
		}
		roots[i], err = os.Stat(paths[i])
		if err != nil || !roots[i].IsDir() {
			return true
		}
	}
	if os.SameFile(roots[0], roots[1]) {
		return true
	}
	for i, child := range paths {
		for parent := filepath.Dir(child); parent != child; parent = filepath.Dir(child) {
			info, err := os.Stat(parent)
			if err != nil || os.SameFile(info, roots[1-i]) {
				return true
			}
			child = parent
		}
	}
	return false
}
