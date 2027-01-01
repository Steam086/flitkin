package gui

import (
	"slices"
	"time"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

type historyFileKey struct {
	id, path, version, pin, direction string
	size                              int64
	at                                time.Time
}

func (r transfer) historyKey() historyFileKey {
	return historyFileKey{r.ID, r.Path, r.FileVersion, r.Pin, r.Direction, r.Size, r.At.UTC()}
}

func (h *historyPanel) usableHistoryFile(r transfer) bool {
	return !h.changedFiles[r.ID] && api.Transfer(r).HasHistorySource()
}

type historyViews struct {
	first                *transfer
	length, revision     int
	visible              []*transfer
	counts               [3]int
	total, limit, filter int
	batch, device, query string
	options              []historyDevice
	paired               []device
	locale               i18n.Locale
}

func (h *historyPanel) rowViews() *historyViews {
	var first *transfer
	if len(h.rows) > 0 {
		first = &h.rows[0]
	}
	v := &h.views
	if first != v.first || len(h.rows) != v.length || h.revision != v.revision {
		*v = historyViews{first: first, length: len(h.rows), revision: h.revision}
	}
	return v
}

func (h *historyPanel) visibleRows() ([]*transfer, int) {
	v := h.rowViews()
	if v.visible != nil && v.limit == h.limit && v.filter == h.filter && v.device == h.deviceFilter.key && v.batch == h.batchFilter && v.query == h.nameFilter {
		return v.visible, v.total
	}
	v.limit, v.filter, v.device, v.batch, v.query = h.limit, h.filter, h.deviceFilter.key, h.batchFilter, h.nameFilter
	v.visible = make([]*transfer, 0, min(h.limit, len(h.rows)))
	v.total, v.counts = 0, [3]int{}
	for i := range h.rows {
		r := &h.rows[i]
		if !h.matchesGroup(r) {
			continue
		}
		v.counts[0]++
		switch r.Direction {
		case sent:
			v.counts[1]++
		case received:
			v.counts[2]++
		}
		if h.matchesDirection(r.Direction) {
			v.total++
			if len(v.visible) < h.limit {
				v.visible = append(v.visible, r)
			}
		}
	}
	return v.visible, v.total
}

type historyRowText struct {
	record              transfer
	locale              i18n.Locale
	peerName, layout    string
	peer, tip, size, at string
	details, route, via string
	speed, speedTip     string
}

// Keep formatted strings only for the lifetime of a virtual list row.
func (s *panel) rowText(row ui.Element, r *transfer, layout string) *historyRowText {
	text := ui.Local(row, "history-text", func() historyRowText { return historyRowText{} })
	name, locale := s.peerName(r), i18n.Language()
	if text.record == *r && text.peerName == name && text.locale == locale && text.layout == layout {
		return text
	}
	*text = historyRowText{record: *r, peerName: name, locale: locale, layout: layout, tip: r.Name}
	key := "history.to"
	if r.Direction == received {
		key = "transfer.from"
	}
	text.peer = i18n.Text(key, name)
	if !r.Temporary {
		text.tip += "\n" + r.Path
	}
	text.size = files.FileSize(r.Size)
	text.at = r.At.Local().Format(layout)
	text.details = r.At.Local().Format(i18n.Text("date.details"))
	if r.Route != "" {
		text.route = i18n.Display(r.Route)
		text.via = i18n.Text("transfer.route", text.route)
	}
	if speed := r.averageSpeed(); speed > 0 {
		value := files.FileSize(speed)
		text.speed, text.speedTip = value+"/s", i18n.Text("transfer.speed", value)
	}
	return text
}

func (s *panel) deviceOptions() []historyDevice {
	v := s.rowViews()
	if v.options == nil || v.locale != i18n.Language() || !slices.Equal(v.paired, s.list) {
		v.options = s.buildDeviceOptions()
		v.paired = slices.Clone(s.list)
		v.locale = i18n.Language()
	}
	return v.options
}
