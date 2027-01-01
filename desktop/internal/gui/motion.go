package gui

import (
	"time"

	"github.com/egoist/mygo/ui"
)

var appReduceMotion bool

func motionDisabled(p *ui.Painter) bool {
	return appReduceMotion || (p != nil && p.Preferences().ReduceMotion)
}

var (
	motionQuick = ui.Animation{
		Duration: 130 * time.Millisecond,
		Ease:     ui.EaseOut,
		Oklab:    true,
	}
	motionTactile = ui.Animation{
		Duration: 110 * time.Millisecond,
		Ease:     ui.EaseOut,
	}
	motionSmooth = ui.Animation{
		Spring: ui.SpringOptions{Duration: 240 * time.Millisecond, Bounce: 0},
		Oklab:  true,
	}
	motionSlide = ui.Animation{
		Spring: ui.SpringOptions{Duration: 220 * time.Millisecond, Bounce: 0},
		Oklab:  true,
	}
	motionFade = ui.Animation{
		Duration:  160 * time.Millisecond,
		Ease:      ui.EaseOut,
		Oklab:     true,
		NonMotion: true,
	}

	dialogTransition = ui.ElementTransition{
		Animation:    &motionSmooth,
		ExitDuration: 140 * time.Millisecond,
		ExitEase:     ui.EaseIn,
		Enter:        &ui.Motion{Y: 10, Scale: 0.985, Opacity: 0.65},
		Exit:         &ui.Motion{Y: 6, Scale: 0.99, Opacity: 0},
	}
	backdropTransition = ui.ElementTransition{
		Animation:    &motionFade,
		ExitDuration: 140 * time.Millisecond,
		Enter:        &ui.Motion{Opacity: 0.6},
		Exit:         &ui.Motion{Opacity: 0},
	}
	collapseTransition = ui.ElementTransition{
		Animation:    &motionSmooth,
		ExitDuration: 140 * time.Millisecond,
		ExitEase:     ui.EaseIn,
		Enter:        &ui.Motion{Y: -6, Opacity: 0.6},
		Exit:         &ui.Motion{Y: -4, Opacity: 0},
	}
	listRowTransition = ui.ElementTransition{
		Position:     true,
		Animation:    &motionSmooth,
		ExitDuration: 140 * time.Millisecond,
		ExitEase:     ui.EaseIn,
		Enter:        &ui.Motion{Y: -4, Opacity: 0.6},
		Exit:         &ui.Motion{Collapse: true, Opacity: 0},
	}
	iconSwapTransition = ui.ContentTransition{
		Animation: &motionQuick,
	}
)

func activeTransition(t ui.ElementTransition) ui.ElementTransition {
	if appReduceMotion {
		return ui.ElementTransition{Duration: -1}
	}
	return t
}

func activeAnim(a ui.Animation) ui.Animation {
	if appReduceMotion {
		return ui.Animation{Duration: time.Nanosecond}
	}
	return a
}

func activeContent(ct ui.ContentTransition) ui.ContentTransition {
	if appReduceMotion {
		a := ui.Animation{Duration: time.Nanosecond}
		ct.Numeric = false
		ct.Animation = &a
	}
	return ct
}

func numericRoll(down bool) ui.ContentTransition {
	return activeContent(ui.ContentTransition{
		Numeric:   true,
		Down:      down,
		Animation: &motionSmooth,
	})
}

func sharedPillTransition(match any) ui.ElementTransition {
	return activeTransition(ui.ElementTransition{
		Match:     match,
		Position:  true,
		Size:      true,
		Colors:    true,
		Shadows:   true,
		Animation: &motionSlide,
	})
}

func heroMediaTransition(match any) ui.ElementTransition {
	return activeTransition(ui.ElementTransition{
		Match:        match,
		Fly:          true,
		ScaleContent: true,
		Animation:    &motionSmooth,
	})
}
