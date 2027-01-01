package ipc

import (
	"os"
	"path/filepath"

	"flitkin/internal/files"
	"flitkin/internal/privatefile"
)

// A window may miss the shutdown itself. Only an explicit Quit for the
// instance it was using should close it, never a crash or a restart.
func (l *Listener) MarkQuit() error {
	if l.instance == "" {
		return os.ErrInvalid
	}
	path := l.Addr().String() + ".quit"
	file, err := privatefile.CreateTemp(filepath.Dir(path), ".quit-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(l.instance)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func (cl *Client) QuitInstance() string {
	data, err := files.ReadMetadata(cl.path+".quit", 128)
	if err != nil {
		return ""
	}
	return string(data)
}
