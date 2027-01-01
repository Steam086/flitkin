package gui

import (
	"github.com/egoist/mygo"
	clip "github.com/egoist/mygo/transfer"
)

func writeLocalImage(data []byte) error {
	pngData := clip.Lazy(clip.PNG, func() ([]byte, error) { return data, nil })
	return mygo.Clipboard.Write(clip.New(clip.NewItem(pngData)))
}
