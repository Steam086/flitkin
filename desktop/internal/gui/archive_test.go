package gui

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

func ignoreProgress(fileops.PackProgress) {}

func TestAppendFromPicker(t *testing.T) {
	for _, width := range []int{420, splitAt, windowWidth} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			s, v := dropPanel(t)
			v.SetSize(width, 560)
			if v.HasText("添加文件") {
				t.Fatal("empty queue offered append")
			}
			files := testShareFiles(t, "first.txt", "second.txt", "third.txt")
			s.selected, s.picked = 1, true
			s.stageDrop([]string{files[0].path}, -1, false)
			v.Frame()
			var paths []string
			calls := 0
			s.openDialog = func(opts mygo.OpenDialogOptions) ([]string, error) {
				if !opts.Multiple || opts.Directory {
					t.Fatal("append should accept multiple ordinary files")
				}
				calls++
				return paths, nil
			}
			must(t, v.Click("添加文件"))
			if calls != 1 || s.preparing || len(s.selectedDraft().files) != 1 || !v.HasText("发送 1 个文件") {
				t.Fatal("cancelling the picker changed the queue", v.Texts())
			}
			paths = []string{files[1].path, files[0].path, files[2].path}
			must(t, v.Click("添加文件"))
			if calls != 2 || s.selected != 1 || !s.picked || len(s.selectedDraft().files) != 3 || len(s.rows) != 0 || !v.HasText("发送 3 个文件") {
				t.Fatal("append sent files, changed the recipient or lost a file", v.Texts())
			}
			for i, f := range files {
				if s.selectedDraft().files[i].Path != f.path {
					t.Fatal("incorrect order or duplicate path", s.selectedDraft().files)
				}
			}
			for _, preparing := range []bool{true, false} {
				s.preparing = preparing
				if !preparing {
					s.sending = func() {}
					s.sendSource = sourceFiles
				}
				v.Frame()
				for _, label := range []string{"添加文件", "添加文件夹"} {
					if add, ok := v.AccessByRole(ui.RoleButton, label); !ok || !add.Disabled {
						t.Fatal("append must be disabled while preparing or sending", label)
					}
				}
			}
		})
	}
}

func TestPickerCancel(t *testing.T) {
	s, v := dropPanel(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := selectionRequest{target: s.selected}
	s.job = &packJob{ctx: ctx, cancel: cancel, request: req}
	s.preparing = true
	v.Frame()
	v.Advance(5 * time.Second)
	pick, ok := v.AccessByRole(ui.RoleButton, "选择文件")
	if !ok || !pick.Disabled || v.HasText("正在扫描") || v.HasText("已发现") {
		t.Fatal(v.Texts())
	}
	s.finishJob(s.job, nil, nil, nil)
	v.Frame()
	pick, ok = v.AccessByRole(ui.RoleButton, "选择文件")
	if !ok || pick.Disabled || s.preparing || s.job != nil || len(s.selectedDraft().files) != 0 || len(s.rows) != 0 {
		t.Fatal("cancel changed the selection or started sending", v.Texts())
	}
}

func TestPickersRequireExplicitSend(t *testing.T) {
	for _, width := range []int{420, splitAt} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			s, v := dropPanel(t)
			s.selected = 1
			p := s.list[1]
			v.SetSize(width, 560)
			v.Frame()
			file, dir := testShareFiles(t, "选择的文件.txt")[0].path, sampleFolder(t)
			s.openDialog = func(opts mygo.OpenDialogOptions) ([]string, error) {
				if opts.Directory {
					return []string{dir}, nil
				}
				return []string{file}, nil
			}
			if _, ok := v.AccessByRole(ui.RoleButton, "发送文件"); ok {
				t.Fatal("empty queue offers to send")
			}
			must(t, v.Click("选择文件"))
			if len(s.rows) != 0 || len(s.selectedDraft().files) != 1 || s.selectedDraft().files[0].Path != file || !v.HasText("发送 1 个文件") {
				t.Fatal("picker should only stage files for an online device", v.Texts())
			}
			must(t, v.Click("添加文件夹"))
			if len(s.rows) != 0 || len(s.selectedDraft().files) != 2 || s.selectedDraft().files[1].Packed == nil || !v.HasText("发送 2 个文件") {
				t.Fatal("folder was not appended as a ZIP", v.Texts())
			}
			must(t, v.Click("清空"))
			assertEmpty(t, s.session)
			s.states[p.Pin] = presence{offline: true}
			s.offlineOpen = true
			v.Frame()
			must(t, v.Click("选择文件夹"))
			if send, ok := v.AccessByRole(ui.RoleButton, "发送 1 个文件"); !ok || !send.Disabled || len(s.rows) != 0 || len(s.selectedDraft().files) != 1 || s.selectedDraft().files[0].Packed == nil {
				t.Fatal("folder selection changed the offline target or enabled send", send, v.Texts())
			}
			s.states[p.Pin] = presence{online: true}
			v.Frame()
			if len(s.rows) != 0 {
				t.Fatal("reconnect submitted the staged folder")
			}
			must(t, v.Click("发送 1 个文件"))
			if len(s.rows) != 1 || s.rows[0].Pin != p.Pin || s.rows[0].Path != s.selectedDraft().files[0].Path {
				t.Fatal("explicit send lost its target or file", s.rows)
			}
		})
	}
}

