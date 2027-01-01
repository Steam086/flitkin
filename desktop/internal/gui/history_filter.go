package gui

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/i18n"
)

type historyDevice struct {
	key, label string
	last       time.Time
	count      int
	shape      *ui.SVG
}

func (r transfer) deviceKey() string {
	if r.OneShot {
		return "oneshot"
	}
	if r.Pin != "" {
		return r.Pin
	}
	return "name:" + r.Peer
}

func (s *panel) peerName(r *transfer) string {
	name, _ := s.historyPeer(r)
	if r.OneShot && r.Peer != "" {
		return name + " · " + r.Peer
	}
	return name
}

func (s *panel) historyPeer(r *transfer) (string, *ui.SVG) {
	if r.OneShot {
		return i18n.Text("oneshot.title"), temporaryIcon
	}
	if r.Pin != "" {
		for _, p := range s.list {
			if p.Pin == r.Pin {
				return p.Name, peerShape(p)
			}
		}
	}
	if r.Peer == "" {
		return i18n.Text("history.unknown"), historyIcon
	}
	return r.Peer, historyIcon
}

func (s *panel) buildDeviceOptions() []historyDevice {
	options := []historyDevice{{label: i18n.Text("history.allDevices"), count: len(s.rows), shape: devicesIcon}}
	index := make(map[string]int)
	counts := map[string]int{i18n.Text("history.allDevices"): 1}
	for i := range s.rows {
		r := &s.rows[i]
		key := r.deviceKey()
		if j, ok := index[key]; ok {
			options[j].count++
			continue
		}
		name, shape := s.historyPeer(r)
		index[key] = len(options)
		counts[name]++
		options = append(options, historyDevice{key: key, label: name, count: 1, last: r.At, shape: shape})
	}
	for i := 1; i < len(options); i++ {
		o := &options[i]
		if counts[o.label] > 1 {
			if strings.HasPrefix(o.key, "name:") {
				o.label = i18n.Text("history.legacy", o.label)
			} else {
				o.label = i18n.Text("format.peerID", o.label, o.key)
			}
		}
	}
	return options
}

func (s *panel) refreshDeviceLabel() {
	if s.deviceFilter.key == "" {
		return
	}
	for _, choice := range s.deviceOptions() {
		if choice.key == s.deviceFilter.key {
			s.deviceFilter = choice
			return
		}
	}
}

func (h *historyPanel) resetHistoryList() {
	h.batchFilter = ""
	h.copyStatus = nil
	h.historyScroll = nil
	h.limit, h.refreshAt, h.notice = pageSize, time.Time{}, feedback{}
	h.cancelSelection()
}

func (h *historyPanel) chooseDevice(choice historyDevice) {
	if h.deviceFilter.key != choice.key || h.batchFilter != "" {
		h.resetHistoryList()
	}
	h.deviceFilter = choice
}

func (h *historyPanel) deviceLabel() string {
	if h.deviceFilter.key == "" {
		return i18n.Text("history.allDevices")
	}
	return h.deviceFilter.label
}

func (s *panel) historyDevices(c *ui.Context) {
	t := c.Theme()
	options := s.deviceOptions()
	paneHeader(c, surfaces(t).pane, func() {
		titleText(c, i18n.Text("history.title"), headingSize)
	})
	ui.Column(c).FillWidth().Grow(1).MinHeight(0).Padding(spaceM).Gap(spaceS).Children(func() {
		all := options[0]
		b := peerRow(c.Key("all"), all.label, s.deviceFilter.key == "").Height(44)
		b.Children(func() {
			icon(c, devicesIcon, 20, t.Success)
			titleText(c, all.label, detailSize).Grow(1)
			metadata(c, fmt.Sprint(all.count))
		})
		if b.Clicked() {
			s.chooseDevice(all)
		}
		if len(options) == 1 {
			return
		}
		ui.Text(c, i18n.Text("history.device")).MarginLeft(spaceM).MarginTop(spaceS).FontSize(captionSize).TextColor(t.TextMuted)
		now := time.Now()
		ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).Gap(spaceXS).Children(func() {
			for _, o := range options[1:] {
				row := peerRow(c.Key(o.key), i18n.Text("history.filterBy", o.label), o.key == s.deviceFilter.key).Tooltip(o.label)
				row.Children(func() {
					if o.shape == historyIcon {
						medallion(c, o.shape, 32, t.TextMuted)
					} else {
						deviceMedallion(c, o.shape, 32, s.peerPalette(o.key))
					}
					ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
						titleText(c, o.label, bodySize).SingleLine().TruncateMiddle()
						if last := o.last.Local(); !o.last.IsZero() {
							layout := "01/02 15:04"
							if last.Year() != now.Year() {
								layout = "2006/01/02"
							} else if last.YearDay() == now.YearDay() {
								layout = i18n.Text("date.todayTime")
							}
							metadata(c, last.Format(layout)).Tooltip(i18n.Text("history.last", last.Format(i18n.Text("date.long"))))
						}
					})
					metadata(c, fmt.Sprint(o.count)).Shrink(0)
				})
				if row.Clicked() {
					s.chooseDevice(o)
				}
			}
		})
	})
}

