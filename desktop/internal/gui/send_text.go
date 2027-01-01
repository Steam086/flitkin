package gui

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

func (s *panel) clipboardGrant(c *ui.Context, p *device) {
	if p.Manual {
		label := i18n.Text("clipboard.allowPC")
		s.clipboardSwitch(c, p, label, label, false)
		return
	}
	ui.Row(c).FillWidth().MinHeight(42).AlignItems(ui.Center).Gap(spaceS).Children(func() {
		icon(c, pasteIcon, iconSize, c.Theme().TextMuted)
		ui.Text(c, i18n.Text("clipboard.local")).Grow(1).MinWidth(0)
		s.clipboardSwitch(c, p, i18n.Text("clipboard.allowPhone"), i18n.Text("clipboard.text"), false)
		s.clipboardSwitch(c, p, i18n.Text("clipboard.allowImage"), i18n.Text("clipboard.images"), true)
	})
}

func (s *panel) clipboardSwitch(c *ui.Context, p *device, label, caption string, picture bool) {
	pin := p.Pin
	allow, key := p.Clipboard, pin
	if picture {
		allow, key = p.ImageClipboard, "image:"+pin
	}
	prev := allow
	sw := ui.SwitchBase(c.Key(key), &allow).Disabled(s.deviceBusy(pin)).DimDisabled(false).Label(label).Tooltip(label).
		MinHeight(42).PaddingY(6).AlignItems(ui.Center).Gap(spaceS)
	if p.Manual {
		sw.FillWidth()
	} else {
		sw.Shrink(0)
	}
	sw.Children(func() {
		if p.Manual {
			icon(c, pasteIcon, iconSize, c.Theme().TextMuted)
			ui.Text(c, caption).Grow(1).MinWidth(0)
		} else {
			ui.Text(c, caption).FontSize(bodySize).SingleLine().TextColor(c.Theme().TextMuted)
		}
		switchTrack(c, allow)
	})
	if !sw.Changed() {
		return
	}
	s.setClipboardGrant(p, picture, prev, allow)
}

func (s *panel) setClipboardGrant(p *device, picture, prev, allow bool) {
	pin := p.Pin
	field := deviceFieldClipboardText
	set := s.d.SetClipboard
	if picture {
		field = deviceFieldClipboardImage
		set = s.d.SetImageClipboard
	}
	patch := func(v bool) func(*device) {
		return func(target *device) {
			if picture {
				target.ImageClipboard = v
			} else {
				target.Clipboard = v
			}
		}
	}
	s.writeDeviceField(pin, field, patch(prev), deviceFieldWrite{
		apply: patch(allow),
		work:  func() error { return set(pin, allow) },
		onError: func(error) {
			s.routeProblem(p, i18n.Wire("clipboard.saveFailed"))
		},
	})
}

type composerDraft struct {
	text                 string
	screenshot           *imageDraft
	result               feedback
	revision             uint64
	writing, writeFailed bool
}

func (d *composerDraft) setResult(result feedback) {
	d.revision++
	d.result = result
}

func (s *panel) composer(pin string) *composerDraft {
	if s.composers == nil {
		s.composers = make(map[string]*composerDraft)
	}
	if s.composers[pin] == nil {
		s.composers[pin] = &composerDraft{}
	}
	return s.composers[pin]
}

func (s *panel) composerState(pin string) *composerDraft {
	if s.composers == nil {
		return nil
	}
	return s.composers[pin]
}

func (s *panel) hasComposerDraft(pin string) bool {
	d := s.composerState(pin)
	return d != nil && (strings.TrimSpace(d.text) != "" || d.screenshot != nil)
}

const (
	transferHintHeight = captionSize + spaceXS
	composerIconsAt    = 1000
)

type composerLayout struct {
	editor, actions, gap float32
}