func TestProgressOnlyAfterSlowFolderWalk(t *testing.T) {
	s, v := dropPanel(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.job = &packJob{ctx: ctx, cancel: cancel}
	s.preparing = true
	v.Frame()
	v.Advance(time.Second)
	s.job.progress = fileops.PackProgress{Current: "资料/"}
	v.Frame()
	v.Advance(250 * time.Millisecond)
	if !v.HasText("选择文件") || v.HasText("正在扫描") {
		t.Fatal("picker time counted as folder scan time", v.Texts())
	}
	v.Advance(100 * time.Millisecond)
	if !v.HasText("正在扫描文件夹") || !v.HasText("资料/") {
		t.Fatal("missing folder progress", v.Texts())
	}
	must(t, v.Click("取消"))
	if ctx.Err() == nil {
		t.Fatal("scan still running")
	}
}

func sampleFolder(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "研究项目")
	must(t, os.MkdirAll(filepath.Join(dir, "数据", "空目录"), 0700))
	must(t, os.MkdirAll(filepath.Join(dir, ".git"), 0700))
	for name, body := range map[string]string{
		"数据/结果.csv": "中文,内容", "数据/照片.jpg": "photo", "README.md": "text", "empty.txt": "",
		".git/config": "private", ".env": "private",
	} {
		must(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0600))
	}
	return dir
}

func readZip(t *testing.T, path string) (map[string]string, map[string]uint16) {
	t.Helper()
	z, err := zip.OpenReader(path)
	must(t, err)
	defer z.Close()
	files, methods := map[string]string{}, map[string]uint16{}
	for _, f := range z.File {
		if _, ok := files[f.Name]; ok || !filepath.IsLocal(filepath.FromSlash(f.Name)) || strings.Contains(f.Name, "\\") {
			t.Fatal("duplicate or unsafe path", f.Name)
		}
		if f.Method == zip.Store && f.Flags&8 != 0 {
			t.Fatal("STORED entry uses a data descriptor", f.Name)
		}
		r, err := f.Open()
		must(t, err)
		b, err := io.ReadAll(r)
		must(t, err)
		must(t, r.Close())
		files[f.Name], methods[f.Name] = string(b), f.Method
	}
	return files, methods
}

func TestFolderDropAndCleanup(t *testing.T) {
	s, v := dropPanel(t)
	dir := sampleFolder(t)
	plain := testShareFiles(t, "研究项目.zip")[0].path
	x, y := cardPoint(t, v, s.list[1])
	v.DropFiles(x, y, dir, plain)
	if s.selected != 1 || len(s.rows) != 0 || len(s.selectedDraft().files) != 2 || !v.HasText("研究项目 (2).zip") {
		t.Fatal(v.Texts())
	}
	temp := s.selectedDraft().files[1].Path
	must(t, os.Rename(dir, dir+"-moved"))
	dropInGutter(v, dir)
	must(t, os.Rename(dir+"-moved", dir))
	if len(s.selectedDraft().files) != 2 || s.selectedDraft().files[1].Path != temp || !v.HasText("文件已在待发送列表中") {
		t.Fatal("duplicate folder")
	}
	must(t, v.Click("移除"))
	if !fileops.Regular(plain) || !fileops.Regular(temp) {
		t.Fatal("removed user file or unrelated cache")
	}
	must(t, v.Click("发送 1 个文件"))
	if len(s.rows) != 1 || !s.rows[0].Temporary || !fileops.Regular(temp) || len(s.selectedDraft().files) != 1 {
		t.Fatal("failed send discarded ZIP", v.Texts())
	}
	rows, err := s.d.History()
	must(t, err)
	if len(rows) != 1 || !rows[0].Temporary {
		t.Fatal("temporary flag lost")
	}
	s.pendingResult(s.selectedDraft(), transfer{Status: uncertain})
	if !fileops.Regular(temp) {
		t.Fatal("uncertain receipt removed ZIP")
	}
	s.pendingResult(s.selectedDraft(), transfer{Status: confirmed})
	if fileops.Regular(temp) || !fileops.Regular(plain) || !fileops.Regular(filepath.Join(dir, "README.md")) {
		t.Fatal("unsafe receipt cleanup")
	}
	v.Frame()
	dropInGutter(v, dir, plain)
	must(t, v.Click("清空"))
	assertEmpty(t, s.session)
	if !fileops.Regular(plain) {
		t.Fatal("deleted original archive")
	}
}

func assertEmpty(t *testing.T, dir string) {
	t.Helper()
	files, err := os.ReadDir(dir)
	must(t, err)
	if len(files) != 0 {
		t.Fatalf("leftovers %v", files)
	}
}

