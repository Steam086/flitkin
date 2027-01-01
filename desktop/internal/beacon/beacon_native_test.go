//go:build linux || windows

package beacon

import (
	"bytes"
	"time"

	"flitkin/internal/api"
)

const (
	testService = "b57da0f7-42bb-46f7-8f79-111111111111"
	testField   = "b57da0f7-42bb-46f7-8f79-222222222222"
	testReply   = "b57da0f7-42bb-46f7-8f79-333333333333"
)

func testBeacon() api.Nearby {
	return api.Nearby{
		Service: testService, Until: time.Now().Add(15 * time.Second),
		Records: map[string][]byte{testField: bytes.Repeat([]byte{7}, 151)},
		ReplyID: testReply, Reply: func([]byte) {},
	}
}
