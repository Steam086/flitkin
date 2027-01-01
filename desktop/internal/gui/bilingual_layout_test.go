package gui

import (
	"bytes"
	"fmt"
	"testing"
	"time"

	"flitkin/internal/i18n"
	"github.com/egoist/mygo/ui"
)

func TestBilingualClipboardGrants(t *testing.T) {
	previous := i18n.Language()
	defer i18n.SetLanguage(previous)
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		for _, scale := range []float32{1, 1.25, 1.5, 2} {
			t.Run(fmt.Sprintf("%s/%g", lang, scale), func(t *testing.T) {
				s, v := dropPanel(t)
				fake := s.d.(*fakeService)
				fake.list = append([]device{}, s.list...)
				v.SetScale(scale)
				v.SetSize(420, 560)
				must(t, v.Click(i18n.Text("device.connection")))
				title, ok := v.Find(i18n.Text("clipboard.local"))
				if !ok || title.W <= 0 {
					t.Fatal("missing clipboard heading", v.Texts())
				}
				right := title.X + title.W
				for _, key := range []string{"clipboard.allowPhone", "clipboard.allowImage"} {
					label := i18n.Text(key)
					control, ok := v.Access(label)
					b := control.Bounds
					if !ok || b.X < right-.5 || b.X+b.W > 420 || b.Y < 0 || b.Y+b.H > 560 || b.H < 36 {
						t.Fatalf("clipped or overlapping %s: %+v, previous edge %g", key, b, right)
					}
					right = b.X + b.W
					must(t, v.Click(label))
					if !fake.list[0].Clipboard || fake.list[0].ImageClipboard != (key == "clipboard.allowImage") ||
						fake.list[1].Clipboard || fake.list[1].ImageClipboard {
						t.Fatal("wrong grant or device")
					}
				}
			})
		}
	}
}

func TestBilingualToolbarAndSettings(t *testing.T) {
	previous := i18n.Language()
	defer i18n.SetLanguage(previous)
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		for _, scale := range []float32{1, 1.25, 1.5, 2} {
			t.Run(fmt.Sprintf("%s/%g", lang, scale), func(t *testing.T) {
				s, v := dropPanel(t)
				s.prefs.ReducedMotion = true
				v.SetScale(scale)
				for _, dark := range []bool{false, true} {
					v.SetDark(dark)
					for _, bar := range []ui.TitleBar{{}, {Left: 78, Height: 38, Bottom: 38}, {Right: 144, Height: 32}} {
						v.SetTitleBar(bar)
						for _, width := range []int{420, sidebarAt - 1, sidebarAt, splitAt} {
							v.SetSize(width, 560)
							last := bar.Left
							for _, key := range []string{"nav.devices", "nav.folders", "history.title", "share.title", "settings.title", "about.title"} {
								a, ok := v.Access(i18n.Text(key))
								r := a.Bounds
								if !ok || r.W < 30 || r.H < 30 || r.X < 0 || r.Y < 0 || r.X+r.W > float32(width)+.5 || r.Y+r.H > 560.5 {
									t.Fatalf("unreachable %s at %d, controls %+v, dark %v: %+v", key, width, bar, dark, r)
								}
								if width < sidebarAt {
									if r.X < last-.5 || r.X+r.W > float32(width)-bar.Right+.5 {
										t.Fatalf("overlapping %s at %d, controls %+v, previous edge %g: %+v", key, width, bar, last, r)
									}
									last = r.X + r.W
								} else if r.Y < bar.Bottom-.5 {
									t.Fatalf("sidebar overlaps title bar: %+v %+v", r, bar)
								}
							}
						}
					}
					v.SetSize(420, 560)
					must(t, v.Click(i18n.Text("share.title")))
					if s.page != pageShare {
						t.Fatal("compact tab did not change pages")
					}
					v.Key(0, ui.KeyLeft)
					if s.page != pageHistory {
						t.Fatal("arrow navigation lost focus")
					}
					must(t, v.Click(i18n.Text("settings.title")))
					checkRadios := func(keys ...string) {
						t.Helper()
						for _, key := range keys {
							a, ok := v.AccessByRole(ui.RoleRadio, i18n.Text(key))
							if !ok || a.Offscreen || a.Bounds.W < 48 || a.Bounds.H < 24 {
								t.Fatalf("cropped %s: %+v", key, a.Bounds)
							}
						}
					}
					checkRadios("language.system", "language.english", "language.chinese")
					must(t, v.Click(i18n.Text("settings.interface")))
					checkRadios("settings.compact", "settings.comfortable")
					v.Key(0, ui.KeyEscape)
					if s.appearance.open {
						t.Fatal("Escape did not close Settings")
					}
					must(t, v.Click(i18n.Text("about.title")))
					if !s.about {
						t.Fatal("About is unreachable")
					}
					v.Key(0, ui.KeyEscape)
				}
			})
		}
	}
}