func composerDimensions(h float32, wide, hasImage bool) composerLayout {
	if !wide {
		if hasImage {
			return composerLayout{36, compactHeight, spaceXS}
		}
		return composerLayout{44, compactHeight, spaceXS}
	}
	if h < 620 {
		if hasImage {
			return composerLayout{44, toolHeight, spaceS}
		}
		return composerLayout{60, toolHeight, spaceS}
	}
	if hasImage {
		return composerLayout{72, toolHeight, spaceS}
	}
	return composerLayout{96, toolHeight, spaceS}
}

func (layout composerLayout) area(c *ui.Context, expand bool) ui.Element {
	el := ui.Column(c).FillWidth().Gap(layout.gap)
	if expand {
		return el.Grow(1)
	}
	return el.Shrink(0)
}

func composerHeader(c *ui.Context, detail string) {
	ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(spaceS).Children(func() {
		titleText(c, i18n.Text("clipboard.title"), deviceSize).Shrink(0)
		if detail != "" {
			ui.Text(c, detail).Grow(1).MinWidth(0).TextAlign(ui.End).SingleLine().TruncateMiddle().Tooltip(detail).
				FontSize(captionSize).TextColor(c.Theme().TextMuted).ContentTransition(numericRoll(false))
		}
	})
}

func (layout composerLayout) box(c *ui.Context, wide, expand bool, content func() ui.Element) {
	t := c.Theme()
	sf := surfaces(t)
	box := ui.Column(c).FillWidth().Radius(panelRadius).Background(t.Surface).Gap(layout.gap)
	if expand {
		box.Grow(1)
	}
	if wide {
		box.Padding(spaceM)
	} else {
		box.Padding(6, spaceS)
	}
	var input ui.Element
	box.Children(func() { input = content() })
	targetBorder := sf.borderStrong
	if input.Focused() || box.FocusWithin() {
		targetBorder = t.Success.Alpha(.72)
		box.Shadow(0, 0, 0, 2, t.Success.Alpha(.09))
	}
	box.Border(1, box.AnimateColor("c-bd", targetBorder, motionQuick))
}

func (s *panel) composerView(c *ui.Context, p device, wide, expand bool) {
	draft := s.composer(p.Pin)
	hasImg := draft.screenshot != nil
	h := s.transferHeight(c)
	spacious := wide && (!hasImg || h >= 560)
	grow := spacious && expand && strings.Count(draft.text, "\n") >= 3
	if hasImg {
		grow = wide && expand && h >= 660
	}
	layout := composerDimensions(h, spacious, hasImg)
	layout.area(c.Key("text:"+p.Pin), grow).Children(func() {
		count := ""
		if draft.text != "" {
			count = i18n.Text("clipboard.count", utf8.RuneCountInString(draft.text))
		}
		if s.clipEnabled && p.ClipSync&(12|32) != 0 && p.Expires == 0 {
			s.syncHeader(c, p, count)
		} else {
			composerHeader(c, count)
		}
		layout.box(c, spacious, grow, func() ui.Element {
			input := s.composerInput(c, p, draft, layout.editor, grow)
			if draft.screenshot != nil {
				s.screenshotPreview(c, p, draft, spacious)
			}
			ui.Row(c).FillWidth().Height(layout.actions).AlignItems(ui.Center).Gap(spaceXS).Children(func() {
				s.editActions(c, input, p, draft, wide)
				ui.Spacer(c)
				ui.Row(c.Key("composer-send")).Gap(spaceXS).AlignItems(ui.Center).
					Disabled(s.sending != nil).DimDisabled(false).Children(func() {
					s.composerSendActions(c, input, p, draft, layout.actions)
				})
			})
			return input
		})
		s.clipboardHint(c, p, draft)
	})
	if draft.screenshot != nil && draft.screenshot.preview != nil {
		draft.screenshot.zoomDialog(c)
	}
}

