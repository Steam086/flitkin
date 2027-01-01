package gui

import (
	"sync"
	"time"

	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/locales/zh-Hans"
	"github.com/egoist/mygo/ui"

	"flitkin/internal/diag"
	"flitkin/internal/i18n"
	"flitkin/internal/ipc"
)

type languageSettings struct {
	choice  string
	cacheMu sync.Mutex
	unsaved bool
}

func (s *panel) useLanguage(locale i18n.Locale) {
	if i18n.Language() != locale {
		i18n.SetLanguage(locale)
		diag.Configuration(locale, s.prefs.ReducedMotion)
		s.resetLocalizedState()
	}
	if s.win == nil {
		return
	}
	s.win.SetTitle(i18n.Text("window.title"))
	s.win.Invalidate()
	s.fileTask(func(update func(func())) {
		s.language.cacheMu.Lock()
		defer s.language.cacheMu.Unlock()
		if locale != i18n.Language() {
			return
		}
		dir, err := ipc.ConfigDir()
		if err == nil {
			err = locale.Save(dir)
		}
		if err != nil {
			diag.Warn(diag.Language, err)
		}
		update(func() {
			if locale == i18n.Language() {
				s.language.unsaved = err != nil
			}
		})
	})
}

func (s *panel) selectLanguage(choice string) {
	s.language.choice = choice
	if s.win != nil {
		mygo.App.SetLocale(choice)
		return
	}
	if choice == "" {
		s.useLanguage(i18n.Load(""))
	} else {
		s.useLanguage(i18n.Match(choice))
	}
}

func (s *panel) resetLocalizedState() {
	s.refreshAt = time.Time{}
	s.refreshDeviceLabel()
	for _, v := range []*remoteBrowser{s.browser, s.shownBrowser} {
		if v != nil && len(v.stack) > 0 {
			v.stack[0].title = i18n.Text("folder.title")
		}
	}
}

func (s *panel) languagePicker(c *ui.Context) {
	label := i18n.Text("language.title")
	formSection(c, label, func() {
		choiceStrip(c, label, &s.language.choice, []segmentChoice[string]{
			{"", i18n.Text("language.system")},
			{string(i18n.English), i18n.Text("language.english")},
			{string(i18n.Chinese), i18n.Text("language.chinese")},
		}, s.selectLanguage)
	})
}

func choiceStrip[T comparable](c *ui.Context, label string, current *T, choices []segmentChoice[T], change func(T)) {
	t := c.Theme()
	ui.RadioGroup(c, func() {
		for i, option := range choices {
			button := ui.RadioBase(c.Key(i), current, option.value).
				Label(option.label).Grow(1).Basis(0).MinWidth(0).Height(buttonHeight).Center().Radius(buttonRadius)
			fg := t.Text
			if option.value == *current {
				button.Background(accents(t).selected)
				fg = accents(t).onSelected
			} else if button.Hovered() || button.FocusVisible() {
				button.Background(t.SurfaceHover)
			}
			button.Children(func() {
				ui.Text(c, option.label).SingleLine().FontSize(captionSize).FontWeight(500).TextColor(fg)
			})
			if button.Changed() {
				change(option.value)
				c.Invalidate()
			}
		}
	}).Row().Label(label).FillWidth().Gap(spaceXS).Padding(3).Radius(10).Background(surfaces(t).subtle)
}
