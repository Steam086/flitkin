package gui

import (
	"errors"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
)

func saveSendFrame(t *testing.T, v *ui.Tester, name string) {
	t.Helper()
	if dir := os.Getenv("FLITKIN_SEND_SHOTS"); dir != "" {
		must(t, os.MkdirAll(dir, 0755))
		f, err := os.Create(filepath.Join(dir, name+".png"))
		must(t, err)
		must(t, png.Encode(f, v.Image()))
		must(t, f.Close())
	}
}

type fileFlowService struct {
	*fakeService
	submits int
	err     error
}

func (d *fileFlowService) Submit(string, []api.File, bool) (string, error) {
	d.submits++
	return "batch", d.err
}

func sendActionPixels(r ui.Rect) image.Rectangle {
	round := func(x float32) int { return int(math.Round(float64(x))) }
	return image.Rect(round(r.X), round(r.Y), round(r.X+r.W), round(r.Y+r.H))
}

func TestFileSendFlow(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width, height int
		dark          bool
	}{
		{"desktop", windowWidth, windowHeight, false},
		{"narrow", 420, 560, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, v := dropPanel(t)
			s.list[0].Name, s.list[0].Pin = "Pixel 9 Pro", "73ca9b824e51"
			s.list[1].Name, s.list[1].Pin, s.list[1].Manual = "MacBook Air", "e10f46a5083d", true
			p := s.list[0]
			snap := api.Snapshot{Devices: s.list, States: map[string]api.Presence{
				p.Pin: {Online: true, Text: "fk:status.onlineLan"}, s.list[1].Pin: {Online: true, Text: "在线"},
			}}
			s.applySnapshot(snap)
			s.prefs.ReducedMotion = tc.dark
			v.SetDark(tc.dark)
			v.SetSize(tc.width, tc.height)
			var paths []string
			var results []api.Transfer
			for i, name := range []string{"海边日落.mov", "旅行手记.pdf", "封面照片.jpg"} {
				path := filepath.Join(t.TempDir(), name)
				size := []int64{128000000, 2400000, 5600000}[i]
				must(t, os.WriteFile(path, nil, 0600))
				must(t, os.Truncate(path, size))
				paths = append(paths, path)
				results = append(results, api.Transfer{Pin: p.Pin, Name: name, Path: path, Size: size, Direction: api.Sent, Status: api.Confirmed, Route: "fk:route.lan"})
			}
			s.openDialog = func(mygo.OpenDialogOptions) ([]string, error) { return paths, nil }
			must(t, v.Click("选择文件"))
			v.Move(1, 1)
			v.Advance(400 * time.Millisecond)
			saveSendFrame(t, v, tc.name+"-1-selected")

			bounds := func(label string) ui.Rect {
				t.Helper()
				r, ok := v.Find(label)
				if !ok || r.W <= 0 || r.H <= 0 || r.X+r.W > float32(tc.width) || r.Y+r.H > float32(tc.height) {
					t.Fatalf("missing or clipped %s: %+v %v", label, r, v.Texts())
				}
				return r
			}
			before := cloneRGBA(v.Image())
			send, first := bounds("发送 3 个文件"), bounds(results[0].Name)
			if folder := bounds("添加文件夹"); folder.X+folder.W+spaceS > send.X {
				t.Fatal("file picker overlaps send action", folder, send)
			}
			siblings := map[string]ui.Rect{}
			for _, label := range []string{"文本与截图", "发送文本", "粘贴", "连接方式", "MacBook Air"} {
				siblings[label] = bounds(label)
			}
			check := func(action string) {
				t.Helper()
				if r := bounds(action); sendActionPixels(r) != sendActionPixels(send) {
					t.Fatalf("action moved: %s %+v -> %+v", action, send, r)
				}
				for label, r := range siblings {
					if got := bounds(label); got != r {
						t.Fatalf("%s moved: %+v -> %+v", label, r, got)
					}
					assertRectPixelsEqual(t, label, before, v.Image(), r)
				}
			}
			d := &fileFlowService{fakeService: s.d.(*fakeService)}
			var tasks queuedAsyncTasks
			s.d, s.taskRunner = d, tasks.runner
			gen := s.deviceGen.Load()
			must(t, v.Click("发送 3 个文件"))
			check("发送 3 个文件")
			v.Advance(16 * time.Millisecond)
			v.ClickAt(send.X+5, send.Y+5)
			if len(tasks.jobs) != 1 || s.sending == nil || v.HasText("停止发送") {
				t.Fatal("repeated or flashing submit", v.Texts())
			}
			for _, label := range []string{"附近设备", "添加文件", "清空"} {
				assertRectPixelsEqual(t, label, before, v.Image(), bounds(label))
			}
			s.applySnapshot(snap)
			v.Frame()
			check("发送 3 个文件")
			tasks.flushOne()
			v.Move(1, 1)
			v.Frame()
			v.Advance(16 * time.Millisecond)
			check("发送 3 个文件")
			v.Advance(150 * time.Millisecond)
			check("停止发送")
			tasks.flushOne()
			if d.submits != 1 || len(tasks.jobs) != 1 {
				t.Fatal("missing transfer observer")
			}
			job := api.Job{Target: p, Count: 3, Active: &results[0], Started: true, Sent: 80640000, Total: results[0].Size}
			s.updateSend(job, "")
			s.upload.meter.ready, s.upload.meter.speed = true, 32400000
			v.Frame()
			v.Advance(400 * time.Millisecond)
			check("停止发送")
			if !v.HasText("63%  ·  32.4 MB/s") || bounds(results[0].Name) != first {
				t.Fatal("missing progress or shifted file", v.Texts())
			}
			saveSendFrame(t, v, tc.name+"-2-sending")

			s.pendingResult(s.selectedDraft(), transfer(results[0]))
			job.Index, job.Active, job.Sent, job.Total = 1, &results[1], 1000000, results[1].Size
			s.updateSend(job, results[0].Name)
			snap.Running = "batch"
			s.applyPolledSnapshot(snap, gen)
			v.Frame()
			check("停止发送")
			if len(s.staged(p.Pin)) != 2 || !v.HasText("共 136 MB") || !v.HasText(results[1].Name) {
				t.Fatal("partial receipt shifted the batch", v.Texts())
			}
			d.job = api.Job{Target: p, Count: 3, Done: true, Results: results[1:]}
			tasks.flushOne()
			v.Frame()
			v.Advance(16 * time.Millisecond)
			check("完成")
			s.applyPolledSnapshot(snap, gen)
			v.Frame()
			v.Advance(400 * time.Millisecond)
			check("完成")
			if s.sending != nil || len(tasks.jobs) != 0 || s.hasPending(0) || !v.HasText("对方已接收") || v.HasText("移除") || v.HasText("停止发送") {
				t.Fatal("receipt became actionable or stale job reattached", v.Texts())
			}
			if tc.width >= splitAt && bounds(results[0].Name) != first {
				t.Fatal("confirmed rows moved")
			}
			saveSendFrame(t, v, tc.name+"-3-done")
			must(t, v.Click("完成"))
			if s.fileBatch != nil || v.HasText(results[0].Name) || !v.HasText("选择文件") {
				t.Fatal("receipt wasn't dismissed", v.Texts())
			}
		})
	}
}

