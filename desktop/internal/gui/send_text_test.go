package gui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	clip "github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

type submittedTemp struct {
	name, content string
}

type textBackend struct {
	*fakeService
	pin, clipboard, content, name string
	items                         []submittedTemp
	wait                          bool
	failure                       error
}

func (d *textBackend) SendClipboard(ctx context.Context, pin, text string) error {
	d.pin, d.clipboard = pin, text
	return d.failure
}

func (d *textBackend) Submit(pin string, files []api.File, wait bool) (string, error) {
	if len(files) == 0 {
		return "", errors.New("expected at least one temporary file")
	}
	d.items = nil
	results := make([]api.Transfer, 0, len(files))
	for _, f := range files {
		if !f.Temporary {
			return "", errors.New("expected temporary file")
		}
		b, err := os.ReadFile(f.Path)
		if err != nil {
			return "", err
		}
		name := filepath.Base(f.Path)
		d.items = append(d.items, submittedTemp{name: name, content: string(b)})
		d.name, d.content = name, string(b)
		results = append(results, api.Transfer{Pin: pin, Direction: sent, Temporary: true, Status: confirmed, Name: name, Path: f.Path})
	}
	d.pin, d.wait = pin, wait
	if d.failure != nil {
		return "", d.failure
	}
	d.job = api.Job{Done: true, Count: len(results), Results: results}
	return "text", nil
}

func TestTextComposer(t *testing.T) {
	for _, width := range []int{420, sidebarAt, splitAt, windowWidth} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			s, v := dropPanel(t)
			d := &textBackend{fakeService: s.d.(*fakeService)}
			s.d = d
			v.SetSize(width, 560)
			v.Type("   ")
			if send, ok := v.AccessByRole(ui.RoleButton, "发送"); !ok || !send.Disabled || s.selectedComposer().text != "   " || v.HasText("发送为 TXT") || v.HasText("写入对方剪贴板") {
				t.Fatal("missing disabled send or enabled blank send", s.selectedComposer().text, send, v.Texts())
			}
			v.Key(ui.Cmd, ui.KeyA)
			v.SetClipboard("第一行")
			must(t, v.Click("粘贴"))
			v.Key(0, ui.KeyEnter)
			v.Type(" 第二行🌉 ")
			const want = "第一行\n 第二行🌉 "
			if s.selectedComposer().text != want || d.content != "" {
				t.Fatalf("unexpected draft %q", s.selectedComposer().text)
			}
			must(t, v.Click("选择"))
			if s.selectedComposer().text != "" || !v.HasText("草稿") {
				t.Fatalf("second device inherited draft or lost draft badge: %q %v", s.selectedComposer().text, v.Texts())
			}
			v.SetClipboard("!")
			v.Key(ui.Cmd, ui.KeyV)
			if s.selectedComposer().text != "!" {
				t.Fatalf("no focus on selection %q", s.selectedComposer().text)
			}
			must(t, v.Click("选择"))
			if s.selectedComposer().text != want {
				t.Fatalf("first device lost draft: %q", s.selectedComposer().text)
			}
			must(t, v.Click("传输记录"))
			must(t, v.Click("设备"))
			file := testShareFiles(t, "other.txt")[0]
			s.stageDrop([]string{file.path}, -1, false)
			v.Frame()
			d.failure = errors.New("提交失败")
			must(t, v.Click("发送为 TXT"))
			if s.selectedComposer().text != want || !v.HasText("提交失败") {
				t.Fatal("failed submit lost draft", v.Texts())
			}
			assertEmpty(t, s.session)
			d.failure = nil
			s.states[s.list[0].Pin] = presence{offline: true}
			s.offlineOpen = true
			v.Frame()
			if btn, ok := v.AccessByRole(ui.RoleButton, "发送为 TXT"); !ok || !btn.Disabled {
				t.Fatal("offline device must disable text send", btn, v.Texts())
			}
			if fileBtn, ok := v.AccessByRole(ui.RoleButton, "发送 1 个文件"); !ok || !fileBtn.Disabled {
				t.Fatal("offline device must disable file send", fileBtn, v.Texts())
			}
			s.states[s.list[0].Pin] = presence{online: true}
			v.Frame()
			must(t, v.Click("发送为 TXT"))
			if s.selectedComposer().text != "" || d.name != "分享文本.txt" || d.content != want || d.wait || d.pin != s.list[0].Pin || len(s.selectedDraft().files) != 1 || s.selectedDraft().files[0].Path != file.path || len(s.rows) != 1 {
				t.Fatal("wrong text submission", v.Texts(), d)
			}
			assertEmpty(t, s.session)
		})
	}
}

