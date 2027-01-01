package gui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

func TestHistoryCopyText(t *testing.T) {
	dir := t.TempDir()
	s := panel{page: pageHistory}
	var written []string
	s.writeText = func(text string) error { written = append(written, text); return nil }
	shell := new(recordingShell)
	s.shell = shell
	for _, name := range []string{"笔记.MD", "分享文本.txt", "截图.png", "失效.txt", "临时.md"} {
		path := filepath.Join(dir, name)
		must(t, os.WriteFile(path, []byte("旧内容"), 0600))
		s.rows = append(s.rows, transfer{ID: name, Name: name, Path: path, Direction: received, Status: confirmed, Peer: "手机", Size: 9, At: time.Now()})
	}
	s.rows[1].Direction = sent
	s.rows[3].Missing = true
	s.rows[4].Temporary = true
	v := ui.NewTester(s.view, 420, 560)
	for _, w := range []int{420, 920, 1080} {
		v.SetSize(w, 560)
		v.SetDark(w == 920)
		v.Frame()
		for i, r := range s.rows {
			a, ok := v.AccessByRole(ui.RoleButton, "复制文本："+r.Name)
			if ok != (i < 2) {
				t.Fatal("unexpected copy action", r.Name, ok)
			}
			if !ok {
				continue
			}
			reveal, _ := v.Find(revealLabel() + "：" + r.Name)
			status, _ := r.historyStatus(lightTheme)
			badge, ok := v.AccessByRole(ui.RoleText, status)
			col := badge.Bounds
			if !ok || col.Y < a.Bounds.Y-col.H || col.Y > a.Bounds.Y+a.Bounds.H {
				t.Fatal("missing status next to copy control", status, col, a.Bounds)
			}
			if !a.Focusable || a.Description != "复制文本" || a.Bounds.W < 24 || col.X+col.W > a.Bounds.X || a.Bounds.X+a.Bounds.W > reveal.X {
				t.Fatal("invalid copy control", col, a, reveal)
			}
		}
	}
	text := "  # 标题 🌙\r\n\t**原文**  \r\n"
	must(t, os.WriteFile(s.rows[0].Path, []byte("\ufeff"+text), 0600))
	must(t, v.Click("复制文本：笔记.MD"))
	v.Frame()
	if len(written) != 1 || written[0] != text || len(shell.opened)+len(shell.shown) != 0 {
		t.Fatal(written, shell)
	}
	if a, ok := v.AccessByRole(ui.RoleButton, "复制文本：笔记.MD"); !ok || a.Description != "已复制文本" {
		t.Fatal("missing success feedback", a)
	}
	must(t, v.Click("更多操作：分享文本.txt"))
	must(t, v.ChooseMenuItem("复制文本"))
	if len(written) != 2 || written[1] != "旧内容" {
		t.Fatal(written)
	}
	must(t, os.Remove(s.rows[0].Path))
	must(t, v.Click("复制文本：笔记.MD"))
	v.Frame()
	if len(written) != 2 || !v.HasText("原文件不可用，请检查文件位置和权限") {
		t.Fatal(v.Texts())
	}
	defer i18n.SetLanguage(i18n.Language())
	s.useLanguage(i18n.English)
	v.Frame()
	if !v.HasText(i18n.Text("copy.original")) {
		t.Error("copy failure kept the previous language")
	}
	s.useLanguage(i18n.Chinese)
	v.Frame()
	s.writeText = func(string) error { return errors.New("clipboard unavailable") }
	must(t, v.Click("复制文本：分享文本.txt"))
	v.Frame()
	if !v.HasText("无法写入剪贴板，请重试") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("多选"))
	if _, ok := v.AccessByRole(ui.RoleButton, "复制文本：分享文本.txt"); ok {
		t.Fatal("copy during selection")
	}
}

func TestCopyRejectsNonText(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.txt")
	s := panel{}
	s.writeText = func(string) error { t.Fatal("invalid input reached clipboard"); return nil }
	for _, data := range []string{"", "\ufeff \r\n", "\xff\xfeA", "a\x00b", "abc\x01", strings.Repeat("x", files.MaxCopyTextSize+1)} {
		must(t, os.WriteFile(path, []byte(data), 0600))
		s.copyFile(transfer{ID: "test", Path: path})
		if s.copyStatus.failure == "" {
			t.Fatal("expected failure")
		}
	}
	must(t, os.WriteFile(path, []byte(strings.Repeat("x", files.MaxCopyTextSize)), 0600))
	if text, err := files.ReadCopyText(path, nil); err != nil || len(text) != files.MaxCopyTextSize {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "alias.txt")
	if os.Symlink(path, link) == nil {
		if _, err := files.ReadCopyText(link, nil); err == nil {
			t.Fatal("followed symlink")
		}
	}
}
