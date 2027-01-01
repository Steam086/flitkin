package beacon

import (
	"context"
	"sync"
	"time"
	"unsafe"

	"flitkin/internal/api"
	"golang.org/x/sys/windows"
)

const (
	addWriteRequested        = 20
	removeWriteRequested     = 21
	getDeferral              = 7
	getRequestAsync          = 8
	requestValue             = 6
	requestOffset            = 7
	requestOption            = 8
	respond                  = 12
	respondWithProtocolError = 13
)

var (
	iidBufferAccess = guid("905a0fef-bc53-11df-8c49-001e4fc686da")
	// TypedEventHandler<GattLocalCharacteristic, GattWriteRequestedEventArgs>
	iidWriteHandler = guid("ed61a2fb-7d2a-5ba3-8ebf-8ad878e539a9")
	writeHandlers   sync.Map

	// Windows callbacks live for the process. Route events by the sender's COM identity.
	writeDelegate = eventDelegate(iidWriteHandler, windows.NewCallback(onWrite))
)

type writeSink struct {
	ctx     context.Context
	replies chan<- []byte
}

func listenWrites(ctx context.Context, field *object, replies chan<- []byte) (func(), error) {
	identity, err := field.query(&iidUnknown)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	writeHandlers.Store(identity, writeSink{ctx, replies})
	clearHandler := func() {
		cancel()
		writeHandlers.Delete(identity)
		identity.release()
	}
	var token int64
	if err := field.call(addWriteRequested, uintptr(unsafe.Pointer(&writeDelegate)), uintptr(unsafe.Pointer(&token))); err != nil {
		clearHandler()
		return nil, err
	}
	return func() {
		clearHandler()
		field.call(removeWriteRequested, uintptr(token))
	}, nil
}

func onWrite(_ uintptr, sender, args *object) uintptr {
	identity, err := sender.query(&iidUnknown)
	if err != nil {
		return 0
	}
	defer identity.release()
	target, ok := writeHandlers.Load(identity)
	if !ok {
		return 0
	}
	sink := target.(writeSink)
	ctx, cancel := context.WithTimeout(sink.ctx, time.Second)
	defer cancel()
	if ctx.Err() != nil {
		return 0
	}
	deferral, err := args.get(getDeferral)
	if err != nil {
		return 0
	}
	defer deferral.release()
	defer deferral.call(6) // Complete even when the client disconnects.
	op, err := args.get(getRequestAsync)
	if err != nil {
		return 0
	}
	defer op.release()
	req, err := op.await(ctx)
	if err != nil {
		return 0
	}
	defer req.release()
	if option, err := req.value(requestOption); err != nil || option != 0 {
		return 0
	}
	if offset, err := req.value(requestOffset); err != nil || offset != 0 {
		req.call(respondWithProtocolError, 0x07) // Invalid Offset
		return 0
	}
	data, err := readReply(req)
	if err != nil {
		req.call(respondWithProtocolError, 0x0d) // Invalid Attribute Value Length
		return 0
	}
	if ctx.Err() == nil {
		select {
		case sink.replies <- data:
			req.call(respond)
			return 0
		default:
		}
	}
	req.call(respondWithProtocolError, 0x11) // Insufficient Resources
	return 0
}

func readReply(req *object) ([]byte, error) {
	value, err := req.get(requestValue)
	if err != nil {
		return nil, err
	}
	defer value.release()
	return bufferBytes(value, api.NearbyReplySize, api.NearbyReplySize)
}

func bufferBytes(value *object, minSize, maxSize uint32) ([]byte, error) {
	length, err := value.value(7) // IBuffer.Length
	if err != nil || length < minSize || length > maxSize {
		return nil, errUnavailable
	}
	access, err := value.query(&iidBufferAccess)
	if err != nil {
		return nil, err
	}
	defer access.release()
	var data *byte
	if err := access.call(3, uintptr(unsafe.Pointer(&data))); err != nil {
		return nil, err
	}
	if data == nil {
		return nil, errUnavailable
	}
	return append([]byte(nil), unsafe.Slice(data, length)...), nil
}