func TestComputerClipboard(t *testing.T) {
	s, v := dropPanel(t)
	s.list[0].Manual = true
	p := s.list[0]
	d := &textBackend{fakeService: s.d.(*fakeService), failure: errors.New("未授权")}
	d.list = append([]device{}, s.list...)
	s.d = d
	v.Frame()
	v.Type("测试")
	must(t, v.Click("写入对方剪贴板"))
	if d.clipboard != "测试" || d.pin != p.Pin || s.composer(p.Pin).text != "测试" || !v.HasText("未授权") || d.content != "" {
		t.Fatal("wrong handling of denial", d, v.Texts())
	}
	d.failure = nil
	must(t, v.Click("写入对方剪贴板"))
	if s.composer(p.Pin).text != "" || !v.HasText("已写入") || len(s.rows) != 0 {
		t.Fatal("wrong clipboard success", v.Texts())
	}
	assertEmpty(t, s.session)
	must(t, v.Click("连接方式"))
	must(t, v.Click("允许这台电脑写入本机剪贴板"))
	must(t, v.Click("返回设备"))
	if !d.list[0].Clipboard || !s.list[0].Clipboard || d.list[1].Clipboard {
		t.Fatal("wrong clipboard grant")
	}
	d.clipboard = ""
	s.composer(p.Pin).text = strings.Repeat("文", api.ClipboardLimit/3+1)
	s.sendClipboard(p)
	v.Frame()
	if d.clipboard != "" || d.content != "" || !v.HasText(i18n.Text("clipboard.tooLarge")) || s.composer(p.Pin).text == "" {
		t.Fatal("oversized text submitted or discarded")
	}
	s.composer(p.Pin).text = "测试"
	s.list[0].Expires = 1
	v.Frame()
	if v.HasText("写入对方剪贴板") {
		t.Fatal("temporary computer can write")
	}
}

func TestClipboardActionsFollowRecipient(t *testing.T) {
	s, v := dropPanel(t)
	s.list[0].Manual = true
	p := s.list[0]
	v.Frame()
	if v.HasText("清空文本") || v.HasText("发送为 TXT") || v.HasText("写入对方剪贴板") {
		t.Fatal("empty editor offers actions without content", v.Texts())
	}
	v.Type("跨设备复制")
	if !v.HasText("5 字") || !v.HasText("写入会替换 "+p.Name) || !v.HasText("写入对方剪贴板") {
		t.Fatal("missing clipboard destination", v.Texts())
	}
	s.offlineOpen = true
	s.states[p.Pin] = presence{offline: true}
	v.Frame()
	if btn, ok := v.AccessByRole(ui.RoleButton, "发送为 TXT"); !ok || !btn.Disabled || v.HasText("写入对方剪贴板") || !v.HasText("设备离线") {
		t.Fatal("incorrect offline actions", btn, v.Texts())
	}
	must(t, v.Click("选择"))
	if v.HasText("写入对方剪贴板") || v.HasText("设备离线") || s.selectedComposer().text != "" || s.composer(p.Pin).text != "跨设备复制" {
		t.Fatal("phone inherited computer actions or computer lost its draft", v.Texts())
	}
}

func TestTextComposerStaysPut(t *testing.T) {
	old := i18n.Language()
	defer i18n.SetLanguage(old)
	for _, lang := range []i18n.Locale{i18n.Chinese, i18n.English} {
		i18n.SetLanguage(lang)
		for _, size := range [][2]int{{420, 560}, {splitAt, 560}, {999, 620}, {1000, 620}, {windowWidth, windowHeight}} {
			s, v := dropPanel(t)
			s.list[0].Manual = true
			s.list[0].Name = strings.Repeat("Studio-电脑", 10)
			v.SetSize(size[0], size[1])
			v.Frame()
			before := make(map[string]ui.Rect)
			check := func(phase string) {
				t.Helper()
				for _, key := range []string{"clipboard.title", "clipboard.send", "action.paste", "screenshot.paste", "picker.files", "picker.folder"} {
					r, ok := v.Find(i18n.Text(key))
					if !ok || r.W <= 0 || r.Y+r.H > float32(size[1]) {
						t.Fatalf("%s %v %s: missing %s", lang, size, phase, key)
					}
					if start, found := before[key]; found && r != start {
						t.Fatalf("%s %v %s moved %s from %v to %v", lang, size, phase, key, start, r)
					}
					before[key] = r
				}
				if s.selectedComposer().text != "" {
					editor := sendActionPixels(before["clipboard.send"])
					right := editor.Min.X
					for _, key := range []string{"action.paste", "screenshot.paste", "clipboard.clear", "clipboard.txt", "clipboard.remote"} {
						button, ok := v.AccessByRole(ui.RoleButton, i18n.Text(key))
						b := sendActionPixels(button.Bounds)
						if !ok || button.Offscreen || b.Min.X < right || b.Dx() < compactHeight || b.Max.X > editor.Max.X {
							t.Fatalf("%s %v %s: %s outside editor or overlapping: %v in %v", lang, size, phase, key, b, editor)
						}
						right = b.Max.X
					}
				}
			}
			check("empty")
			initial := cloneRGBA(v.Image())
			v.Type("🌉")
			check("first character")
			assertRectPixelsEqual(t, "paste screenshot", initial, v.Image(), before["screenshot.paste"])
			v.Advance(16 * time.Millisecond)
			check("next frame")
			assertRectPixelsEqual(t, "paste screenshot", initial, v.Image(), before["screenshot.paste"])
			v.Type(" a longer note")
			check("typing")
			s.selectedComposer().setResult(problem(strings.Repeat("Long error ", 30)))
			v.Frame()
			check("notice")
			must(t, v.Click(i18n.Text("clipboard.clear")))
			check("cleared")
			v.SetClipboard("second draft")
			must(t, v.Click(i18n.Text("action.paste")))
			check("pasted")
		}
	}
}

