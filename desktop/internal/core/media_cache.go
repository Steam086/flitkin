package core

import (
	"bytes"
	"container/list"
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
	entries map[mediaKey]*list.Element
	recency list.List
	size    int
}

func (c *mediaCache) get(key mediaKey) (mediaResult, bool) {
	if e := c.entries[key]; e != nil {
		c.recency.MoveToBack(e)
		return e.Value.(cachedMedia).result, true
	}
	return mediaResult{}, false
}

func (c *mediaCache) remove(e *list.Element) {
	entry := c.recency.Remove(e).(cachedMedia)
	c.size -= len(entry.result.jpeg)
	delete(c.entries, entry.key)
}

func (c *mediaCache) put(key mediaKey, result mediaResult) {
	if result.status != mediaOK || len(result.jpeg) == 0 || len(result.jpeg) > key.variant.limit().bytes {
		return
	}
	if _, ok := c.get(key); ok {
		return
	}
	for len(c.entries) >= mediaCacheEntries || c.size+len(result.jpeg) > mediaCacheBytes {
		c.remove(c.recency.Front())
	}
	if c.entries == nil {
		c.entries = make(map[mediaKey]*list.Element)
	}
	result.jpeg = bytes.Clone(result.jpeg)
	c.entries[key] = c.recency.PushBack(cachedMedia{key, result})
	c.size += len(result.jpeg)
}

func (c *mediaCache) prune(pin string) {
	for key, e := range c.entries {
		if key.pin == pin {
			c.remove(e)
		}
	}
}