func TestBilingualAppearanceDialog(t *testing.T) {
	previous := i18n.Language()
	defer i18n.SetLanguage(previous)
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		for _, dark := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/dark=%v", lang, dark), func(t *testing.T) {
				s, v := dropPanel(t)
				s.folderColors = loadFolderColors(t.TempDir())
				s.prefs.ReducedMotion = true
				v.SetDark(dark)
				v.SetSize(420, 560)
				must(t, v.Click(i18n.Text("device.more")))
				must(t, v.Click(i18n.Text("device.rename")))
				for _, option := range deviceIcons {
					a, ok := v.AccessByRole(ui.RoleRadio, i18n.Text(option.label))
					if !ok || a.Offscreen || a.Bounds.W < 60 || a.Bounds.H < 40 {
						t.Fatalf("unreachable icon %s: %+v", option.label, a)
					}
				}
				for _, pal := range folderPalettes {
					label := i18n.Text(pal.label)
					a, ok := v.AccessByRole(ui.RoleRadio, label)
					if !ok || a.Offscreen || a.Bounds.W < 60 || a.Bounds.H < 30 {
						t.Fatalf("unreachable color %s: %+v", pal.label, a)
					}
					var textW float32
					ui.NewTester(func(c *ui.Context) {
						textW = labelWidth(c, label, captionSize, semiBold)
					}, 200, 40)
					// Reserve the swatch and its gap even for the selected weight.
					if avail := a.Bounds.W - 2*colorOptionPadding - 9 - 5; textW > avail {
						t.Fatalf("color label %s (%q) overflows card: textW=%.1f avail=%.1f", pal.label, label, textW, avail)
					}
				}
				for _, width := range []int{420, windowWidth} {
					v.SetSize(width, 560)
					hint, ok := v.Find(i18n.Text("rename.hint"))
					if !ok {
						t.Fatal("missing appearance hint")
					}
					for _, key := range []string{"action.cancel", "action.save"} {
						a, ok := v.AccessByRole(ui.RoleButton, i18n.Text(key))
						r := a.Bounds
						if !ok || a.Offscreen || r.H < buttonHeight || r.Y < hint.Y+hint.H || r.Y+r.H > 560 {
							t.Errorf("clipped or overlapping %s at %dx560: button %+v, hint %+v", key, width, r, hint)
						}
					}
				}
			})
		}
	}
}

func TestThemeSwitchPaintsNavigationInOneFrame(t *testing.T) {
	_, v := dropPanel(t)
	v.Advance(time.Second)
	for _, dark := range []bool{true, false} {
		v.SetDark(dark)
		first := v.Image()
		end := first.PixOffset(0, 44)
		toolbar := bytes.Clone(first.Pix[:end])
		v.Advance(250 * time.Millisecond)
		if !bytes.Equal(toolbar, v.Image().Pix[:end]) {
			t.Errorf("dark=%v: navigation still changing after theme switch", dark)
		}
	}
}