func TestTextLayout(t *testing.T) {
	var buf bytes.Buffer
	must(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1000, 560))))
	imgData := clip.New(clip.NewItem(clip.Bytes(clip.PNG, buf.Bytes())))

	s, v := dropPanel(t)
	s.list[0].Manual = true
	s.composer(s.list[0].Pin).text = "文字草稿"
	files := testShareFiles(t, "a", "b")
	s.stageDrop([]string{files[0].path, files[1].path}, -1, false)
	for _, width := range []int{420, sidebarAt, splitAt, windowWidth} {
		v.SetSize(width, 560)
		v.Frame()
		bounds := func(label string) ui.Rect {
			t.Helper()
			r, ok := v.Find(label)
			if !ok || r.H <= 0 || r.W <= 0 || r.X < 0 || r.X+r.W > float32(width) || r.Y+r.H > 560 {
				t.Fatalf("%d: %s clipped: %v", width, label, r)
			}
			return r
		}
		if bounds("选择").H < 56 {
			t.Fatal("second device not reachable", width)
		}
		queueLabel := "待发送"
		if width >= splitAt {
			queueLabel = "文件与文件夹"
		}
		queue, input := bounds(queueLabel), bounds("发送文本")
		file, folder, send := bounds("添加文件"), bounds("添加文件夹"), bounds("发送 2 个文件")
		if queue.Y+queue.H >= file.Y || file.Y != folder.Y || file.X+file.W >= folder.X || folder.X+folder.W >= send.X ||
			folder.Y != send.Y || send.Y+send.H >= input.Y {
			t.Fatal("file actions must stay together above the text box", width, file, folder, send, input)
		}
		paste, pasteImg, clear, write, txt := bounds("粘贴"), bounds("粘贴截图"), bounds("清空文本"), bounds("写入对方剪贴板"), bounds("发送为 TXT")
		if input.Y+input.H > paste.Y || paste.X+paste.W >= pasteImg.X || pasteImg.X+pasteImg.W >= clear.X || clear.X+clear.W >= txt.X || txt.X+txt.W >= write.X {
			t.Fatal("overlapping text actions", width)
		}
	}

	v.SetClipboardData(imgData)
	must(t, v.Click("粘贴截图"))
	for _, width := range []int{420, splitAt, windowWidth} {
		v.SetSize(width, 560)
		v.Advance(time.Second)
		v.Frame()
		for _, label := range []string{"放大截图", "移除截图", "同时发送"} {
			r, ok := v.Find(label)
			if !ok || r.W <= 0 || r.H <= 0 || r.X < 0 || r.X+r.W > float32(width) || r.Y+r.H > 560 {
				t.Fatalf("%d: %s clipped with screenshot: %v", width, label, r)
			}
		}
	}
}