func TestFastFileReceiptIsNotADraft(t *testing.T) {
	s, v := dropPanel(t)
	v.SetSize(windowWidth, windowHeight)
	files := testShareFiles(t, "sent.txt", "next.txt")
	s.stageDrop([]string{files[0].path}, 0, false)
	v.Frame()
	v.Advance(400 * time.Millisecond)
	var tasks queuedAsyncTasks
	s.taskRunner = tasks.runner
	s.d = draftService{Service: s.d, submit: func(_ string, batch []api.File, _ bool) {
		if len(batch) != 1 || batch[0].Path != files[0].path {
			t.Fatal("wrong submission", batch)
		}
	}}
	must(t, v.Click("发送 1 个文件"))
	for tasks.flushOne() {
		v.Frame()
		v.Advance(16 * time.Millisecond)
		if v.HasText("停止发送") || v.HasText("正在准备文件") {
			t.Fatal("flashed a progress frame during a fast send", v.Texts())
		}
	}
	if s.queuedPath(files[0].path) || !v.HasText("sent.txt") || !v.HasText("对方已接收") {
		t.Fatal("expected a read-only receipt", v.Texts())
	}
	s.openDialog = func(mygo.OpenDialogOptions) ([]string, error) { return []string{files[1].path}, nil }
	must(t, v.Click("选择文件"))
	for tasks.flushOne() {
		v.Frame()
	}
	if s.fileBatch != nil || v.HasText("sent.txt") || !v.HasText("next.txt") || !v.HasText("发送 1 个文件") {
		t.Fatal("the receipt leaked into the next draft", v.Texts())
	}
}