func (s *panel) composerInput(c *ui.Context, p device, draft *composerDraft, height float32, grow bool) ui.Element {
	area := ui.Column(c).FillWidth()
	if grow {
		area.Grow(1).MinHeight(height)
	} else {
		area.Height(height).MinHeight(0)
	}
	var input ui.Element
	area.Children(func() {
		services := c.Services()
		hint := i18n.Text("clipboard.hint")
		input = ui.TextAreaBase(c, &draft.text).Bind(&s.textInput).Label(i18n.Text("clipboard.send")).Placeholder(hint).
			Fill().PaddingX(spaceXS).FontSize(detailSize).ReadOnly(s.preparing).
			OnPaste(func(string) bool { return s.pasteImage(services, p) })
		if !s.prefs.NoAutoFocus && !s.pageTabs.FocusWithin(c) {
			input.AutoFocus()
		}
		if input.Changed() {
			draft.setResult(feedback{})
			draft.writeFailed = false
			s.picked = true
		}
		if draft.text == "" && !s.preparing && input.Focused() && !input.Composing() {
			// MyGo arms its blink timer even with CaretWidth(0). Keep the real
			// input for focus and IME, but paint the empty state without a timer.
			input.Opacity(0)
			area.Draw(func(p *ui.Painter, r ui.Rect) {
				x := r.X + spaceXS
				p.RichText(x, r.Y, r.W-2*spaceXS, ui.Span{Text: hint, Size: detailSize, Color: p.Theme().TextMuted})
				_, h := p.MeasureText(0, ui.Span{Text: " ", Size: detailSize})
				p.Fill(ui.Rect{X: x, Y: r.Y, W: 1, H: h}, p.Theme().Text, 0)
			})
		}
	})
	return input
}

func (s *panel) editActions(c *ui.Context, input ui.Element, p device, draft *composerDraft, wide bool) {
	w, _ := c.Size()
	// Reserve room for both send actions before the first character is typed.
	glyph := pasteIcon
	if p.Manual && p.Expires == 0 && w < composerIconsAt {
		glyph = nil
	}
	paste := ghost.tool(c, glyph, i18n.Text("action.paste"), s.preparing).PaddingX(spaceXS).MinWidth(compactHeight).Height(compactHeight).Tooltip(i18n.Text("clipboard.pasteHint"))
	if paste.Clicked() || s.page == pageDevices && !s.preparing && !s.appearance.open && !input.Focused() && c.Shortcut(ui.Cmd, ui.KeyV) {
		if s.pasteImage(c.Services(), p) {
			return
		}
		text := c.ReadClipboard()
		if strings.TrimSpace(text) == "" {
			draft.setResult(problem(i18n.Wire("clipboard.nothing")))
		} else {
			start, end := input.TextSelection()
			input.ReplaceText(start, end, text)
			draft.setResult(feedback{})
			draft.writeFailed = false
			s.picked = true
		}
		input.Focus()
	}
	if wide && glyph != nil {
		key := i18n.Text("format.paste")
		if runtime.GOOS == "darwin" {
			key = i18n.Text("format.pasteMac")
		}
		sf := surfaces(c.Theme())
		ui.Box(c).Shrink(0).Background(sf.subtle).Border(1, sf.borderSubtle).Radius(badgeRadius).Padding(2, 6).Children(func() {
			ui.Text(c, key).Font("monospace").FontSize(11).TextColor(c.Theme().TextMuted)
		})
	}
	pasteImg := ghost.tool(c.Key("paste-image"), imageFileIcon, "", s.preparing).Width(compactHeight).Height(compactHeight).
		Label(i18n.Text("screenshot.paste")).Tooltip(i18n.Text("screenshot.paste"))
	if pasteImg.Clicked() {
		if !s.pasteImage(c.Services(), p) {
			draft.setResult(problem(i18n.Wire("screenshot.pasteEmpty")))
		}
	}
	if draft.text != "" {
		clear := ui.ButtonBase(c.Key("clear")).Size(compactHeight, compactHeight).Radius(buttonRadius).Center().
			Label(i18n.Text("clipboard.clear")).Tooltip(i18n.Text("clipboard.clear")).Disabled(s.preparing)
		fg := c.Theme().TextMuted
		if clear.Hovered() || clear.FocusVisible() {
			fg = c.Theme().Danger
			clear.Background(tint(c.Theme(), fg))
		}
		clear.Children(func() { icon(c, trashIcon, toolIconSize, fg) })
		if clear.Clicked() {
			draft.text = ""
			draft.setResult(feedback{})
			draft.writeFailed = false
			input.Focus()
		}
	}
}

