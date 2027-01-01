package gui

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

func copyTestImage(t *testing.T, name string, width int) api.Transfer {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	var data bytes.Buffer
	img := image.NewNRGBA(image.Rect(0, 0, width, 4))
	img.SetNRGBA(0, 0, color.NRGBA{12, 33, 55, 123})
	must(t, png.Encode(&data, img))
	must(t, os.WriteFile(path, data.Bytes(), 0600))
	return api.Transfer{ID: name, Name: name, Path: path, Size: int64(data.Len()), Direction: received, Status: confirmed, At: time.Now()}
}

func TestHistoryCopyImage(t *testing.T) {
	row := transfer(copyTestImage(t, "截图.PNG", 600))
	s := panel{page: pageHistory}
	s.rows = []transfer{row, {ID: "temp", Path: row.Path, Name: "临时.png", Temporary: true}, {ID: "gone", Name: "丢失.png", Path: row.Path, Missing: true}}
	var writes int
	s.writeImage = func(data []byte) error {
		writes++
		img, err := png.Decode(bytes.NewReader(data))
		must(t, err)
		if img.Bounds() != image.Rect(0, 0, 600, 4) || color.NRGBAModel.Convert(img.At(0, 0)) != (color.NRGBA{12, 33, 55, 123}) {
			t.Fatal("clipboard did not preserve original size and transparency")
		}
		return nil
	}
	v := ui.NewTester(s.view, 420, 560)
	for _, r := range s.rows[1:] {
		if _, ok := v.AccessByRole(ui.RoleButton, "复制图片："+r.Name); ok {
			t.Fatal("copy offered for missing or temporary file")
		}
	}
	must(t, v.Click("复制图片：截图.PNG"))
	v.Frame()
	if a, ok := v.AccessByRole(ui.RoleButton, "复制图片：截图.PNG"); !ok || a.Description != "已复制图片" {
		t.Fatal(a)
	}
	must(t, v.Click("更多操作：截图.PNG"))
	must(t, v.ChooseMenuItem("复制图片"))
	if writes != 2 {
		t.Fatal(writes)
	}
}

func TestCopyJPEGOrientation(t *testing.T) {
	var data bytes.Buffer
	must(t, jpeg.Encode(&data, image.NewRGBA(image.Rect(0, 0, 7, 3)), nil))
	exif := []byte("\xff\xe1\x00\x22Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x01\x01\x12\x00\x03\x00\x00\x00\x01\x00\x06\x00\x00\x00\x00\x00\x00")
	path := filepath.Join(t.TempDir(), "手机照片.JpG")
	jpegData := bytes.Join([][]byte{data.Bytes()[:2], exif, data.Bytes()[2:]}, nil)
	must(t, os.WriteFile(path, jpegData, 0600))
	copied, err := files.ReadCopyImage(path, nil)
	must(t, err)
	img, err := png.Decode(bytes.NewReader(copied))
	must(t, err)
	if img.Bounds().Size() != image.Pt(3, 7) || bytes.Contains(copied, []byte("Exif")) {
		t.Fatal("expected upright photo without metadata", img.Bounds())
	}
}

func TestCopyImageRejectsInvalidInput(t *testing.T) {
	row := transfer(copyTestImage(t, "图片.png", 16385))
	s := panel{writeImage: func([]byte) error { t.Fatal("invalid input reached clipboard"); return nil }}
	check := func(reason string) {
		t.Helper()
		s.copyFile(row)
		if s.copyStatus == nil || !strings.Contains(i18n.Display(s.copyStatus.failure), reason) {
			t.Fatalf("expected %s, got %+v", reason, s.copyStatus)
		}
	}
	check("16384")
	must(t, os.Truncate(row.Path, files.MaxClipboardImageSize+1))
	check("32 MiB")
	must(t, os.WriteFile(row.Path, []byte("not an image"), 0600))
	check("格式")
	must(t, os.Remove(row.Path))
	check("原文件不可用")
}

