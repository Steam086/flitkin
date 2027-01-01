package core

import (
	"context"
	"encoding/binary"
	"runtime"
	"syscall"
	"unsafe"

	cs "flitkin/internal/clipsync"
	"flitkin/internal/files"
)

var (
	clipSeq    = user32.NewProc("GetClipboardSequenceNumber")
	clipData   = user32.NewProc("GetClipboardData")
	clipHas    = user32.NewProc("IsClipboardFormatAvailable")
	globalSize = kernel32.NewProc("GlobalSize")
	ticks      = kernel32.NewProc("GetTickCount64")
)

func clipClock() int64       { v, _, _ := ticks.Call(); return int64(v) }
func winClipVersion() uint64 { v, _, _ := clipSeq.Call(); return uint64(uint32(v)) }
func commitClip(ctx context.Context, kind byte, body []byte, expected uint64) error {
	if kind == cs.Image {
		return putImage(ctx, body, expected)
	}
	return putText(ctx, body, expected)
}
func winFormat(name string) uintptr {
	p, _ := syscall.UTF16PtrFromString(name)
	id, _, _ := registerFormat.Call(uintptr(unsafe.Pointer(p)))
	return id
}
func winBytes(id uintptr, limit uintptr) []byte {
	h, _, _ := clipData.Call(id)
	if h == 0 {
		return nil
	}
	n, _, _ := globalSize.Call(h)
	if n == 0 || n > limit {
		return nil
	}
	p, _, _ := globalLock.Call(h)
	if p == 0 {
		return nil
	}
	defer globalUnlock.Call(h)
	data := make([]byte, n)
	moveMemory.Call(uintptr(unsafe.Pointer(&data[0])), p, n)
	return data
}
func winRead(mask byte) (ev clipEvent) {
	if ok, _, _ := openClipboard.Call(0); ok == 0 {
		return
	}
	defer closeClipboard.Call()
	ev.version = winClipVersion()
	if ev.version == 0 {
		return
	}
	for _, name := range []string{"ExcludeClipboardContentFromMonitorProcessing", "CanIncludeInClipboardHistory", "CanUploadToCloudClipboard"} {
		id := winFormat(name)
		if id == 0 {
			return
		}
		if ok, _, _ := clipHas.Call(id); ok != 0 {
			if name == "ExcludeClipboardContentFromMonitorProcessing" {
				return
			}
			flag := winBytes(id, 64)
			if len(flag) < 4 || binary.LittleEndian.Uint32(flag) == 0 {
				return
			}
		}
	}
	if ok, _, _ := clipHas.Call(15); ok != 0 {
		return
	}
	if mask&cs.Text != 0 {
		b := winBytes(13, 2*cs.Limit+2)
		if len(b) >= 2 && len(b)%2 == 0 {
			ev.body = []byte(syscall.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(&b[0])), len(b)/2)))
			ev.format = cs.Text
			return
		}
	}
	if mask&cs.Image != 0 {
		b := winBytes(winFormat("PNG"), cs.Limit)
		if b == nil {
			dib := winBytes(8, 64<<20)
			u := binary.LittleEndian
			if len(dib) < 40 || u.Uint32(dib) != 40 || u.Uint32(dib[16:]) != 0 || u.Uint32(dib[32:]) != 0 {
				return
			}
			if depth := u.Uint16(dib[14:]); depth != 24 && depth != 32 {
				return
			}
			b = append(make([]byte, 14), dib...)
			copy(b, "BM")
			u.PutUint32(b[2:], uint32(len(b)))
			u.PutUint32(b[10:], 54)
		}
		if png, err := files.ClipboardPNG(b, nil); err == nil {
			ev.format, ev.body = cs.Image, png
		}
	}
	return
}
func readClip(ctx context.Context) clipEvent {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	return winRead(3)
}
func watchClip(ctx context.Context, mask byte, send func(clipEvent)) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	class, _ := syscall.UTF16PtrFromString("STATIC")
	hwnd, _, _ := createWindow.Call(0, uintptr(unsafe.Pointer(class)), 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
	if hwnd == 0 {
		return
	}
	defer destroyWindow.Call(hwnd)
	if ok, _, _ := user32.NewProc("AddClipboardFormatListener").Call(hwnd); ok == 0 {
		return
	}
	defer user32.NewProc("RemoveClipboardFormatListener").Call(hwnd)
	const stopMessage = 0x8001
	stop := context.AfterFunc(ctx, func() { user32.NewProc("PostMessageW").Call(hwnd, stopMessage, 0, 0) })
	defer stop()
	ver := winClipVersion()
	send(clipEvent{version: ver, baseline: true})
	get := user32.NewProc("GetMessageW")
	timer := user32.NewProc("SetTimer")
	kill := user32.NewProc("KillTimer")
	for ctx.Err() == nil {
		var m struct {
			hwnd                 uintptr
			id                   uint32
			w, l                 uintptr
			stamp, x, y, private uint32
		}
		result, _, _ := get.Call(uintptr(unsafe.Pointer(&m)), hwnd, 0, 0)
		if int32(result) <= 0 {
			return
		}
		switch m.id {
		case stopMessage:
			return
		case 0x031D:
			ver = winClipVersion()
			send(clipEvent{version: ver})
			if mask != 0 {
				timer.Call(hwnd, 1, 300, 0)
			}
		case 0x0113:
			kill.Call(hwnd, 1)
			if ev := winRead(mask); ev.format != 0 && ev.version == ver {
				send(ev)
			}
		default:
			user32.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&m)))
		}
	}
}
