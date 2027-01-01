package gui

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestSendProgress(t *testing.T) {
	now := time.Now()
	var p sendProgress
	if p.label() != "正在准备文件…" || p.fraction() != 0 {
		t.Fatal(p)
	}
	p.meter.sampled = now
	if p.label() != "等待对方确认" || p.fraction() != 1 {
		t.Fatal("empty file", p)
	}
	p.sent, p.total = 1500000, 3000000
	p.meter.sample(now.Add(100*time.Millisecond), p.sent)
	if p.label() != "50%" || p.fraction() != .5 {
		t.Fatal(p.label())
	}
	p.meter.sample(now.Add(1500*time.Millisecond), p.sent)
	if p.label() != "50%  ·  1 MB/s" {
		t.Fatal(p.label())
	}
	p.meter.sample(now.Add(2500*time.Millisecond), p.sent)
	if p.label() != "50%  ·  0 B/s" {
		t.Fatal(p.label())
	}
	p.sent = p.total - 1
	p.meter.sample(now.Add(4500*time.Millisecond), p.sent)
	if p.label() != "99%  ·  750 KB/s" {
		t.Fatal(p.label())
	}
	p.sent++
	if p.label() != "等待对方确认" {
		t.Fatal(p.label())
	}
}

func TestSendSpeedOnBothPages(t *testing.T) {
	s, v := dropPanel(t)
	s.sending = func() {}
	s.active = &transfer{Direction: sent, Name: "演示.mov", Peer: strings.Repeat("测试手机", 30)}
	s.upload = sendProgress{sent: 999999, total: 1000000, meter: speedMeter{sampled: time.Now(), speed: 999900000, ready: true}}
	v.Frame()
	for _, page := range []string{"设备", "传输记录"} {
		must(t, v.Click(page))
		r, ok := v.Find("99%  ·  999.9 MB/s")
		stop, found := v.Find("停止发送")
		if !ok || !found || r.W < 90 || r.X < 0 || r.X+r.W > 420 || r.Y+r.H > 560 || (page == "传输记录" && r.X+r.W > stop.X) {
			t.Fatal(page, r, stop, v.Texts())
		}
	}
}

func TestAverageSpeedInHistory(t *testing.T) {
	s, v := dropPanel(t)
	r := transfer{Direction: sent, Path: "demo.zip", Peer: "手机"}
	r.Status, r.Size, r.ElapsedMillis = confirmed, 64<<30, 2000
	if r.averageSpeed() != 32<<30 {
		t.Fatal(r)
	}
	for _, ms := range []int64{0, 999} {
		short := r
		short.ElapsedMillis = ms
		if short.averageSpeed() != 0 {
			t.Fatal(short)
		}
	}
	r.Status = uncertain
	if r.averageSpeed() != 0 {
		t.Fatal(r)
	}
	r.Direction, r.Status = received, confirmed
	r.Size, r.ElapsedMillis = 1500000, 1500
	s.addRecord(r)
	must(t, v.Click("传输记录"))
	if !v.HasText("平均速率 1 MB/s") {
		t.Fatal(v.Texts())
	}
}

func TestVeryLargeProgressNeverWraps(t *testing.T) {
	r := transfer{Status: confirmed, Size: math.MaxInt64, ElapsedMillis: 2000}
	if r.averageSpeed() != math.MaxInt64/2 {
		t.Fatal("rate overflow")
	}
	p := sendProgress{sent: math.MaxInt64 - 1, total: math.MaxInt64, meter: speedMeter{sampled: time.Now()}}
	if p.label() != "99%" {
		t.Fatal(p.label())
	}
	p.total = 0
	if p.label() == "" {
		t.Fatal("missing fallback for incomplete state")
	}
}
