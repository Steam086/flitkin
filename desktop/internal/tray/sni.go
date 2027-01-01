//go:build !windows

package tray

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"
)

const (
	watcher                       = "org.kde.StatusNotifierWatcher"
	itemInterface                 = "org.kde.StatusNotifierItem"
	itemPath      dbus.ObjectPath = "/StatusNotifierItem"
	menuInterface                 = "com.canonical.dbusmenu"
	menuPath      dbus.ObjectPath = "/Menu"
)

type notifier struct {
	action func(int32, string)
	mu     sync.Mutex
	token  string
}

func (n *notifier) ProvideXdgActivationToken(token string) *dbus.Error {
	if len(token) > 4096 {
		return &dbus.ErrMsgInvalidArg
	}
	n.mu.Lock()
	n.token = token
	n.mu.Unlock()
	return nil
}

func (n *notifier) Activate(int32, int32) *dbus.Error {
	n.mu.Lock()
	token := n.token
	n.token = ""
	n.mu.Unlock()
	n.action(openID, token)
	return nil
}

func export(conn *dbus.Conn, path dbus.ObjectPath, iface string, value any, fields map[string]*prop.Prop) (*prop.Properties, error) {
	if err := conn.Export(value, path, iface); err != nil {
		return nil, err
	}
	props, err := prop.Export(conn, path, prop.Map{iface: fields})
	if err != nil {
		return nil, err
	}
	node := introspect.Node{Interfaces: []introspect.Interface{
		prop.IntrospectData,
		{Name: iface, Methods: introspect.Methods(value), Properties: props.Introspection(iface)},
	}}
	return props, conn.Export(introspect.NewIntrospectable(&node), path, "org.freedesktop.DBus.Introspectable")
}

func serve(ctx context.Context, conn *dbus.Conn, dir string, action func(int32, string)) {
	text := menuLabels(dir)
	item, err := export(conn, itemPath, itemInterface, &notifier{action: action}, map[string]*prop.Prop{
		"Category":   {Value: "ApplicationStatus"},
		"Id":         {Value: "flitkin-desktop"},
		"Title":      {Value: text.status},
		"Status":     {Value: "Active"},
		"IconName":   {Value: "flitkin-desktop"},
		"WindowId":   {Value: uint32(0)},
		"ItemIsMenu": {Value: false},
		"Menu":       {Value: menuPath},
	})
	if err != nil {
		return
	}
	menu := &busMenu{dir: dir, action: func(id int32) { action(id, "") }, labels: text, revision: 1}
	menu.changed = func(title string, revision uint32) {
		item.SetMust(itemInterface, "Title", title)
		_ = conn.Emit(itemPath, itemInterface+".NewTitle")
		_ = conn.Emit(menuPath, menuInterface+".LayoutUpdated", revision, int32(0))
	}
	if _, err := export(conn, menuPath, menuInterface, menu, map[string]*prop.Prop{
		"Version":       {Value: uint32(3)},
		"TextDirection": {Value: "ltr"},
		"Status":        {Value: "normal"},
		"IconThemePath": {Value: []string{}},
	}); err != nil {
		return
	}
	name := fmt.Sprintf("org.kde.StatusNotifierItem-%d-1", os.Getpid())
	if reply, err := conn.RequestName(name, dbus.NameFlagDoNotQueue); err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		return
	}
	signals := make(chan *dbus.Signal, 8)
	conn.Signal(signals)
	defer conn.RemoveSignal(signals)
	if err := conn.AddMatchSignalContext(ctx,
		dbus.WithMatchSender("org.freedesktop.DBus"), dbus.WithMatchInterface("org.freedesktop.DBus"),
		dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, watcher)); err != nil {
		return
	}
	// Subscribe before registering: Plasma or a Shell extension may start later.
	var retry <-chan time.Time
	register := func() {
		retry = nil
		menu.refresh()
		wait, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		err := conn.Object(watcher, "/StatusNotifierWatcher").CallWithContext(wait, watcher+".RegisterStatusNotifierItem", dbus.FlagNoAutoStart, name).Err
		if e, ok := err.(dbus.Error); ok && (e.Name == "org.freedesktop.DBus.Error.NameHasNoOwner" || e.Name == "org.freedesktop.DBus.Error.ServiceUnknown") {
			return
		}
		if err != nil {
			// The watcher can own its name before it exports the registration method.
			retry = time.After(5 * time.Second)
		}
	}
	register()
	tick := time.NewTicker(labelRefresh)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-conn.Context().Done():
			return
		case <-retry:
			register()
		case <-tick.C:
			menu.refresh()
		case sig, ok := <-signals:
			if !ok {
				return
			}
			if sig.Name == "org.freedesktop.DBus.NameOwnerChanged" && len(sig.Body) == 3 && sig.Body[0] == watcher && sig.Body[2] != "" {
				register()
			}
		}
	}
}