func (s *panel) composerSendActions(c *ui.Context, input ui.Element, p device, draft *composerDraft, height float32) {
	hasText := strings.TrimSpace(draft.text) != ""
	hasImg := draft.screenshot != nil
	imgReady := hasImg && draft.screenshot.preview != nil && !draft.screenshot.zoomed
	online := s.states[p.Pin].online
	locked := s.preparing || s.sending != nil && !s.fileSendStarting()

	switch {
	case !hasText && !hasImg:
		primary.tool(c.Key("send-empty"), sendIcon, i18n.Text("composer.send"), true).Height(height)
	case hasText && hasImg:
		disabled := locked || !online || !imgReady
		tip := i18n.Text("composer.bothHint")
		if !online {
			tip = i18n.Text("clipboard.offline")
		}
		if primary.tool(c.Key("send-both"), sendIcon, i18n.Text("composer.sendBoth"), disabled).Height(height).Tooltip(tip).Clicked() {
			input.Focus()
			s.sendComposerBatch(p, draft)
		}
	case hasImg:
		disabled := locked || !online || !imgReady
		btn := primary.tool(c.Key("send-image"), sendIcon, i18n.Text("screenshot.send"), disabled).Height(height)
		if !online {
			btn.Tooltip(i18n.Text("clipboard.offline"))
		}
		if btn.Clicked() {
			input.Focus()
			s.sendScreenshot(p, draft)
		}
	default:
		canWrite := p.Manual && p.Expires == 0 && online && len(draft.text) <= api.ClipboardLimit
		txtStyle, writeStyle := primary, secondary
		if canWrite && !draft.writeFailed {
			txtStyle, writeStyle = secondary, primary
		}
		var txtIcon, clipIcon *ui.SVG
		if !canWrite {
			txtIcon = sendIcon
		} else if w, _ := c.Size(); w >= composerIconsAt {
			clipIcon = writeIcon
		}
		txtTip := i18n.Text("clipboard.txtHint")
		if !online {
			txtTip = i18n.Text("clipboard.offline")
		}
		if txtStyle.tool(c.Key("send-txt"), txtIcon, i18n.Text("clipboard.txt"), locked || !online).Height(height).Tooltip(txtTip).Clicked() {
			input.Focus()
			s.sendTextFile(p)
			return
		}
		if canWrite && writeStyle.tool(c.Key("send-clip"), clipIcon, i18n.Text("clipboard.remote"), locked).Height(height).Tooltip(i18n.Text("clipboard.overwrite")).Clicked() {
			input.Focus()
			s.sendClipboard(p)
		}
	}
}

func (s *panel) clipboardHint(c *ui.Context, p device, draft *composerDraft) {
	t := c.Theme()
	hasText := strings.TrimSpace(draft.text) != ""
	hasImg := draft.screenshot != nil
	hint, fg := "", t.TextMuted
	result := draft.result.visible(c)
	switch {
	case draft.writing:
		hint = i18n.Text("clipboard.writing")
	case result != "":
		hint = result
		if draft.result.failed {
			fg = t.Danger
		}
	case !s.states[p.Pin].online:
		hint = i18n.Text("clipboard.offline")
	case hasText && hasImg:
		hint = i18n.Text("composer.bothHint")
	case !p.Manual || p.Expires != 0 || !hasText:
		hint = i18n.Text("clipboard.enter")
	case len(draft.text) > api.ClipboardLimit:
		hint = i18n.Text("clipboard.tooLarge")
	default:
		hint = i18n.Text("clipboard.target", p.Name)
	}
	ui.Text(c, hint).FillWidth().Height(transferHintHeight).SingleLine().TruncateMiddle().
		Tooltip(hint).FontSize(captionSize).TextColor(fg)
}

