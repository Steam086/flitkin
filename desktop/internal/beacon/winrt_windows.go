package beacon

import (
	"context"
	"errors"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	combase        = windows.NewLazySystemDLL("combase.dll")
	roInitialize   = combase.NewProc("RoInitialize")
	roUninitialize = combase.NewProc("RoUninitialize")
	roGetFactory   = combase.NewProc("RoGetActivationFactory")
	roActivate     = combase.NewProc("RoActivateInstance")
	createString   = combase.NewProc("WindowsCreateString")
	deleteString   = combase.NewProc("WindowsDeleteString")

	iidUnknown     = guid("00000000-0000-0000-c000-000000000046")
	iidAgile       = guid("94ea2b94-e9cc-49e0-c0ff-ee64ca8f5b90")
	iidAsyncInfo   = guid("00000036-0000-0000-c000-000000000046")
	errUnavailable = errors.New("Windows Bluetooth unavailable")
)

func guid(s string) windows.GUID {
	id, err := windows.GUIDFromString("{" + s + "}")
	if err != nil {
		panic(err)
	}
	return id
}

func hresult(hr uintptr) error {
	if int32(hr) < 0 {
		return syscall.Errno(uint32(hr))
	}
	return nil
}

// Slots 0–2 are IUnknown, 3–5 are IInspectable. WinRT methods start at 6.
type object struct{ vtable *[23]uintptr }

type delegate struct{ table *[4]uintptr }

func eventDelegate(handler windows.GUID, invoke uintptr) delegate {
	return delegate{&[4]uintptr{
		windows.NewCallback(func(self unsafe.Pointer, iid *windows.GUID, out *unsafe.Pointer) uintptr {
			switch *iid {
			case iidUnknown, iidAgile, handler:
				*out = self
				return 0
			default:
				*out = nil
				return uintptr(windows.E_NOINTERFACE)
			}
		}),
		windows.NewCallback(func(uintptr) uintptr { return 2 }),
		windows.NewCallback(func(uintptr) uintptr { return 1 }),
		invoke,
	}}
}

//go:uintptrescapes
func (o *object) call(slot int, args ...uintptr) error {
	hr, _, _ := syscall.SyscallN(o.vtable[slot], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return hresult(hr)
}

func (o *object) release() { o.call(2) }

func (o *object) value(slot int) (uint32, error) {
	var v uint32
	err := o.call(slot, uintptr(unsafe.Pointer(&v)))
	return v, err
}

//go:uintptrescapes
func (o *object) get(slot int, args ...uintptr) (*object, error) {
	var out *object
	var pin runtime.Pinner
	pin.Pin(&out)
	defer pin.Unpin()
	if err := o.call(slot, append(args, uintptr(unsafe.Pointer(&out)))...); err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errUnavailable
	}
	return out, nil
}

func (o *object) query(iid *windows.GUID) (*object, error) {
	return o.get(0, uintptr(unsafe.Pointer(iid)))
}

var activate = activateClass

func activateClass(class string, iid *windows.GUID, factory bool) (*object, error) {
	name, err := windows.UTF16FromString(class)
	if err != nil {
		return nil, err
	}
	var s uintptr
	hr, _, _ := createString.Call(uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)-1), uintptr(unsafe.Pointer(&s)))
	if err := hresult(hr); err != nil {
		return nil, err
	}
	defer deleteString.Call(s)
	var out *object
	if factory {
		hr, _, _ = roGetFactory.Call(s, uintptr(unsafe.Pointer(iid)), uintptr(unsafe.Pointer(&out)))
	} else {
		hr, _, _ = roActivate.Call(s, uintptr(unsafe.Pointer(&out)))
	}
	if err := hresult(hr); err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errUnavailable
	}
	if factory {
		return out, nil
	}
	defer out.release()
	return out.query(iid)
}

func (o *object) create(ctx context.Context, slot int, uuid string, params *object) (*object, error) {
	id, err := windows.GUIDFromString("{" + uuid + "}")
	if err != nil {
		return nil, err
	}
	return o.withUUID(ctx, slot, id, uintptr(unsafe.Pointer(params)))
}

//go:uintptrescapes
func (o *object) withUUID(ctx context.Context, slot int, id windows.GUID, extra uintptr) (*object, error) {
	// A GUID passed by value is indirect on x64 and occupies two registers on ARM64.
	var op *object
	var err error
	if runtime.GOARCH == "arm64" {
		words := *(*[2]uintptr)(unsafe.Pointer(&id))
		if extra == 0 {
			op, err = o.get(slot, words[0], words[1])
		} else {
			op, err = o.get(slot, words[0], words[1], extra)
		}
	} else if extra == 0 {
		op, err = o.get(slot, uintptr(unsafe.Pointer(&id)))
	} else {
		op, err = o.get(slot, uintptr(unsafe.Pointer(&id)), extra)
	}
	if err != nil {
		return nil, err
	}
	defer op.release()
	return op.await(ctx)
}

func (o *object) await(ctx context.Context) (*object, error) {
	info, err := o.query(&iidAsyncInfo)
	if err != nil {
		return nil, err
	}
	defer info.release()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		status, err := info.value(7)
		if err != nil {
			return nil, err
		}
		if status != 0 {
			defer info.call(10) // IAsyncInfo.Close
			return o.get(8)     // IAsyncOperation.GetResults also reports failures.
		}
		select {
		case <-ctx.Done():
			info.call(9) // IAsyncInfo.Cancel
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}
