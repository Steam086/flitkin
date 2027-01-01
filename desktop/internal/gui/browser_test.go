package gui

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
	"flitkin/internal/privatefile"
)

type browserService struct {
	*folderService
	batch   api.Batch
	last    api.BrowseRequest
	pin     string
	cleared bool
	marker  byte
	uploads []string
	dirs    []string
}

func (f *browserService) SubmitBatch(pin string, b api.Batch) (string, error) {
	f.pin, f.batch = pin, b
	f.job = api.Job{ID: "shared", Kind: b.Kind, Done: true, Count: len(b.Files) + len(b.Items)}
	for _, item := range b.Items {
		f.job.Results = append(f.job.Results, api.Transfer{Name: item.Name, Direction: api.Received, Status: api.Confirmed})
	}
	for _, file := range b.Files {
		f.uploads = append(f.uploads, file.Path)
		f.job.Results = append(f.job.Results, api.Transfer{Name: filepath.Base(file.Path), Status: api.Confirmed})
	}
	return f.job.ID, nil
}

func (f *browserService) Browse(_ context.Context, pin string, q api.BrowseRequest) (api.FolderPage, error) {
	f.pin, f.last = pin, q
	p := api.FolderPage{Route: "fk:route.lan"}
	switch {
	case q.Upload != "":
		f.uploads = append(f.uploads, q.Upload)
		p.Saved = filepath.Base(q.Upload)
	case q.Mkdir != "":
		f.dirs = append(f.dirs, q.Mkdir)
		p.Saved = q.Mkdir
	case q.Preview:
		p.Preview = []byte("%PDF-1.7\n")
	case q.File != nil:
	case q.Parent == "":
		p.Items = []api.FolderItem{{ID: "root", Name: "共享资料", Size: -1, RootAccess: f.marker, Resume: true}}
	default:
		p.Items = []api.FolderItem{{ID: "id", Name: "一页.pdf", Size: 9}, {ID: "other", Name: "空.txt", Size: 0}}
	}
	return p, nil
}

func (f *browserService) FolderActivity(_ string, clear bool) ([]api.FolderAccess, error) {
	f.cleared = clear
	if clear {
		return nil, nil
	}
	return []api.FolderAccess{{Action: "fk:action.preview", Name: "共享资料/一页.pdf", Route: "fk:route.lan"}}, nil
}

type retiredBrowserService struct {
	api.Service
	leave func()
}

func (f *retiredBrowserService) Browse(context.Context, string, api.BrowseRequest) (api.FolderPage, error) {
	f.leave()
	return api.FolderPage{Items: []api.FolderItem{{ID: "old", Size: -1}}}, nil
}

func (f *retiredBrowserService) Remote(context.Context, string, api.RemoteRequest) (api.FolderPage, error) {
	return api.FolderPage{Trail: []api.FolderItem{{ID: "old", Size: 0}}}, nil
}

func TestRetiredBrowserCannotRepopulateRootCache(t *testing.T) {
	service := &retiredBrowserService{}
	s := newPanel(t.Context(), service)
	service.leave = func() { s.selectFolderPeer(device{}) }
	s.selectFolderPeer(device{Pin: "peer"})
	if len(s.remoteRoots) != 0 || s.browser != nil {
		t.Fatal("a late response restored a retired folder grant")
	}
}

func TestLocateRejectsFileInPlaceOfRoot(t *testing.T) {
	s := newPanel(t.Context(), &retiredBrowserService{})
	v := &remoteBrowser{peer: device{Pin: "peer"}, stack: []folderLocation{{}}, library: &libraryView{}}
	s.browser = v
	s.openResult(v, "/root/file", "old", false, nil, "定位")
	if v.status == "" || v.library == nil || len(v.stack) != 1 {
		t.Fatal("invalid location was applied")
	}
}

func TestFolderComputerBrowser(t *testing.T) {
	s, v := dropPanel(t)
	d := &browserService{folderService: &folderService{fakeService: s.d.(*fakeService)}}
	s.d = d
	shell := &recordingShell{}
	s.shell = shell
	s.list[0].Manual = true
	must(t, v.Click("打开共享文件夹"))
	if d.pin != s.list[0].Pin || !v.HasText("共享资料") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("共享资料"))
	if d.last.Parent != "root" || !v.HasText("一页.pdf") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click(i18n.Text("action.previewName", "一页.pdf")))
	if !d.last.Preview || len(shell.opened) != 1 {
		t.Fatal(d.last, shell.opened)
	}
	file := shell.opened[0]
	if filepath.Dir(file) != s.session || filepath.Ext(file) != ".pdf" {
		t.Fatal(file)
	}
	must(t, v.Click("选择 一页.pdf"))
	must(t, v.Click("选择 空.txt"))
	must(t, v.Click("下载 2 个"))
	if d.batch.Kind != api.Download || len(d.batch.Items) != 2 || d.batch.Items[1].ID != "other" || len(s.browser.chosen) != 0 {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("返回"))
	if !v.HasText("共享给此设备") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("访问记录"))
	if !v.HasText("预览 · 共享资料/一页.pdf") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("清空记录"))
	if !d.cleared || !v.HasText("暂无访问记录") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("返回共享"))
	must(t, v.Click("设备"))
}

