package core

import (
	"bytes"
	"slices"
)

const (
	mediaCacheBytes   = 16 << 20
	mediaCacheEntries = 1024
)

type mediaKey struct {
	pin, grant, ext string
	tail            bool
	variant         mediaVariant
	version         mediaVersion
}

type cachedMedia struct {
	key    mediaKey
	result mediaResult
}

// Protected by pairs. A hit never replaces opening and rechecking the listed file.
type mediaCache struct {
	entries []cachedMedia
	size    int
}

func (c *mediaCache) get(key mediaKey) (mediaResult, bool) {
	for i, entry := range slices.Backward(c.entries) {
		if entry.key == key {
			copy(c.entries[i:], c.entries[i+1:])
			c.entries[len(c.entries)-1] = entry
			return entry.result, true
		}
	}
	return mediaResult{}, false
}

func (c *mediaCache) put(key mediaKey, result mediaResult) {
	if result.status != mediaOK || len(result.jpeg) == 0 || len(result.jpeg) > key.variant.limit().bytes {
		return
	}
	if _, ok := c.get(key); ok {
		return
	}
	for len(c.entries) >= mediaCacheEntries || c.size+len(result.jpeg) > mediaCacheBytes {
		c.size -= len(c.entries[0].result.jpeg)
		c.entries = slices.Delete(c.entries, 0, 1)
	}
	result.jpeg = bytes.Clone(result.jpeg)
	c.entries = append(c.entries, cachedMedia{key, result})
	c.size += len(result.jpeg)
}

func (c *mediaCache) prune(pin string) {
	c.entries = slices.DeleteFunc(c.entries, func(entry cachedMedia) bool {
		if entry.key.pin != pin {
			return false
		}
		c.size -= len(entry.result.jpeg)
		return true
	})
}
