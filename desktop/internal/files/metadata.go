package files

import (
	"io"
	"io/fs"
	"os"

	"flitkin/internal/privatefile"
)

func ReadMetadata(path string, limit int64) ([]byte, error) {
	return readMetadata(path, limit, statMetadata)
}

func ReadPrivateRecord(path string, limit int64) ([]byte, error) {
	return readMetadata(path, limit, Snapshot)
}

func readMetadata(path string, limit int64, stat func(string) (os.FileInfo, error)) ([]byte, error) {
	before, err := stat(path)
	if err != nil {
		return nil, err
	}
	n := before.Size()
	if !before.Mode().IsRegular() || n < 0 || n > limit || int64(int(n)) != n {
		return nil, fs.ErrInvalid
	}
	f, err := privatefile.OpenMetadata(path)
	if os.IsNotExist(err) {
		return nil, fs.ErrInvalid
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := SourceInfo(f)
	if err != nil {
		return nil, err
	}
	if !SameSource(before, opened) {
		return nil, fs.ErrInvalid
	}
	data := make([]byte, int(n))
	if _, err = io.ReadFull(f, data); err != nil {
		return nil, err
	}
	var extra [1]byte
	if _, err = f.Read(extra[:]); err != io.EOF {
		if err == nil {
			err = fs.ErrInvalid
		}
		return nil, err
	}
	after, err := stat(path)
	if err != nil || !SameSource(opened, after) {
		return nil, fs.ErrInvalid
	}
	return data, nil
}