type busMenu struct {
	changed  func(string, uint32)
	dir      string
	action   func(int32)
	mu       sync.Mutex
	labels   labels
	revision uint32
}

type layout struct {
	ID         int32
	Properties map[string]dbus.Variant
	Children   []dbus.Variant
}

func (m *busMenu) properties(id int32) map[string]dbus.Variant {
	if id == separatorID {
		return map[string]dbus.Variant{"type": dbus.MakeVariant("separator")}
	}
	labels := [...]string{statusID: m.labels.status, openID: m.labels.open, inboxID: m.labels.inbox, quitID: m.labels.quit}
	return map[string]dbus.Variant{
		"label":   dbus.MakeVariant(labels[id]),
		"enabled": dbus.MakeVariant(id != statusID),
		"visible": dbus.MakeVariant(true),
	}
}

type menuItem struct {
	ID         int32
	Properties map[string]dbus.Variant
}

func (m *busMenu) GetGroupProperties(ids []int32, _ []string) ([]menuItem, *dbus.Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(ids) == 0 {
		ids = []int32{statusID, openID, inboxID, separatorID, quitID}
	}
	var items []menuItem
	for _, id := range ids {
		if id >= statusID && id <= quitID {
			items = append(items, menuItem{id, m.properties(id)})
		}
	}
	return items, nil
}

func (m *busMenu) GetLayout(parent, depth int32, _ []string) (uint32, layout, *dbus.Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	root := layout{ID: 0, Properties: map[string]dbus.Variant{"children-display": dbus.MakeVariant("submenu")}}
	for id := int32(statusID); id <= quitID; id++ {
		row := layout{ID: id, Properties: m.properties(id)}
		if parent == id {
			return m.revision, row, nil
		}
		if depth != 0 {
			root.Children = append(root.Children, dbus.MakeVariant(row))
		}
	}
	if parent != 0 {
		return 0, layout{}, &dbus.ErrMsgInvalidArg
	}
	return m.revision, root, nil
}

func (m *busMenu) AboutToShow(id int32) (bool, *dbus.Error) {
	return id == 0 && m.refresh(), nil
}

func (m *busMenu) refresh() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := menuLabels(m.dir)
	if next == m.labels {
		return false
	}
	m.labels = next
	m.revision++
	m.changed(next.status, m.revision)
	return true
}

func (m *busMenu) Event(id int32, event string, _ dbus.Variant, _ uint32) *dbus.Error {
	if event == "clicked" && (id == openID || id == inboxID || id == quitID) {
		m.action(id)
	}
	return nil
}

type menuEvent struct {
	ID   int32
	Name string
	Data dbus.Variant
	Time uint32
}

func (m *busMenu) EventGroup(events []menuEvent) ([]int32, *dbus.Error) {
	var invalid []int32
	for _, e := range events {
		if e.ID < 0 || e.ID > quitID {
			invalid = append(invalid, e.ID)
			continue
		}
		m.Event(e.ID, e.Name, e.Data, e.Time)
	}
	return invalid, nil
}

func (m *busMenu) AboutToShowGroup(ids []int32) ([]int32, []int32, *dbus.Error) {
	for _, id := range ids {
		if id == 0 {
			if changed, _ := m.AboutToShow(0); changed {
				return []int32{0}, nil, nil
			}
			break
		}
	}
	return nil, nil, nil
}
