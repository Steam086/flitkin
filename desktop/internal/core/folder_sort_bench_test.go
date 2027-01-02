package core

import (
	"fmt"
	"runtime"
	"testing"
)

// Both engines borrow the same immutable rows; no filesystem calls are timed.
func BenchmarkFolderSort(b *testing.B) {
	for _, n := range []int{128, 1000, 5000, 10000, 100000} {
		for _, kind := range []string{"mixed", "items", "numbers", "long"} {
			b.Run(fmt.Sprintf("%d/%s", n, kind), func(b *testing.B) {
				data := sortFixture(n, kind)
				b.Run("Original", func(b *testing.B) { benchmarkFolderOrder(b, data, true) })
				b.Run("Go", func(b *testing.B) { benchmarkFolderOrder(b, data, false) })
			})
		}
	}
}

func benchmarkFolderOrder(b *testing.B, data *directoryData, original bool) {
	build := sortFixtureIndex
	if original {
		build = originalIndex
	}
	b.Run("Index", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			runtime.KeepAlive(build(data))
		}
	})
	for _, op := range []struct {
		name  string
		order listOrder
	}{{"Name", 0}, {"Size", 1}, {"Time", 2}, {"Hit", 0}} {
		b.Run(op.name, func(b *testing.B) {
			idx := build(data)
			var scan scanRequest
			sort := func(o listOrder) {
				if original {
					idx.orders[o] = originalOrder(idx, o)
				} else {
					idx.sorted(o, &scan)
				}
			}
			sort(0)
			b.ReportAllocs()
			if op.name == "Hit" {
				for b.Loop() {
					idx.sorted(0, &scan)
				}
				return
			}
			for b.Loop() {
				delete(idx.orders, op.order)
				sort(op.order)
			}
		})
	}
}