func TestPackThresholdAndDialog(t *testing.T) {
	for _, tc := range []struct {
		bytes int64
		count int
		want  bool
	}{{fileops.ConfirmBytes - 1, 499, false}, {fileops.ConfirmBytes, 1, true}, {1, fileops.ConfirmFiles, true}} {
		p := fileops.PackPlan{Folders: []fileops.ArchiveSpec{{Size: tc.bytes, Files: tc.count}}}
		if p.Confirm() != tc.want {
			t.Fatal(tc)
		}
	}
	s, v := dropPanel(t)
	dir := sampleFolder(t)
	for i := range fileops.ConfirmFiles {
		must(t, os.WriteFile(filepath.Join(dir, fmt.Sprint(i)), nil, 0600))
	}
	dropInGutter(v, dir)
	if s.job == nil || !s.job.waiting {
		t.Fatal("missing confirmation")
	}
	s.job.plan.Folders[0].Size = 4 << 30
	v.Frame()
	if !v.HasText("ZIP64") || !v.HasText("智能压缩") || !v.HasText("开始打包") {
		t.Fatal(v.Texts())
	}
	v.ClickAt(3, 3)
	if s.job == nil || !s.job.waiting {
		t.Fatal("backdrop click cancelled the packing job")
	}
	must(t, v.Click("仅打包，不压缩"))
	must(t, v.Click("包含隐藏文件和隐藏目录"))
	if s.job.mode != fileops.StoreZip || !s.job.hidden || s.job.plan.Skipped != 0 {
		t.Fatal("rescan lost settings")
	}
	v.Key(0, ui.KeyEscape)
	if s.job != nil || s.preparing || len(s.selectedDraft().files) > 0 {
		t.Fatal("cancel ignored")
	}
	assertEmpty(t, s.session)
}

func TestMergeFilesChoice(t *testing.T) {
	var paths []string
	for i := range fileops.MergeFiles {
		file := filepath.Join(t.TempDir(), "数据.txt")
		must(t, os.WriteFile(file, []byte(fmt.Sprint(i)), 0600))
		paths = append(paths, file)
	}
	s, v := dropPanel(t)
	dropInGutter(v, paths...)
	if !v.HasText("合并 50 个文件") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("开始打包"))
	if len(s.selectedDraft().files) != 1 || !v.HasText("共享文件.zip") {
		t.Fatal(v.Texts())
	}
	data, _ := readZip(t, s.selectedDraft().files[0].Path)
	if len(data) != 50 || data["数据 (50).txt"] != "49" {
		t.Fatal(data)
	}
	must(t, v.Click("移除"))
	assertEmpty(t, s.session)
	dropInGutter(v, paths...)
	must(t, v.Click("将 50 个零散文件合并为共享文件.zip"))
	must(t, v.Click("使用原文件"))
	if len(s.selectedDraft().files) != 50 || s.selectedDraft().files[0].Packed != nil {
		t.Fatal(v.Texts())
	}
}

func TestInteropFolderQR(t *testing.T) {
	if os.Getenv("FLITKIN_INTEROP") != "1" {
		t.Skip("requires LAN")
	}
	s, v := dropPanel(t)
	dir := sampleFolder(t)
	must(t, v.Click("临时分享"))
	v.DropFiles(25, 280, dir)
	if s.share == nil || s.share.files[0].Name != "研究项目.zip" {
		t.Fatal(v.Texts())
	}
	defer s.share.stop()
	path := s.share.files[0].path
	must(t, v.Click("刷新"))
	if s.share == nil || !fileops.Regular(path) || s.share.files[0].path != path {
		t.Fatal("QR refresh discarded ZIP")
	}
	must(t, v.Click("停止"))
	assertEmpty(t, s.session)
}

func TestFolderShareDownload(t *testing.T) {
	s, v := dropPanel(t)
	dir := sampleFolder(t)
	plan, err := fileops.ScanSelection(t.Context(), []string{dir}, true, false, ignoreProgress)
	must(t, err)
	files, err := plan.Build(t.Context(), s.session, fileops.SmartZip, false, ignoreProgress)
	must(t, err)
	want, err := os.ReadFile(files[0].Path)
	must(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s.finishJob(&packJob{ctx: ctx, cancel: cancel, request: selectionRequest{share: true}}, files, []*net.IPNet{localTestNet}, nil)
	if s.share == nil {
		t.Fatal(s.shareError)
	}
	defer s.share.stop()
	h, _ := requestShare(t, "POST", s.share.link(), "", 303)
	_, body := requestShare(t, "GET", strings.Split(s.share.link(), "/s/")[0]+h.Get("Location"), "", 200)
	if !bytes.Equal([]byte(body), want) {
		t.Fatal("downloaded ZIP differs")
	}
	// The final HTTP flush precedes the server's asynchronous shutdown.
	deadline := time.Now().Add(time.Second)
	for shareListening(t, s.share) {
		if time.Now().After(deadline) {
			t.Fatal("still listening after download")
		}
		time.Sleep(time.Millisecond)
	}
	if st := s.share.snapshot(); st.Result != i18n.Wire("share.done") || st.Complete != len(files) {
		t.Fatalf("share closed with result %q and %d completed files", st.Result, st.Complete)
	}
	v.Frame()
	assertEmpty(t, s.session)
	if !fileops.Regular(filepath.Join(dir, "README.md")) {
		t.Fatal("source removed")
	}
}
