package gui

import (
	"encoding/json"
	"maps"
	"os"
	"reflect"
	"strings"
	"time"

	fileops "flitkin/internal/files"

	"flitkin/internal/diag"
	"flitkin/internal/notices"
)

const (
	densityComfortable = "comfortable"
	densityCompact     = "compact"
)

type uiPrefs struct {
	notices.Preferences
	path             string
	NoticeGuideDone  bool   `json:"noticeGuideDone,omitempty"`
	WelcomeDone      bool   `json:"welcomeDone,omitempty"`
	Density          string `json:"density,omitempty"`
	ReducedMotion    bool   `json:"reducedMotion,omitempty"`
	SolidSidebar     bool   `json:"solidSidebar,omitempty"`
	HideInboxOverlay bool   `json:"hideInboxOverlay,omitempty"`
	InboxSeconds     int    `json:"inboxSeconds,omitempty"`
	HideHistoryMeta  bool   `json:"hideHistoryMeta,omitempty"`
	ExpandOffline    bool   `json:"expandOffline,omitempty"`
	NoAutoFocus      bool   `json:"noAutoFocus,omitempty"`
	HideArtwork      bool   `json:"hideArtwork,omitempty"`
	MediaGrid        bool   `json:"mediaGrid,omitempty"`
	Player           string `json:"player,omitempty"`
	unsaved          bool
	extra            map[string]json.RawMessage
}

func loadUIPrefs(dir string) uiPrefs {
	p := uiPrefs{}
	if dir == "" {
		return p
	}
	p.path = notices.PreferencesPath(dir)
	data, err := fileops.ReadMetadata(p.path, smallSettingBytes)
	if os.IsNotExist(err) {
		return p
	}
	var raw uiPrefs
	if err == nil {
		err = json.Unmarshal(data, &raw)
	}
	if err == nil {
		err = json.Unmarshal(data, &raw.extra)
		if err == nil && raw.extra == nil {
			err = os.ErrInvalid
		}
	}
	if err != nil {
		diag.Warn(diag.Preferences, err)
		// A missing write path keeps later appearance changes from replacing an unreadable file.
		return uiPrefs{Preferences: notices.Load(dir), unsaved: true}
	}
	for _, f := range reflect.VisibleFields(reflect.TypeFor[uiPrefs]()) {
		if key, _, _ := strings.Cut(f.Tag.Get("json"), ","); key != "" {
			for name := range raw.extra {
				if strings.EqualFold(name, key) {
					delete(raw.extra, name)
				}
			}
		}
	}
	raw.path = p.path
	if raw.Density != densityCompact {
		raw.Density = ""
	}
	switch raw.InboxSeconds {
	case 5, 8, 12:
	default:
		raw.InboxSeconds = 0
	}
	return raw
}

func (p *uiPrefs) save() error {
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if len(p.extra) != 0 {
		fields := maps.Clone(p.extra)
		if err := json.Unmarshal(data, &fields); err != nil {
			return err
		}
		data, err = json.Marshal(fields)
		if err != nil {
			return err
		}
	}
	return saveSetting(p.path, data, smallSettingBytes)
}

func (p uiPrefs) compact() bool {
	return p.Density == densityCompact
}

func (p uiPrefs) densityValue() string {
	if p.compact() {
		return densityCompact
	}
	return densityComfortable
}

func (p uiPrefs) inboxSecondsValue() int {
	switch p.InboxSeconds {
	case 5, 12:
		return p.InboxSeconds
	default:
		return 8
	}
}

func (p uiPrefs) inboxDuration() time.Duration {
	return time.Duration(p.inboxSecondsValue()) * time.Second
}

func (p uiPrefs) isDefault() bool {
	return !p.compact() &&
		!p.ReducedMotion &&
		!p.SolidSidebar &&
		!p.HideInboxOverlay && !p.MuteArrivals && !p.MuteOffers &&
		p.inboxSecondsValue() == 8 &&
		!p.HideHistoryMeta &&
		!p.ExpandOffline &&
		!p.NoAutoFocus &&
		!p.HideArtwork && !p.MediaGrid && p.Player == ""
}

func (p *uiPrefs) reset() {
	*p = uiPrefs{path: p.path, extra: p.extra, WelcomeDone: p.WelcomeDone, NoticeGuideDone: p.NoticeGuideDone,
		Preferences: notices.Preferences{LinuxNotifications: p.LinuxNotifications}}
}