func TestUnifiedScreenshotAndTextComposer(t *testing.T) {
	var buf bytes.Buffer
	must(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1200, 720))))
	data := clip.New(clip.NewItem(clip.Bytes(clip.PNG, buf.Bytes()), clip.Bytes(clip.Text, []byte("other representation"))))
	for _, width := range []int{420, windowWidth} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			s, v := dropPanel(t)
			d := &textBackend{fakeService: s.d.(*fakeService)}
			s.d = d
			v.SetSize(width, 560)
			v.Type("草稿")
			v.SetClipboardData(data)
			v.Key(ui.Cmd, ui.KeyV)
			draft := s.selectedComposer()
			if draft.screenshot == nil || draft.screenshot.preview == nil || draft.text != "草稿" || d.content != "" {
				t.Fatal("missing embedded screenshot, premature send or lost text", v.Texts())
			}
			assertEmpty(t, s.session)
			if !v.HasText("选择文件") || !v.HasText("文本与截图") || !v.HasText("同时发送") || !v.HasText("1200 × 720") {
				t.Fatal("unified composer missing expected controls", v.Texts())
			}
			must(t, v.Click("放大截图"))
			if !v.HasText("放大后的截图") {
				t.Fatal("missing zoom", v.Texts())
			}
			v.Key(0, ui.KeyEscape)
			if draft.screenshot == nil || draft.screenshot.zoomed || draft.text != "草稿" {
				t.Fatal("closing zoom lost preview or text")
			}
			must(t, v.Click("移除截图"))
			if draft.screenshot != nil || draft.text != "草稿" || !v.HasText("发送为 TXT") {
				t.Fatal("removing screenshot lost text or failed to restore text send", v.Texts())
			}
			must(t, v.Click("粘贴截图"))
			if draft.screenshot == nil || draft.screenshot.preview == nil {
				t.Fatal("screenshot button did not attach image")
			}
			target := s.list[0]
			must(t, v.Click("选择"))
			if s.selectedComposer().screenshot != nil || s.selectedComposer().text != "" || !v.HasText("草稿") {
				t.Fatal("second device inherited screenshot or text", v.Texts())
			}
			must(t, v.Click("选择"))
			must(t, v.Click("同时发送"))
			if d.pin != target.Pin || len(d.items) != 2 || d.items[0].name != "分享文本.txt" || d.items[0].content != "草稿" ||
				filepath.Ext(d.items[1].name) != ".png" || d.items[1].content != buf.String() ||
				s.composer(target.Pin).text != "" || s.composer(target.Pin).screenshot != nil {
				t.Fatal("wrong combined submission", d.items, s.composer(target.Pin))
			}
			assertEmpty(t, s.session)
			v.SetClipboardData(data)
			must(t, v.Click("粘贴"))
			if !v.HasText("发送截图") {
				t.Fatal("missing screenshot-only send button", v.Texts())
			}
			s.states[target.Pin] = presence{offline: true}
			s.offlineOpen = true
			v.Frame()
			if btn, ok := v.AccessByRole(ui.RoleButton, "发送截图"); !ok || !btn.Disabled {
				t.Fatal("offline screenshot send must be disabled", btn, v.Texts())
			}
			s.states[target.Pin] = presence{online: true}
			v.Frame()
			must(t, v.Click("发送截图"))
			if d.pin != target.Pin || len(d.items) != 1 || filepath.Ext(d.items[0].name) != ".png" || s.composer(target.Pin).screenshot != nil {
				t.Fatal("wrong screenshot-only submission", d.items)
			}
			v.Type("保留文字")
			v.SetClipboardData(clip.New(clip.NewItem(clip.Bytes(clip.PNG, []byte("bad png")))))
			v.Key(ui.Cmd, ui.KeyV)
			if s.composer(target.Pin).screenshot != nil || !v.HasText("无法预览") || s.composer(target.Pin).text != "保留文字" {
				t.Fatal("invalid image broke composer", v.Texts())
			}
		})
	}
}

func TestTextAfterClickingCurrentDevice(t *testing.T) {
	s, v := dropPanel(t)
	must(t, v.Click("当前设备"))
	v.Type("正文")
	if s.selectedComposer().text != "正文" {
		t.Fatal("clicking the selected device lost keyboard input")
	}
	must(t, v.Click("清空文本"))
	v.Type("新内容")
	if s.selectedComposer().text != "新内容" {
		t.Fatal("clearing the draft lost keyboard input")
	}
}

func TestFileAreaGetsSpareHeightBeforeBlankEditor(t *testing.T) {
	_, v := dropPanel(t)
	for _, height := range []int{windowHeight, 900} {
		v.SetSize(windowWidth, height)
		input, ok := v.Find("发送文本")
		pick, found := v.Find("选择文件")
		if !ok || !found || input.H > 110 || pick.Y+pick.H >= input.Y {
			t.Fatal("blank editor dominates the file area", pick, input)
		}
	}
	v.Type("first\nsecond\nthird\nfourth\nfifth\nsixth")
	if input, ok := v.Find("发送文本"); !ok || input.H <= 110 {
		t.Fatal("multiline input did not expand", input)
	}
}
