package gui

import (
	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

// Keep option columns independent of the selected card's thicker border.
const (
	appearanceOptionWidth = (dialogWidth - 2*spaceS) / 3.0
	colorOptionGap        = 6
	colorOptionPadding    = spaceXS
	colorOptionWidth      = (dialogWidth - 3*colorOptionGap) / 4.0
)

var deviceIcons = [...]struct {
	id    api.DeviceIcon
	label string
	shape *ui.SVG
}{
	{api.IconDefault, "rename.default", devicesIcon},
	{api.IconLaptop, "rename.laptop", laptopIcon},
	{api.IconWorkstation, "rename.workstation", workstationIcon},
	{api.IconLinux, "rename.linux", linuxIcon},
	{api.IconMac, "rename.mac", macIcon},
	{api.IconAndroid, "rename.android", androidIcon},
	{api.IconWindows, "rename.windows", windowsIcon},
	{api.IconServer, "rename.server", serverIcon},
	{api.IconMiniPC, "rename.miniPC", miniPCIcon},
}

type renameDialog struct {
	phone          device
	input          ui.Handle
	draft, failure string
	icon           api.DeviceIcon
	color          string
	saving         bool
}

func (s *panel) renameView(c *ui.Context) {
	edit := s.rename
	t := c.Theme()
	currentColor := s.peerPalette(edit.phone.Pin).id
	if edit.color == "" {
		edit.color = currentColor
	}
	body := dialogBody(c)
	if _, height := c.Size(); height < 610 {
		body.PaddingY(spaceM).Gap(spaceS)
	}
	body.Disabled(edit.saving).DimDisabled(false).Children(func() {
		preview := edit.phone
		preview.Icon = edit.icon
		ui.Row(c).Width(dialogWidth).Center().Gap(10).Children(func() {
			deviceMedallion(c, peerShape(preview), 36, folderPaletteByID(edit.color))
			title := i18n.Text("rename.title")
			ui.Text(c, title).MaxLines(2).MinWidth(0).Tooltip(title).FontSize(dialogSize).Bold().TextAlign(ui.Center).Balance()
		})
		ui.Text(c, i18n.Text("rename.fingerprint", edit.phone.Pin)).FontSize(captionSize).TextColor(t.TextMuted)
		input := ui.TextInput(c.Key(edit.phone.Pin), &edit.draft).Bind(&edit.input).
			Label(i18n.Text("rename.name")).Placeholder(i18n.Text("rename.name")).Width(dialogWidth).Height(40).Radius(buttonRadius).ReadOnly(edit.saving)
		if input.Changed() {
			edit.failure = ""
		}
		edit.iconPicker(c)
		edit.colorPicker(c)
		name, err := api.DeviceName(edit.draft)
		hint, color := i18n.Text("rename.hint"), t.TextMuted
		_, hintHeight := c.MeasureText(dialogWidth, ui.Span{Text: hint, Size: captionSize})
		if err != nil {
			hint, color = i18n.Display(err.Error()), t.Danger
		} else if edit.failure != "" {
			hint, color = i18n.Display(edit.failure), t.Danger
		}
		ui.Box(c).Size(dialogWidth, max(32, hintHeight)).Center().Children(func() {
			message := ui.Text(c, hint).MaxWidth(dialogWidth).TextAlign(ui.Center).FontSize(captionSize).TextColor(color)
			if edit.failure != "" {
				message.MaxLines(2).Tooltip(hint)
			}
		})
		ui.Row(c).Gap(spaceM).Children(func() {
			if secondary.button(c, i18n.Text("action.cancel"), false).MinWidth(pickerMinWidth).Clicked() && !edit.saving {
				s.rename = nil
				return
			}
			disabled := err != nil || name == edit.phone.Name && edit.icon == edit.phone.Icon && edit.color == currentColor
			save := primary.button(c, i18n.Text("action.save"), disabled).MinWidth(pickerMinWidth)
			if !edit.saving && !disabled && (save.Clicked() || input.Submitted()) {
				s.saveDeviceDisplay(edit, name)
			}
		})
	})
}

func (edit *renameDialog) iconPicker(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Width(dialogWidth).Gap(6).Children(func() {
		ui.Text(c, i18n.Text("rename.icon")).FontSize(captionSize).FontWeight(500).TextColor(t.TextMuted)
		ui.RadioGroup(c, func() {
			for start := 0; start < len(deviceIcons); start += 3 {
				ui.Row(c).Width(dialogWidth).Gap(spaceS).Children(func() {
					for _, option := range deviceIcons[start:min(start+3, len(deviceIcons))] {
						label := i18n.Text(option.label)
						card := ui.RadioBase(c.Key(option.label), &edit.icon, option.id).Label(label).
							Column().Center().Size(appearanceOptionWidth, 52).Gap(spaceXS).Radius(10)
						if card.Changed() {
							edit.failure = ""
						}
						fg := t.TextMuted
						if edit.icon == option.id {
							fg = t.Text
							card.Background(accents(t).selected).Border(1.5, t.Accent)
						} else {
							card.Border(1, t.Border)
							if card.Hovered() {
								card.Background(t.SurfaceHover)
							}
						}
						card.Children(func() {
							icon(c, option.shape, deviceIconSize, fg)
							ui.Text(c, label).SingleLine().FontSize(bodySize).FontWeight(500).TextColor(fg)
						})
					}
				})
			}
		}).Column().Gap(spaceS).Label(i18n.Text("rename.icon"))
	})
}

func (edit *renameDialog) colorPicker(c *ui.Context) {
	t := c.Theme()
	sf := surfaces(t)
	ui.Column(c).Width(dialogWidth).Gap(6).Children(func() {
		ui.Text(c, i18n.Text("device.color")).FontSize(captionSize).FontWeight(500).TextColor(t.TextMuted)
		ui.RadioGroup(c, func() {
			for start := 0; start < len(folderPalettes); start += 4 {
				ui.Row(c).Width(dialogWidth).Gap(colorOptionGap).Children(func() {
					for _, option := range folderPalettes[start:min(start+4, len(folderPalettes))] {
						selected := edit.color == option.id
						fg := option.icon(t.Dark)
						bg := option.container(t.Dark)
						card := ui.RadioBase(c.Key("color-"+option.id), &edit.color, option.id).Label(i18n.Text(option.label)).
							Size(colorOptionWidth, 38).PaddingX(colorOptionPadding).Gap(5).Radius(10).
							Center().Background(bg)
						targetBd := sf.borderSubtle
						bdWidth := float32(1)
						if selected {
							targetBd = fg
							bdWidth = 1.5
						} else if card.Hovered() {
							targetBd = fg.Alpha(.65)
						}
						card.Border(bdWidth, card.AnimateColor("fcbd", targetBd, activeAnim(motionQuick)))
						scale := float32(1)
						if card.Pressed() && !appReduceMotion {
							scale = 0.98
						}
						card.AnimatePose(ui.Pose{Scale: scale}, activeAnim(motionTactile))
						if card.Changed() {
							edit.failure = ""
						}
						card.Children(func() {
							ui.Box(c).Size(9, 9).Shrink(0).Radius(4.5).Background(fg)
							weight := 500
							if selected {
								weight = semiBold
							}
							ui.Text(c, i18n.Text(option.label)).SingleLine().FontSize(captionSize).FontWeight(weight).TextColor(fg)
						})
					}
				})
			}
		}).Column().Gap(spaceS).Label(i18n.Text("color.palette"))
	})
}

func (s *panel) saveDeviceDisplay(edit *renameDialog, name string) {
	before, id := edit.phone, edit.icon
	pin := before.Pin
	if i := s.deviceIndex(pin); i >= 0 {
		before = s.list[i]
	}
	prevColor := s.peerPalette(pin).id
	changeName := name != before.Name
	changeIcon := id != before.Icon
	changeColor := edit.color != "" && edit.color != prevColor
	if !changeName && !changeIcon {
		if changeColor {
			s.setFolderColor(pin, edit.color)
		}
		s.rename = nil
		return
	}
	edit.saving = true
	if changeColor {
		s.setFolderColor(pin, edit.color)
	}
	patch := func(name string, icon api.DeviceIcon) func(*device) {
		return func(p *device) {
			p.Name = name
			if changeIcon {
				p.Icon = icon
			}
		}
	}
	s.writeDeviceField(pin, deviceFieldDisplay, patch(before.Name, before.Icon), deviceFieldWrite{
		apply: patch(name, id),
		work: func() error {
			if changeIcon {
				return s.d.SetDeviceDisplay(pin, name, id)
			}
			return s.d.Rename(pin, name)
		},
		onError: func(err error) {
			edit.saving = false
			edit.failure = err.Error()
			if changeColor && s.peerPalette(pin).id == edit.color {
				s.setFolderColor(pin, prevColor)
			}
			s.refreshDeviceLabel()
		},
		onDone: func() {
			s.rename = nil
		},
	})
	s.refreshDeviceLabel()
}
