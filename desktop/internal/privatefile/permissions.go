package privatefile

import (
	"os"
	"runtime"
)

// Preserve the Unix access policy for existing metadata and legacy paths.
func OpenMetadata(path string) (*os.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS == "windows" {
		if err := Check(f); err != nil {
			f.Close()
			return nil, &os.PathError{Op: "check permissions", Path: path, Err: os.ErrPermission}
		}
	}
	return f, nil
}

func CheckPath(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return Check(f)
}
