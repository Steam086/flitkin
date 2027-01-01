package gui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func (d *fakeService) Rename(pin, name string) error {
	for i, p := range d.list {
		if p.Pin == pin {
			d.list[i].Name = name
			return nil
		}
	}
	return i18n.Error("device.unknown")
}

func (d *fakeService) SetDeviceDisplay(pin, name string, id api.DeviceIcon) error {
	for i, p := range d.list {
		if p.Pin == pin {
			d.list[i].Name, d.list[i].Icon = name, id
			return nil
		}
	}
	return i18n.Error("device.unknown")
}

func TestRenameOfflineDeviceByFingerprint(t *testing.T) {
	s, v := dropPanel(t)
	d := s.d.(*fakeService)
	d.list = slices.Clone(s.list)
	a, b := s.list[0], s.list[1]
	s.states[b.Pin] = presence{offline: true, text: "未连接"}
	s.addRecord(transfer{ID: "before", Direction: received, Pin: b.Pin, Peer: b.Name, Name: "old.txt"})
	s.addRecord(transfer{ID: "other", Direction: sent, Pin: a.Pin, Peer: a.Name, Name: "other.txt"})
	s.chooseDevice(s.deviceOptions()[2])
	v.Frame()
	must(t, v.Click("展开"))
	must(t, v.Click("选择"))
	chooseDeviceAction(t, v, "修改名称和外观")
	if !v.HasText("设备指纹 "+b.Pin[:12]) || s.rename.draft != b.Name {
		t.Fatal("wrong device", v.Texts())
	}
	v.Type("  备用手机 📱  ")
	must(t, v.Click("安卓"))
	s.applySnapshot(api.Snapshot{Devices: []device{{Pin: strings.Repeat("0", 64), Name: "新手机"}, a, b}})
	v.Frame()
	must(t, v.Click("保存"))
	const name = "备用手机 📱"
	if s.rename != nil || d.list[0] != a || d.list[1].Name != name || d.list[1].Icon != api.IconAndroid || s.list[s.selected] != d.list[1] || !v.HasText(name) {
		t.Fatal("save changed the wrong row or failed", d.list, v.Texts())
	}
	must(t, v.Click("传输记录"))
	if !v.HasText("来自 "+name) || !v.HasText(name) || v.HasText("other.txt") || s.rows[1].Peer != b.Name {
		t.Fatal("history lost the filter or rewrote the original name", v.Texts())
	}
	must(t, v.Click("筛选设备"))
	if !slices.Equal(v.Menu(), []string{"全部设备", a.Name, name}) {
		t.Fatal(v.Menu())
	}
}

func TestRenameValidationCancelAndRetry(t *testing.T) {
	s, v := dropPanel(t)
	d := s.d.(*fakeService)
	p := s.list[0]
	chooseDeviceAction(t, v, "修改名称和外观")
	for _, text := range []string{"   ", strings.Repeat("名", 65)} {
		v.Key(ui.Cmd, ui.KeyA)
		v.Type(text)
		if save, ok := v.AccessByRole(ui.RoleButton, "保存"); !ok || !save.Disabled {
			t.Fatal("enabled save for invalid name", v.Texts())
		}
		v.Key(0, ui.KeyEnter)
		if s.rename == nil || s.rename.failure != "" {
			t.Fatal("submitted invalid name")
		}
	}
	must(t, v.Click("Mac"))
	v.Key(0, ui.KeyEscape)
	if s.rename != nil || s.list[0] != p {
		t.Fatal("cancel changed the device")
	}
	chooseDeviceAction(t, v, "修改名称和外观")
	v.Type("新手机")
	v.Key(0, ui.KeyEnter)
	if !v.HasText("设备未配对或已移除") || s.list[0] != p || s.rename.draft != "新手机" {
		t.Fatal("lost draft or changed the row on failure", v.Texts())
	}
	d.list = slices.Clone(s.list)
	must(t, v.Click("保存"))
	if s.rename != nil || d.list[0].Name != "新手机" || !v.HasText("新手机") {
		t.Fatal("retry failed", v.Texts())
	}
}

