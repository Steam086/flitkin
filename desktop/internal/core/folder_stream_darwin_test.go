package core

import (
	"net"
	"syscall"
	"testing"
)

func BenchmarkStreamSocketQueues(b *testing.B) {
	queued := func(c *net.TCPConn, option int) int {
		raw, err := c.SyscallConn()
		if err != nil {
			b.Fatal(err)
		}
		var n int
		var getErr error
		err = raw.Control(func(fd uintptr) {
			n, getErr = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, option)
		})
		if err != nil {
			b.Fatal(err)
		}
		if getErr != nil {
			b.Fatal(getErr)
		}
		return n
	}
	var sent, received int64
	var peakSent, peakReceived int
	benchmarkStreamTLS(b, streamBlock, true, func(client, server *net.TCPConn) {
		s, r := queued(server, syscall.SO_NWRITE), queued(client, syscall.SO_NREAD)
		sent += int64(s)
		received += int64(r)
		peakSent, peakReceived = max(s, peakSent), max(r, peakReceived)
	})
	b.ReportMetric(float64(sent)/float64(b.N), "send-B/sample")
	b.ReportMetric(float64(received)/float64(b.N), "recv-B/sample")
	b.ReportMetric(float64(peakSent), "max-send-B")
	b.ReportMetric(float64(peakReceived), "max-recv-B")
}
