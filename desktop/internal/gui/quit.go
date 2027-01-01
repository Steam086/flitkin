package gui

import (
	"sync/atomic"

	"github.com/egoist/mygo"

	"flitkin/internal/i18n"
)

// Run the confirmation in a short-lived GUI process, even if no window is open.
func ConfirmQuit(dir string) bool {
	locale := i18n.Load(dir)
	mygo.App.SetName("FlitKin")
	mygo.App.SetPath(mygo.PathUserData, dir)
	var confirmed atomic.Bool
	mygo.App.WhenReady(func() {
		go func() {
			result, err := mygo.Dialog.Message(mygo.MessageOptions{
				Type: mygo.MessageWarning, Title: locale.Text("app.name"),
				Message: locale.Text("tray.quitTitle"), Detail: locale.Text("tray.quitDetail"),
				Buttons:       []string{locale.Text("action.cancel"), locale.Text("tray.quit")},
				DefaultButton: 0, CancelButton: 0, DestructiveButtons: []int{1},
			})
			confirmed.Store(err == nil && result.Button == 1)
			mygo.App.Quit()
		}()
	})
	return mygo.App.Run() == nil && confirmed.Load()
}