func TestInboxCopyImage(t *testing.T) {
	file := copyTestImage(t, strings.Repeat("长文件名", 12)+".png", 501)
	s := panel{}
	s.inbox.queue = []api.InboxNotice{{ID: "notice", Saved: 1, Count: 1, Samples: []api.Transfer{file}}}
	var written []byte
	s.writeImage = func(data []byte) error { written = data; return nil }
	v := ui.NewTester(s.view, 420, 560)
	v.Advance(time.Second)
	if a, ok := v.AccessByRole(ui.RoleButton, "复制图片"); !ok || a.Bounds.X+a.Bounds.W > 420 || a.Bounds.W < 60 || written != nil {
		t.Fatal(a, v.Texts())
	}
	must(t, v.Click("复制图片"))
	v.Frame()
	img, err := png.Decode(bytes.NewReader(written))
	must(t, err)
	if img.Bounds().Dx() != 501 || !v.HasText("已复制") || !v.HasText("打开文件") || !v.HasText(revealLabel()) {
		t.Fatal(v.Texts())
	}
	s.writeImage = func([]byte) error { return os.ErrPermission }
	must(t, v.Click("已复制"))
	v.Frame()
	if !v.HasText("无法写入剪贴板，请重试") || !v.HasText("复制图片") {
		t.Fatal(v.Texts())
	}
}

func TestInboxCopyImageFromBatch(t *testing.T) {
	files := []api.Transfer{copyTestImage(t, "a.png", 11), copyTestImage(t, "b.png", 22), copyTestImage(t, "c.png", 33)}
	s := panel{}
	s.inbox.queue = []api.InboxNotice{{ID: "batch", Saved: 10, Count: 10, Samples: files}}
	var widths []int
	s.writeImage = func(data []byte) error {
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		must(t, err)
		widths = append(widths, cfg.Width)
		return nil
	}
	v := ui.NewTester(s.view, 420, 560)
	v.Advance(time.Second)
	for i, file := range files {
		must(t, v.Click("复制图片："+file.Name))
		if len(widths) != i+1 || widths[i] != (i+1)*11 {
			t.Fatal(widths)
		}
	}
	if plus, ok := v.Find("+7"); !ok || plus.X+plus.W > 420 {
		t.Fatal(plus, v.Texts())
	}
	must(t, v.Click("查看本批文件"))
	if s.page != pageHistory || s.batchFilter != "batch" {
		t.Fatal("batch link lost")
	}
}

func TestInboxCountdownAfterImageCopy(t *testing.T) {
	file := copyTestImage(t, "photo.png", 32)
	var q queuedAsyncTasks
	s := panel{writeImage: func([]byte) error { return nil }, taskRunner: q.runner}
	s.inbox.queue = []api.InboxNotice{{ID: "notice", Saved: 1, Count: 1, Samples: []api.Transfer{file}}}
	v := ui.NewTester(s.view, 420, 560)
	v.Advance(time.Second)
	open, ok := v.Find(i18n.Text("action.openFile"))
	if !ok {
		t.Fatal(v.Texts())
	}
	before := cloneRGBA(v.Image())
	must(t, v.Click(i18n.Text("copy.image")))
	assertRectPixelsEqual(t, "open", before, v.Image(), open)
	v.Move(1, 1)
	v.Advance(16 * time.Millisecond)
	assertRectPixelsEqual(t, "open", before, v.Image(), open)
	card := s.inbox.card
	if !card.tick.IsZero() {
		t.Fatal("pending copy did not pause countdown")
	}
	q.flushOne()
	v.Frame()
	if !v.HasText(i18n.Text("copy.copied")) || card.tick.IsZero() {
		t.Fatal("success feedback kept countdown paused after pointer left")
	}
	v.Advance(500 * time.Millisecond)
	bar := func(img *image.RGBA) []byte {
		y := 560 - spaceL - spaceM
		return img.Pix[img.PixOffset(0, y-4):img.PixOffset(0, y)]
	}
	before = cloneRGBA(v.Image())
	v.Advance(250 * time.Millisecond)
	if bytes.Equal(bar(before), bar(v.Image())) {
		t.Fatal("countdown bar stalled between one-second ticks")
	}
	assertRectPixelsEqual(t, "open", before, v.Image(), open)
	v.Advance(card.left)
	if s.inbox.card != nil {
		t.Fatal("copied notification did not expire")
	}
}