func (s *panel) deviceButton(c *ui.Context) {
	t := c.Theme()
	label := s.deviceLabel()
	b := ui.ButtonBase(c).Height(toolHeight).PaddingX(spaceS).Gap(spaceXS).Radius(buttonRadius).
		Label(i18n.Text("history.filter")).Tooltip(label).MaxWidth(146).Background(surfaces(t).subtle)
	fg := t.TextMuted
	if s.deviceFilter.key != "" {
		b.Background(accents(t).selected)
		fg = accents(t).onSelected
	} else if b.Hovered() || b.FocusVisible() {
		b.Background(t.SurfaceHover)
	}
	iconShape, iconFg := devicesIcon, fg
	if s.deviceFilter.key != "" {
		for _, p := range s.list {
			if p.Pin == s.deviceFilter.key {
				iconShape, iconFg = peerShape(p), s.peerFolderColor(t, p.Pin)
				break
			}
		}
	}
	b.Children(func() {
		icon(c, iconShape, toolIconSize, iconFg)
		ui.Text(c, label).MinWidth(0).SingleLine().TruncateMiddle().FontSize(bodySize).TextColor(fg)
		icon(c, chevronIcon, toolIconSize, fg)
	})
	b.PopoverMenuButton(func(m *ui.Menu) {
		for _, option := range s.deviceOptions() {
			if m.Item(option.label).ID("device:" + option.key).Radio(option.key == s.deviceFilter.key).Chosen() {
				s.chooseDevice(option)
			}
		}
	})
}

func directionLabels() [3]string {
	return [3]string{i18n.Text("history.all"), i18n.Text("history.sent"), i18n.Text("history.received")}
}

type dirFilterMatch struct{}

func (s *panel) directionFilter(c *ui.Context, wide bool) {
	t := c.Theme()
	sf := surfaces(t)
	icons := []*ui.SVG{historyIcon, sendIcon, receiveIcon}
	labels := directionLabels()
	group := ui.SegmentedBase(c, &s.filter, len(labels))
	group.Track.Label(i18n.Text("history.direction")).Gap(spaceXS).Radius(buttonRadius + 2).Background(sf.subtle).Padding(3)
	group.Track.Children(func() {
		for i, label := range labels {
			row := group.Segment(i).Height(toolHeight).PaddingX(spaceS).Radius(buttonRadius)
			if wide {
				row.PaddingX(spaceM).Gap(6)
			}
			active := s.filter == i
			targetFg := t.TextMuted
			if active {
				targetFg = t.Text
			} else if row.Hovered() {
				targetFg = t.Text
				row.Background(t.SurfaceHover)
			}
			fg := row.AnimateColor("df-fg", targetFg, motionQuick)
			row.Children(func() {
				if active {
					pill := ui.Box(c.Key("dir-pill")).Absolute().Fill().PassThrough().ZIndex(-1).Radius(buttonRadius).
						Background(sf.elevated).Border(1, sf.borderSubtle).
						Transition(sharedPillTransition(dirFilterMatch{}))
					if t.Dark {
						pill.InsetShadow(0, 1, 0, 0, sf.rimHighlight)
					} else {
						pill.Shadow(0, 1, 3, 0, sf.shadowCard)
					}
				}
				if wide {
					iconFg := fg
					if active {
						iconFg = sf.navBar
					}
					ui.Icon(c, icons[i]).Size(iconSize, iconSize).TextColor(iconFg)
				}
				weight := 500
				if active {
					weight = semiBold
				}
				ui.Text(c, label).SingleLine().TextColor(fg).FontWeight(weight)
				if wide {
					metadata(c, fmt.Sprint(s.views.counts[i])).TextColor(t.TextMuted).ContentTransition(numericRoll(false))
				}
			})
		}
	})
	if wide {
		group.Track.FillEqually().MaxWidth(640).AlignSelf(ui.Start)
	}
	if group.Track.Changed() {
		s.resetHistoryList()
	}
}
