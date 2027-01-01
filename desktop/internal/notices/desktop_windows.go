package notices

import (
	"html"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	appID   = "FlitKin.Desktop"
	sender  = `Software\Classes\AppUserModelId\` + appID
	scheme  = `Software\Classes\flitkin-notice`
	command = `shell\open\command`
)

func activationCommand(exe string) string {
	// Never pass a URL, file name or other caller input to the executable.
	return `"` + exe + `" --notification`
}

func ownedKey(root registry.Key, path string) (registry.Key, error) {
	k, existing, err := registry.CreateKey(root, path, registry.READ|registry.WRITE)
	if err != nil {
		return 0, err
	}
	if existing {
		owner, _, readErr := k.GetStringValue("FlitKinOwner")
		if readErr != nil || owner != appID {
			k.Close()
			return 0, os.ErrExist
		}
	} else if err := k.SetStringValue("FlitKinOwner", appID); err != nil {
		k.Close()
		return 0, err
	}
	return k, nil
}

func register(root registry.Key, exe string) error {
	if !filepath.IsAbs(exe) || strings.ContainsAny(exe, `%"`) {
		return os.ErrInvalid
	}
	app, err := ownedKey(root, sender)
	if err != nil {
		return err
	}
	defer app.Close()
	proto, err := ownedKey(root, scheme)
	if err != nil {
		return err
	}
	defer proto.Close()
	if err := app.SetStringValue("DisplayName", "FlitKin"); err != nil {
		return err
	}
	if err := proto.SetStringValue("", "URL:FlitKin Notifications"); err != nil {
		return err
	}
	if err := proto.SetStringValue("URL Protocol", ""); err != nil {
		return err
	}
	cmd, _, err := registry.CreateKey(proto, command, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer cmd.Close()
	return cmd.SetStringValue("", activationCommand(exe))
}

func registered(root registry.Key, exe string) bool {
	for _, key := range []string{sender, scheme} {
		k, err := registry.OpenKey(root, key, registry.QUERY_VALUE)
		if err != nil {
			return false
		}
		owner, _, err := k.GetStringValue("FlitKinOwner")
		k.Close()
		if err != nil || owner != appID {
			return false
		}
	}
	cmd, err := registry.OpenKey(root, scheme+`\`+command, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer cmd.Close()
	target, _, err := cmd.GetStringValue("")
	return err == nil && strings.EqualFold(target, activationCommand(exe))
}

func toastXML(title, body string) string {
	return `<toast activationType="protocol" launch="flitkin-notice:open"><visual><binding template="ToastGeneric"><text>` + html.EscapeString(title) + `</text><text>` + html.EscapeString(body) + `</text></binding></visual></toast>`
}

func Permission(enable bool) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if !registered(registry.CURRENT_USER, exe) {
		if !enable {
			return "pending", nil
		}
		if err := register(registry.CURRENT_USER, exe); err != nil {
			return "", err
		}
	}
	return toast("", 0)
}

func Send(exe, title, body string, until int64) error {
	if !registered(registry.CURRENT_USER, exe) {
		return os.ErrNotExist
	}
	status, err := toast(toastXML(title, body), until)
	if err == nil && status != "allowed" {
		return os.ErrPermission
	}
	return err
}

func desktopWindow(hwnd windows.HWND, exe string) bool {
	var pid uint32
	if _, err := windows.GetWindowThreadProcessId(hwnd, &pid); err != nil {
		return false
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(process)
	var path [32768]uint16
	size := uint32(len(path))
	return windows.QueryFullProcessImageName(process, 0, &path[0], &size) == nil && strings.EqualFold(windows.UTF16ToString(path[:size]), exe)
}

func Foreground(exe string) bool { return desktopWindow(windows.GetForegroundWindow(), exe) }

func FocusDesktop() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	var target windows.HWND
	callback := windows.NewCallback(func(hwnd windows.HWND, _ uintptr) uintptr {
		if windows.IsWindowVisible(hwnd) && desktopWindow(hwnd, exe) {
			target = hwnd
			return 0
		}
		return 1
	})
	windows.EnumWindows(callback, nil)
	if target == 0 {
		return false
	}
	user := windows.NewLazySystemDLL("user32.dll")
	if minimized, _, _ := user.NewProc("IsIconic").Call(uintptr(target)); minimized != 0 {
		user.NewProc("ShowWindowAsync").Call(uintptr(target), windows.SW_RESTORE)
	}
	user.NewProc("SetForegroundWindow").Call(uintptr(target))
	return true
}
