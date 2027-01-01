//go:build !windows

package desktopbus

import (
	"context"
	"html"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/godbus/dbus/v5"
)

const (
	service                 = "org.freedesktop.Notifications"
	path    dbus.ObjectPath = "/org/freedesktop/Notifications"
)

func Address() string {
	if address := os.Getenv("DBUS_SESSION_BUS_ADDRESS"); address != "" {
		return address
	}
	if dir := os.Getenv("XDG_RUNTIME_DIR"); filepath.IsAbs(dir) {
		return "unix:path=" + dbus.EscapeBusAddressValue(filepath.Join(dir, "bus"))
	}
	return ""
}

func connect(ctx context.Context) (*dbus.Conn, error) {
	address := Address()
	if address == "" {
		return nil, os.ErrNotExist
	}
	return dbus.Connect(address, dbus.WithContext(ctx))
}

func Available(parent context.Context) bool {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	conn, err := connect(ctx)
	if err != nil {
		return false
	}
	defer conn.Close()
	var capabilities []string
	return conn.Object(service, path).CallWithContext(ctx, service+".GetCapabilities", dbus.FlagNoAutoStart).Store(&capabilities) == nil
}

// Limit listeners for notification servers that keep old alerts in their history.
var listeners = make(chan struct{}, 8)

func Notify(parent context.Context, title, body string, until int64, open func(string)) error {
	end := time.Now().Add(time.Minute)
	if until != 0 {
		end = time.Unix(until, 0)
		if !end.After(time.Now()) {
			return nil
		}
	}
	ctx, cancel := context.WithDeadline(parent, end)
	defer cancel()
	conn, err := connect(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	setup, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	var owner string
	if err := conn.BusObject().CallWithContext(setup, "org.freedesktop.DBus.GetNameOwner", 0, service).Store(&owner); err != nil {
		return err
	}
	server := conn.Object(owner, path)
	var caps []string
	if err := server.CallWithContext(setup, service+".GetCapabilities", 0).Store(&caps); err != nil {
		return err
	}
	if !slices.Contains(caps, "body") {
		title, body = title+" · "+body, ""
	} else if slices.Contains(caps, "body-markup") {
		body = html.EscapeString(body)
	}
	var actions []string
	var events chan *dbus.Signal
	if open != nil && slices.Contains(caps, "actions") {
		select {
		case listeners <- struct{}{}:
			defer func() { <-listeners }()
			if conn.AddMatchSignalContext(setup, dbus.WithMatchSender(owner), dbus.WithMatchObjectPath(path), dbus.WithMatchInterface(service)) == nil {
				events = make(chan *dbus.Signal, 8)
				conn.Signal(events)
				actions = []string{"default", ""}
			}
		default:
		}
	}
	timeout := int32(-1)
	if until != 0 {
		timeout = int32(time.Until(end).Milliseconds())
		if timeout <= 0 {
			return nil
		}
	}
	var id uint32
	err = server.CallWithContext(setup, service+".Notify", 0, "FlitKin", uint32(0), "", title, body, actions,
		map[string]dbus.Variant{}, timeout).Store(&id)
	if err != nil || events == nil {
		return err
	}
	stop()
	var token string
	for {
		select {
		case <-ctx.Done():
			return nil
		case sig, ok := <-events:
			if !ok {
				return nil
			}
			if sig.Sender != owner || sig.Path != path || len(sig.Body) != 2 || sig.Body[0] != id {
				continue
			}
			switch sig.Name {
			case service + ".NotificationClosed":
				return nil
			case service + ".ActivationToken":
				if value, ok := sig.Body[1].(string); ok && len(value) <= 4096 {
					token = value
				}
			case service + ".ActionInvoked":
				if sig.Body[1] == "default" && ctx.Err() == nil {
					open(token)
					return nil
				}
			}
		}
	}
}