func TestDeviceIconSaveAcrossFrames(t *testing.T) {
	s, v := dropPanel(t)
	s.folderColors = loadFolderColors(t.TempDir())
	s.prefs.ReducedMotion = true
	d := s.d.(*fakeService)
	beforeGen := s.deviceGen.Load()
	before := api.Snapshot{Devices: slices.Clone(s.list)}
	original := s.list[0]
	v.Frame()
	var q queuedAsyncTasks
	s.taskRunner = q.runner
	originalColor := s.peerPalette(original.Pin).id
	chooseDeviceAction(t, v, "修改名称和外观")
	must(t, v.Click("Mac"))
	must(t, v.Click("Linux"))
	must(t, v.Click("暮紫"))
	if s.list[0] != original || s.peerPalette(original.Pin).id != originalColor || len(q.jobs) != 0 {
		t.Fatal("a draft leaked into the device list, colors or IPC")
	}
	v.Advance(400 * time.Millisecond)
	sibling, ok := v.AccessByRole(ui.RoleRadio, "工作站")
	if !ok {
		t.Fatal(v.Texts())
	}
	frame := cloneRGBA(v.Image())
	must(t, v.Click("保存"))
	checkPending := func() {
		t.Helper()
		if s.rename == nil || !s.rename.saving || s.rename.icon != api.IconLinux || s.rename.color != "plum" ||
			s.list[0].Icon != api.IconLinux || s.peerPalette(original.Pin).id != "plum" || s.list[1] != before.Devices[1] {
			t.Fatal("pending edit lost", s.list, s.peerPalette(original.Pin).id)
		}
		assertRectPixelsEqual(t, "workstation", frame, v.Image(), sibling.Bounds)
	}
	checkPending()
	v.Advance(16 * time.Millisecond)
	checkPending()
	s.applySnapshot(before)
	s.applyPolledSnapshot(before, beforeGen)
	v.Frame()
	checkPending()
	for len(q.jobs) > 0 {
		q.flushOne()
	}
	v.Frame()
	if s.list[0] != original || s.peerPalette(original.Pin).id != originalColor || s.rename == nil ||
		s.rename.icon != api.IconLinux || s.rename.color != "plum" || s.rename.saving ||
		!v.HasText("设备未配对或已移除") {
		t.Fatal("failed to roll back and preserve retry", v.Texts(), s.list, s.peerPalette(original.Pin).id)
	}
	assertRectPixelsEqual(t, "workstation after rollback", frame, v.Image(), sibling.Bounds)
	d.list = slices.Clone(before.Devices)
	must(t, v.Click("保存"))
	v.Advance(16 * time.Millisecond)
	checkPending()
	inFlightGen := s.deviceGen.Load()
	for len(q.jobs) > 0 {
		q.flushOne()
	}
	s.applyPolledSnapshot(before, inFlightGen)
	v.Frame()
	if s.rename != nil || d.list[0].Icon != api.IconLinux || s.list[0] != d.list[0] ||
		s.list[0].Name != original.Name || peerShape(s.list[0]) != linuxIcon || s.peerPalette(original.Pin).id != "plum" {
		t.Fatal("stale poll reverted the icon or color or renamed the device", s.list, d.list, s.peerPalette(original.Pin).id)
	}
	chooseDeviceAction(t, v, "修改名称和外观")
	if s.rename.icon != api.IconLinux || s.rename.color != "plum" {
		t.Fatal("editor did not restore the icon and color")
	}
	must(t, v.Click("默认"))
	must(t, v.Click("保存"))
	for len(q.jobs) > 0 {
		q.flushOne()
	}
	v.Frame()
	if s.list[0] != original || d.list[0] != original || peerShape(s.list[0]) != phoneIcon || s.peerPalette(original.Pin).id != "plum" {
		t.Fatal("did not restore the automatic icon while keeping the color")
	}
}

func TestDeviceAppearanceFeedbackLayout(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	for _, lang := range []i18n.Locale{i18n.Chinese, i18n.English} {
		t.Run(string(lang), func(t *testing.T) {
			i18n.SetLanguage(lang)
			s, v := dropPanel(t)
			s.prefs.ReducedMotion = lang == i18n.Chinese
			v.SetDark(lang == i18n.English)
			const scale = 1.5
			v.SetScale(scale)
			v.SetSize(420, 560)
			var tasks queuedAsyncTasks
			s.taskRunner = tasks.runner
			must(t, v.Click(i18n.Text("device.more")))
			must(t, v.ChooseMenuItem(i18n.Text("device.rename")))
			v.Advance(400 * time.Millisecond)
			bounds := func(label string) ui.Rect {
				t.Helper()
				r, ok := v.Find(label)
				if !ok || r.H <= 0 || r.Y < 0 || r.Y+r.H > 560 || r.X < 0 || r.X+r.W > 420 {
					t.Fatalf("%s missing or clipped: %+v", label, r)
				}
				return r
			}
			fixed := map[string]ui.Rect{}
			for _, key := range []string{"rename.workstation", "color.teal", "action.save"} {
				fixed[key] = bounds(i18n.Text(key))
			}
			frame := cloneRGBA(v.Image())
			check := func(text string) {
				t.Helper()
				msg := bounds(text)
				if msg.Y+msg.H > fixed["action.save"].Y {
					t.Fatalf("%s overlaps Save: %v", text, msg)
				}
				for control, before := range fixed {
					if after := bounds(i18n.Text(control)); after != before {
						t.Fatalf("%s moved %s: %v -> %v", text, control, before, after)
					}
					if control != "action.save" {
						pixels := ui.Rect{X: before.X * scale, Y: before.Y * scale, W: before.W * scale, H: before.H * scale}
						assertRectPixelsEqual(t, control, frame, v.Image(), pixels)
					}
				}
			}
			hint := i18n.Text("rename.hint")
			check(hint)
			v.Key(ui.Cmd, ui.KeyA)
			v.Type(" ")
			check(i18n.Text("device.nameRequired"))
			v.Type(strings.Repeat("a", 65))
			check(i18n.Text("device.nameTooLong"))
			v.Key(ui.Cmd, ui.KeyA)
			v.Type("Kitchen")
			check(hint)
			must(t, v.Click(i18n.Text("action.save")))
			check(hint)
			v.Advance(16 * time.Millisecond)
			check(hint)
			tasks.flushOne()
			v.Frame()
			check(i18n.Text("device.unknown"))
			s.rename.failure = i18n.Text("device.saveName") + "\n" + strings.Repeat("detail ", 32)
			v.Frame()
			check(s.rename.failure)
			must(t, v.Click(i18n.Text("color.plum")))
			check(hint)
			must(t, v.Click(i18n.Text("rename.mac")))
			check(hint)
		})
	}
}

func TestPeerShapeUsesOnlyKnownOverrides(t *testing.T) {
	if peerShape(device{Manual: true}) != computerIcon || peerShape(device{Icon: "unknown"}) != phoneIcon {
		t.Fatal("incorrect fallback for an old or unknown device icon")
	}
	for _, option := range deviceIcons[1:] {
		if !option.id.Valid() || peerShape(device{Icon: option.id}) != option.shape ||
			peerShape(device{Manual: true, Icon: option.id}) != option.shape {
			t.Fatal(option.id)
		}
	}
}
