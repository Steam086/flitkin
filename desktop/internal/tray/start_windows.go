package tray

import (
	"context"
	"os/exec"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"

	"flitkin/internal/i18n"
)

var (
	user        = windows.NewLazySystemDLL("user32.dll")
	shell       = windows.NewLazySystemDLL("shell32.dll")
	notify      = shell.NewProc("Shell_NotifyIconW")
	defaultProc = user.NewProc("DefWindowProcW")
	post        = user.NewProc("PostMessageW")
)

func confirmQuit(_ context.Context, dir, _ string) bool {
	locale := i18n.Load(dir)
	text := locale.Text("tray.quitTitle") + "\n\n" + locale.Text("tray.quitDetail")
	const flags = 0x10000 | 0x100 | 0x30 | 1 // Foreground warning, OK/Cancel, default Cancel.
	answer, _, _ := user.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(wide(text))), uintptr(unsafe.Pointer(wide(locale.Text("app.name")))), flags)
	return answer == 1
}

func openDesktop(path, _ string) *exec.Cmd { return exec.Command(path, "--notification") }
func openFolder(path string) *exec.Cmd {
	dir, err := windows.GetWindowsDirectory()
	if err != nil {
		return nil
	}
	return exec.Command(filepath.Join(dir, "explorer.exe"), path)
}

type windowClass struct {
	style                              uint32
	proc                               uintptr
	classExtra, windowExtra            int32
	instance, icon, cursor, background uintptr
	menu, name                         *uint16
}

type message struct {
	window         uintptr
	id             uint32
	wParam, lParam uintptr
	time           uint32
	x, y           int32
	private        uint32
}

type notifyIcon struct {
	size                uint32
	window              uintptr
	id, flags, callback uint32
	icon                uintptr
	tip                 [128]uint16
	state, mask         uint32
	info                [256]uint16
	version             uint32
	title               [64]uint16
	infoFlags           uint32
	guid                windows.GUID
	balloon             uintptr
}

func (data *notifyIcon) updateTip(text string) bool {
	var next [128]uint16
	tip, err := windows.UTF16FromString(text)
	if err != nil || len(tip) > len(next) {
		return false
	}
	copy(next[:], tip)
	if data.tip == next {
		return false
	}
	data.tip = next
	return true
}

func wide(text string) *uint16 {
	p, _ := windows.UTF16PtrFromString(text)
	return p
}

func popup(hwnd uintptr, text labels) int32 {
	menu, _, _ := user.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return 0
	}
	defer user.NewProc("DestroyMenu").Call(menu)
	appendItem := user.NewProc("AppendMenuW")
	appendItem.Call(menu, 1, statusID, uintptr(unsafe.Pointer(wide(text.status)))) // MF_GRAYED
	appendItem.Call(menu, 0x800, 0, 0)                                             // MF_SEPARATOR
	appendItem.Call(menu, 0, openID, uintptr(unsafe.Pointer(wide(text.open))))
	appendItem.Call(menu, 0, inboxID, uintptr(unsafe.Pointer(wide(text.inbox))))
	appendItem.Call(menu, 0x800, 0, 0)
	appendItem.Call(menu, 0, quitID, uintptr(unsafe.Pointer(wide(text.quit))))
	user.NewProc("SetMenuDefaultItem").Call(menu, openID, 0)
	var cursor struct{ x, y int32 }
	user.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&cursor)))
	user.NewProc("SetForegroundWindow").Call(hwnd)
	// TPM_RETURNCMD | TPM_RIGHTBUTTON. WM_NULL lets the next click dismiss the menu.
	id, _, _ := user.NewProc("TrackPopupMenu").Call(menu, 0x102, uintptr(cursor.x), uintptr(cursor.y), 0, hwnd, 0)
	post.Call(hwnd, 0, 0, 0)
	return int32(id)
}

func run(ctx context.Context, dir, desktop string, action func(int32, string)) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	const (
		callback  = 0x8001
		stop      = 0x8002
		wmTimer   = 0x113
		wmLeftUp  = 0x202
		wmRightUp = 0x205
		keySelect = 0x401
	)
	var data notifyIcon
	count, _, _ := shell.NewProc("ExtractIconExW").Call(uintptr(unsafe.Pointer(wide(desktop))), 0, 0, uintptr(unsafe.Pointer(&data.icon)), 1)
	if count != 1 || data.icon == 0 {
		return
	}
	defer user.NewProc("DestroyIcon").Call(data.icon)
	data.size = uint32(unsafe.Sizeof(data))
	data.id, data.flags, data.callback = 1, 7, callback // NIF_MESSAGE | NIF_ICON | NIF_TIP
	add := func() {
		data.updateTip(menuLabels(dir).status)
		ok, _, _ := notify.Call(0, uintptr(unsafe.Pointer(&data)))
		if ok == 0 {
			ok, _, _ = notify.Call(1, uintptr(unsafe.Pointer(&data))) // NIM_MODIFY if the icon survived.
		}
		if ok == 0 {
			user.NewProc("SetTimer").Call(data.window, 1, 5000, 0)
		} else {
			user.NewProc("KillTimer").Call(data.window, 1)
		}
	}
	refresh := func() labels {
		text := menuLabels(dir)
		if data.updateTip(text.status) {
			if ok, _, _ := notify.Call(1, uintptr(unsafe.Pointer(&data))); ok == 0 {
				add()
			}
		}
		return text
	}
	recreated, _, _ := user.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(wide("TaskbarCreated"))))
	instance, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW").Call(0)
	class := windowClass{name: wide("FlitKin.Tray"), instance: instance}
	class.proc = windows.NewCallback(func(hwnd, msg, w, l uintptr) uintptr {
		switch msg {
		case callback:
			switch l {
			case wmLeftUp, keySelect:
				action(openID, "")
			case wmRightUp:
				action(popup(hwnd, refresh()), "")
			}
		case stop:
			user.NewProc("EndMenu").Call()
			user.NewProc("PostQuitMessage").Call(0)
		case wmTimer, recreated:
			if msg == wmTimer && w == 2 && data.window != 0 {
				refresh()
			} else if msg != 0 && data.window != 0 {
				add()
			}
		default:
			returnValue, _, _ := defaultProc.Call(hwnd, msg, w, l)
			return returnValue
		}
		return 0
	})
	atom, _, _ := user.NewProc("RegisterClassW").Call(uintptr(unsafe.Pointer(&class)))
	if atom == 0 {
		return
	}
	defer user.NewProc("UnregisterClassW").Call(atom, instance)
	// A message-only window would miss Explorer's TaskbarCreated broadcast.
	data.window, _, _ = user.NewProc("CreateWindowExW").Call(0, atom, 0, 0, 0, 0, 0, 0, 0, 0, instance, 0)
	if data.window == 0 {
		return
	}
	defer user.NewProc("DestroyWindow").Call(data.window)
	add()
	user.NewProc("SetTimer").Call(data.window, 2, uintptr(labelRefresh.Milliseconds()), 0)
	defer user.NewProc("KillTimer").Call(data.window, 2)
	defer notify.Call(2, uintptr(unsafe.Pointer(&data))) // NIM_DELETE
	defer context.AfterFunc(ctx, func() { post.Call(data.window, stop, 0, 0) })()
	get, dispatch := user.NewProc("GetMessageW"), user.NewProc("DispatchMessageW")
	var msg message
	for {
		ok, _, _ := get.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ok) <= 0 {
			return
		}
		dispatch.Call(uintptr(unsafe.Pointer(&msg)))
	}
}