func TestFileSendRollback(t *testing.T) {
	for _, phase := range []string{"cancel check", "submit failure", "partial failure"} {
		t.Run(phase, func(t *testing.T) {
			s, v := dropPanel(t)
			v.SetSize(windowWidth, windowHeight)
			files := testShareFiles(t, "one.txt", "two.txt")
			s.stageDrop([]string{files[0].path, files[1].path}, 0, false)
			s.selectedComposer().text = "独立草稿"
			v.Frame()
			v.Advance(400 * time.Millisecond)
			before := cloneRGBA(v.Image())
			paste, _ := v.Find("粘贴")
			var tasks queuedAsyncTasks
			d := &fileFlowService{fakeService: s.d.(*fakeService)}
			s.d, s.taskRunner = d, tasks.runner
			must(t, v.Click("发送 2 个文件"))
			v.Advance(16 * time.Millisecond)
			assertRectPixelsEqual(t, "粘贴", before, v.Image(), paste)
			v.Advance(150 * time.Millisecond)
			if b, ok := v.AccessByRole(ui.RoleButton, "发送为 TXT"); !ok || !b.Disabled {
				t.Fatal("concurrent send enabled", b)
			}
			v.SetClipboard("补充")
			must(t, v.Click("粘贴"))
			want, hint := 2, "已停止"
			switch phase {
			case "cancel check":
				must(t, v.Click("停止发送"))
			case "submit failure":
				hint = "提交失败"
				d.err = errors.New(hint)
			case "partial failure":
				want, hint = 1, "连接中断"
				d.job = api.Job{Done: true, Count: 2, Error: hint, Results: []api.Transfer{{Status: api.Confirmed}, {Status: api.Failed}}}
			}
			for tasks.flushOne() {
				v.Frame()
				v.Advance(16 * time.Millisecond)
			}
			v.Move(1, 1)
			v.Advance(400 * time.Millisecond)
			if s.fileBatch != nil || s.sending != nil || !v.HasText(hint) || v.HasText("对方已接收") || len(s.selectedDraft().files) != want || !v.HasText("two.txt") || (want == 1 && v.HasText("one.txt")) {
				t.Fatal("bad rollback", v.Texts())
			}
			if want == 1 && !v.HasText("已确认 1/2") {
				t.Fatal("partial failure did not report confirmed deliveries", v.Texts())
			}
			if phase == "cancel check" && d.submits != 0 {
				t.Fatal("cancelled validation still submitted")
			}
			if b, ok := v.AccessByRole(ui.RoleButton, "发送为 TXT"); !ok || b.Disabled || !v.HasText("6 字") {
				t.Fatal("lost concurrent edit or still locked", v.Texts())
			}
			assertRectPixelsEqual(t, "粘贴", before, v.Image(), paste)
		})
	}
}