func (s *panel) sendClipboard(p device) {
	draft := s.composerState(p.Pin)
	if draft == nil {
		return
	}
	text := draft.text
	if len(text) > api.ClipboardLimit {
		draft.setResult(problem(i18n.Wire("clipboard.tooLarge")))
		return
	}
	s.preparing, s.picked = true, true
	draft.setResult(feedback{})
	draft.writing = true
	s.fileTask(func(update func(func())) {
		err := s.d.SendClipboard(s.ctx, p.Pin, text)
		update(func() {
			s.preparing = false
			draft.writing, draft.writeFailed = false, err != nil
			if err != nil {
				diag.Warn(diag.Clipboard, err)
				draft.setResult(problem(err.Error()))
				return
			}
			if d := s.composerState(p.Pin); d != nil && d.text == text {
				d.text = ""
			}
			draft.setResult(info("clipboard.done", p.Name))
		})
	})
}

type generatedFile struct {
	name string
	data []byte
}

func (s *panel) sendTextFile(p device) {
	draft := s.composerState(p.Pin)
	if draft == nil || strings.TrimSpace(draft.text) == "" || !s.states[p.Pin].online {
		return
	}
	text := draft.text
	s.sendGeneratedItems(p, []generatedFile{{name: i18n.Text("clipboard.filename"), data: []byte(text)}}, func(r transfer) {
		if r.Status == confirmed {
			if d := s.composerState(p.Pin); d != nil && d.text == text {
				d.text = ""
			}
		}
	})
}

func (s *panel) sendScreenshot(p device, draft *composerDraft) {
	if draft == nil || draft.screenshot == nil || !s.states[p.Pin].online {
		return
	}
	img := draft.screenshot
	s.sendGeneratedItems(p, []generatedFile{{name: img.name, data: img.data}}, func(r transfer) {
		if r.Status == confirmed {
			if d := s.composerState(p.Pin); d != nil && d.screenshot == img {
				d.screenshot = nil
			}
		}
	})
}

func (s *panel) sendComposerBatch(p device, draft *composerDraft) {
	if draft == nil || draft.screenshot == nil || strings.TrimSpace(draft.text) == "" || !s.states[p.Pin].online {
		return
	}
	text := draft.text
	img := draft.screenshot
	txtName := i18n.Text("clipboard.filename")
	s.sendGeneratedItems(p, []generatedFile{
		{name: txtName, data: []byte(text)},
		{name: img.name, data: img.data},
	}, func(r transfer) {
		if r.Status != confirmed {
			return
		}
		d := s.composerState(p.Pin)
		if d == nil {
			return
		}
		if r.Name == txtName && d.text == text {
			d.text = ""
		} else if r.Name == img.name && d.screenshot == img {
			d.screenshot = nil
		}
	})
}

func (s *panel) sendGeneratedItems(p device, items []generatedFile, onResult func(transfer)) {
	s.sendSource = sourceText
	s.composer(p.Pin).setResult(feedback{})
	wait := s.states[p.Pin].sleepingStandby(p)
	s.submitBatch(p, wait, onResult, func() (string, error) {
		unavailable := i18n.Error("clipboard.temp")
		if s.session == "" {
			return "", unavailable
		}
		dir, err := os.MkdirTemp(s.session, "paste-")
		if err != nil {
			diag.Warn(diag.Submit, err)
			return "", unavailable
		}
		defer os.RemoveAll(dir)
		batch := make([]api.File, 0, len(items))
		for _, item := range items {
			path := filepath.Join(dir, item.name)
			if err := os.WriteFile(path, item.data, 0600); err != nil {
				diag.Warn(diag.Submit, err)
				return "", unavailable
			}
			batch = append(batch, api.File{Path: path, Temporary: true})
		}
		return s.d.Submit(p.Pin, batch, wait)
	})
}
