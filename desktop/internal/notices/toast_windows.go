package notices

import (
	"errors"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	combase      = windows.NewLazySystemDLL("combase.dll")
	roInit       = combase.NewProc("RoInitialize")
	roUninit     = combase.NewProc("RoUninitialize")
	getFactory   = combase.NewProc("RoGetActivationFactory")
	activate     = combase.NewProc("RoActivateInstance")
	createString = combase.NewProc("WindowsCreateString")
	deleteString = combase.NewProc("WindowsDeleteString")
)

// Toast calls remain on one MTA thread. Every returned interface is released
// before RoUninitialize, including on a failed intermediate call.
type toastObject struct{ table *[22]uintptr }

func result(hr uintptr) error {
	if int32(hr) < 0 {
		return syscall.Errno(uint32(hr))
	}
	return nil
}

//go:uintptrescapes
func (o *toastObject) call(slot int, args ...uintptr) error {
	hr, _, _ := syscall.SyscallN(o.table[slot], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return result(hr)
}

func (o *toastObject) release() { o.call(2) }

//go:uintptrescapes
func (o *toastObject) get(slot int, arg uintptr) (*toastObject, error) {
	var out *toastObject
	err := o.call(slot, arg, uintptr(unsafe.Pointer(&out)))
	if err == nil && out == nil {
		err = errors.New("missing WinRT result")
	}
	return out, err
}

func (o *toastObject) query(id string) (*toastObject, error) {
	iid, err := windows.GUIDFromString(id)
	if err != nil {
		return nil, err
	}
	return o.get(0, uintptr(unsafe.Pointer(&iid)))
}

func hstring(value string) (uintptr, error) {
	text, err := windows.UTF16FromString(value)
	if err != nil {
		return 0, err
	}
	var h uintptr
	hr, _, _ := createString.Call(uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)-1), uintptr(unsafe.Pointer(&h)))
	return h, result(hr)
}

func toastClass(name, id string) (*toastObject, error) {
	class, err := hstring(name)
	if err != nil {
		return nil, err
	}
	defer deleteString.Call(class)
	var out *toastObject
	var hr uintptr
	if id == "" {
		hr, _, _ = activate.Call(class, uintptr(unsafe.Pointer(&out)))
	} else {
		iid, err := windows.GUIDFromString(id)
		if err != nil {
			return nil, err
		}
		hr, _, _ = getFactory.Call(class, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&out)))
	}
	if err := result(hr); err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errors.New("missing WinRT class")
	}
	return out, nil
}

func toastStatus(setting uint32) string {
	switch setting {
	case 0:
		return "allowed"
	case 1, 2:
		return "denied"
	case 3, 4:
		return "restricted"
	default:
		return "unknown"
	}
}

func toast(xml string, until int64) (string, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	hr, _, _ := roInit.Call(1)
	if err := result(hr); err != nil {
		return "", err
	}
	defer roUninit.Call()
	manager, err := toastClass("Windows.UI.Notifications.ToastNotificationManager", "{50AC103F-D235-4598-BBEF-98FE4D1A3AD4}")
	if err != nil {
		return "", err
	}
	defer manager.release()
	app, err := hstring(appID)
	if err != nil {
		return "", err
	}
	defer deleteString.Call(app)
	notifier, err := manager.get(7, app) // CreateToastNotifierWithId
	if err != nil {
		return "", err
	}
	defer notifier.release()
	var setting uint32
	if err := notifier.call(8, uintptr(unsafe.Pointer(&setting))); err != nil {
		return "", err
	}
	status := toastStatus(setting)
	if status != "allowed" || xml == "" {
		return status, nil
	}
	msg, err := newToast(xml)
	if err != nil {
		return "", err
	}
	defer msg.release()
	if until != 0 {
		if until <= time.Now().Unix() {
			return status, nil
		}
		if err := msg.expires(until); err != nil {
			return "", err
		}
	}
	return status, notifier.call(6, uintptr(unsafe.Pointer(msg))) // Show
}

func newToast(xml string) (*toastObject, error) {
	obj, err := toastClass("Windows.Data.Xml.Dom.XmlDocument", "")
	if err != nil {
		return nil, err
	}
	defer obj.release()
	loader, err := obj.query("{6CD0E74E-EE65-4489-9EBF-CA43E87BA637}") // IXmlDocumentIO
	if err != nil {
		return nil, err
	}
	defer loader.release()
	text, err := hstring(xml)
	if err != nil {
		return nil, err
	}
	defer deleteString.Call(text)
	if err := loader.call(6, text); err != nil {
		return nil, err
	}
	doc, err := obj.query("{F7F3A506-1E87-42D6-BCFB-B8C809FA5494}")
	if err != nil {
		return nil, err
	}
	defer doc.release()
	factory, err := toastClass("Windows.UI.Notifications.ToastNotification", "{04124B20-82C6-4229-B109-FD9ED4662B53}")
	if err != nil {
		return nil, err
	}
	defer factory.release()
	return factory.get(6, uintptr(unsafe.Pointer(doc)))
}

func (o *toastObject) expires(until int64) error {
	values, err := toastClass("Windows.Foundation.PropertyValue", "{629BDBC8-D932-4FF4-96B9-8D96C5C1E858}")
	if err != nil {
		return err
	}
	defer values.release()
	// WinRT DateTime counts 100 ns intervals since 1601.
	box, err := values.get(21, uintptr((until+11644473600)*10000000))
	if err != nil {
		return err
	}
	defer box.release()
	date, err := box.query("{5541D8A7-497C-5AA4-86FC-7713ADBF2A2C}") // IReference<DateTime>
	if err != nil {
		return err
	}
	defer date.release()
	return o.call(7, uintptr(unsafe.Pointer(date)))
}
