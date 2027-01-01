package core

import (
	"bytes"
	"context"
	"image/png"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/image/bmp"
)

var (
	user32           = syscall.NewLazyDLL("user32.dll")
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	createWindow     = user32.NewProc("CreateWindowExW")
	destroyWindow    = user32.NewProc("DestroyWindow")
	openClipboard    = user32.NewProc("OpenClipboard")
	closeClipboard   = user32.NewProc("CloseClipboard")
	emptyClipboard   = user32.NewProc("EmptyClipboard")
	setClipboardData = user32.NewProc("SetClipboardData")
	registerFormat   = user32.NewProc("RegisterClipboardFormatW")
	globalAlloc      = kernel32.NewProc("GlobalAlloc")
	globalFree       = kernel32.NewProc("GlobalFree")
	globalLock       = kernel32.NewProc("GlobalLock")
	globalUnlock     = kernel32.NewProc("GlobalUnlock")
	moveMemory       = kernel32.NewProc("RtlMoveMemory")
)

func systemClipboard(ctx context.Context, body []byte) error { return putText(ctx, body, 0) }
func putText(ctx context.Context, body []byte, expected uint64) error {
	text, err := syscall.UTF16FromString(strings.ReplaceAll(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n", "\r\n"))
	if err != nil {
		return err
	}
	return windowsClipboard(ctx, expected, func() error {
		const cfUnicodeText = 13
		return publishClipboard(cfUnicodeText, unsafe.Slice((*byte)(unsafe.Pointer(&text[0])), len(text)*2))
	})
}

func systemImageClipboard(ctx context.Context, body []byte) error { return putImage(ctx, body, 0) }
func putImage(ctx context.Context, body []byte, expected uint64) error {
	img, err := png.Decode(bytes.NewReader(body))
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err = bmp.Encode(&buf, img); err != nil {
		return err
	}
	return windowsClipboard(ctx, expected, func() error {
		// CF_DIB omits the 14-byte BMP file header.
		const cfDIB = 8
		if err := publishClipboard(cfDIB, buf.Bytes()[14:]); err != nil {
			return err
		}
		name, _ := syscall.UTF16PtrFromString("PNG")
		if format, _, _ := registerFormat.Call(uintptr(unsafe.Pointer(name))); format != 0 {
			_ = publishClipboard(format, body)
		}
		return nil
	})
}

func windowsClipboard(ctx context.Context, expected uint64, write func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	class, _ := syscall.UTF16PtrFromString("STATIC")
	hwnd, _, err := createWindow.Call(0, uintptr(unsafe.Pointer(class)), 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
	if hwnd == 0 {
		return err
	}
	defer destroyWindow.Call(hwnd)
	name, _ := syscall.UTF16PtrFromString("ExcludeClipboardContentFromMonitorProcessing")
	exclude, _, err := registerFormat.Call(uintptr(unsafe.Pointer(name)))
	if exclude == 0 {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if ok, _, _ := openClipboard.Call(hwnd); ok != 0 {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	defer closeClipboard.Call()
	if expected != 0 && expected != winClipVersion() {
		return errClipMissing
	}
	if ok, _, err := emptyClipboard.Call(); ok == 0 {
		return err
	}
	if err := publishClipboard(exclude, []byte{1, 0, 0, 0}); err != nil {
		return err
	}
	return write()
}

func publishClipboard(format uintptr, data []byte) error {
	const gmemMoveable = 2
	n := uintptr(len(data))
	h, _, err := globalAlloc.Call(gmemMoveable, n)
	if h == 0 {
		return err
	}
	ptr, _, err := globalLock.Call(h)
	if ptr == 0 {
		globalFree.Call(h)
		return err
	}
	moveMemory.Call(ptr, uintptr(unsafe.Pointer(&data[0])), n)
	globalUnlock.Call(h)
	// SetClipboardData takes ownership only on success.
	if ok, _, err := setClipboardData.Call(format, h); ok == 0 {
		globalFree.Call(h)
		return err
	}
	return nil
}