func TestFolderNativeDropRequiresWriteAndConfirmation(t *testing.T) {
	for _, access := range []string{"", api.AddFiles, api.DropOnly} {
		s, v := dropPanel(t)
		d := &browserService{folderService: &folderService{fakeService: s.d.(*fakeService)}, marker: api.RootAccessCode(access)}
		s.d = d
		must(t, v.Click("打开共享文件夹"))
		must(t, v.Click("共享资料"))
		if access == api.DropOnly && (d.last.Parent != "" || v.HasText("一页.pdf")) {
			t.Fatal("listed dropbox")
		}
		if v.HasText("新建文件夹") != (access == api.AddFiles) {
			t.Fatal(v.Texts())
		}
		file := testShareFiles(t, "本地.txt")[0].path
		v.DropFiles(200, 260, file)
		v.Frame()
		if len(d.uploads) != 0 {
			t.Fatal("uploaded on drop without confirmation")
		}
		if access == "" {
			if v.HasText("上传文件") || v.HasText("确认上传 1 个文件") {
				t.Fatal(v.Texts())
			}
			continue
		}
		if button, ok := v.Access("管理全部共享"); !ok || !button.Disabled || !s.folderLocked() {
			t.Fatal("upload can be retargeted", v.Texts())
		}
		must(t, v.Click("确认上传 1 个文件"))
		if len(d.uploads) != 1 || d.uploads[0] != file {
			t.Fatal(d.uploads, v.Texts())
		}
		if access == api.AddFiles {
			must(t, v.Click("新建文件夹"))
			s.browser.newName = "资料"
			v.Frame()
			must(t, v.Click("确认新建"))
			if len(d.dirs) != 1 || d.dirs[0] != "资料" {
				t.Fatal(d.dirs)
			}
		}
	}
}

func TestFolderPreviewTypes(t *testing.T) {
	dir := t.TempDir()
	for _, data := range [][]byte{nil, []byte("<html>not an image"), []byte("#!/bin/sh\n"), make([]byte, api.PreviewLimit+1)} {
		if _, err := previewFile(dir, data); err == nil {
			t.Fatal("unsafe preview")
		}
	}
	assertEmpty(t, dir)
	name, err := previewFile(dir, []byte("\x89PNG\r\n\x1a\n"))
	must(t, err)
	must(t, privatefile.CheckPath(name))
	if filepath.Ext(name) != ".png" {
		t.Fatal(name)
	}
}

type unavailableViewer struct{ recordingShell }

func (s *unavailableViewer) OpenPath(path string) error {
	s.opened = append(s.opened, path)
	return os.ErrPermission
}

func TestPreviewSelectionAndCleanup(t *testing.T) {
	s, _ := dropPanel(t)
	d := &browserService{folderService: &folderService{fakeService: s.d.(*fakeService)}}
	s.d = d
	viewer := &unavailableViewer{}
	s.shell = viewer
	v := &remoteBrowser{peer: s.list[0]}
	s.browser = v
	item := api.FolderItem{Name: "file.pdf", ID: "file", Size: 9}
	s.fetchRemote(v, nil, false)
	s.fetchRemote(v, nil, true)
	s.fetchRemote(v, []api.FolderItem{item, item}, true)
	if d.pin != "" || v.status == "" || v.cancel != nil || v.batch {
		t.Fatal("invalid selection dispatched")
	}
	s.fetchRemote(v, []api.FolderItem{item}, true)
	if !d.last.Preview || len(viewer.opened) != 1 || v.cancel != nil || v.status == "" {
		t.Fatal("failed preview not reported")
	}
	if _, err := os.Stat(viewer.opened[0]); !os.IsNotExist(err) {
		t.Fatal("failed preview retained", err)
	}
	s.browser = nil
	s.fetchRemote(v, []api.FolderItem{item}, true)
	entries, err := os.ReadDir(s.session)
	if err != nil || len(entries) != 0 || len(viewer.opened) != 1 {
		t.Fatal("stale preview retained", len(entries), err)
	}
}
