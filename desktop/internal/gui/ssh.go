package gui

import (
	"context"
	"net/netip"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/diag"
	"flitkin/internal/i18n"
)

type sshDialog struct {
	alias, user, port, notice string
	preferTail                bool
	launching                 bool
}

var sshName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,63}$`)

// Never let a remote display name select a local OpenSSH alias.
func (v *sshDialog) args(p device, status presence) ([]string, string, error) {
	if !p.Manual || p.Expires != 0 {
		return nil, "", i18n.Error("ssh.trusted")
	}
	target, via := v.alias, i18n.Text("ssh.aliasHint")
	if target != "" {
		if !sshName.MatchString(target) {
			return nil, "", i18n.Error("ssh.invalidAlias")
		}
	} else {
		ip := status.lan
		via = i18n.Text("route.lan")
		if p.Policy == "tail" || p.Policy == "auto" && (ip == "" || v.preferTail) {
			ip, via = status.tail, i18n.Text("brand.tailscale")
		}
		addr, err := netip.ParseAddr(ip)
		if !status.online || err != nil || addr.Zone() != "" || addr.IsUnspecified() || addr.IsMulticast() || addr.IsLoopback() {
			return nil, "", i18n.Error("ssh.wait")
		}
		target = addr.String()
	}
	var args []string
	if v.port != "" {
		port, err := strconv.ParseUint(v.port, 10, 16)
		if err != nil || port == 0 {
			return nil, via, i18n.Error("ssh.invalidPort")
		}
		args = append(args, "-p", strconv.Itoa(int(port)))
	}
	if v.user != "" {
		if !sshName.MatchString(v.user) {
			return nil, via, i18n.Error("ssh.invalidUser")
		}
		target = v.user + "@" + target
	}
	return append(args, target), via, nil
}

func (s *panel) sshView(c *ui.Context) {
	p, v := *s.routePhone, s.ssh
	status := s.states[p.Pin]
	valid := false
	for _, live := range s.list {
		if live.Pin == p.Pin && live.Manual && live.Expires == 0 {
			p = live
			valid = true
		}
	}
	if !valid {
		p.Manual = false
	}
	dialogBody(c).Children(func() {
		sheetTitle(c, computerIcon, i18n.Text("ssh.heading", p.Name))
		ui.Text(c, i18n.Text("ssh.hint")).MaxWidth(dialogWidth).TextColor(c.Theme().TextMuted)
		if ui.TextInput(c.Key("alias"), &v.alias).Label(i18n.Text("ssh.alias")).Placeholder(i18n.Text("ssh.optionalAlias")).Width(dialogWidth).Height(40).Changed() {
			v.notice = ""
		}
		if v.alias == "" && p.Policy == "auto" && (v.preferTail || status.lan != "" && status.tail != "") {
			if ui.Checkbox(c, &v.preferTail, i18n.Text("ssh.tail")).Changed() {
				v.notice = ""
			}
		}
		if ui.TextInput(c.Key("user"), &v.user).Label(i18n.Text("ssh.username")).Placeholder(i18n.Text("ssh.optionalUser")).Width(dialogWidth).Height(40).Changed() {
			v.notice = ""
		}
		if ui.TextInput(c.Key("port"), &v.port).Label(i18n.Text("ssh.port")).Placeholder(i18n.Text("ssh.optionalPort")).Width(dialogWidth).Height(40).Changed() {
			v.notice = ""
		}
		args, via, err := v.args(p, status)
		command := "ssh " + strings.Join(args, " ")
		if err != nil {
			ui.Text(c, i18n.Display(err.Error())).TextColor(c.Theme().TextMuted)
		} else {
			inset(c).Children(func() {
				ui.Text(c, via).Bold()
				ui.Text(c, command).Font("monospace").MaxWidth(dialogWidth).Tooltip(command)
			})
		}
		if v.notice != "" {
			ui.Text(c, i18n.Display(v.notice)).MaxWidth(dialogWidth)
		}
		ui.Row(c).Gap(spaceS).Children(func() {
			if ghost.compact(c, i18n.Text("action.back"), false).Clicked() {
				s.ssh = nil
				return
			}
			if secondary.button(c, i18n.Text("ssh.copy"), err != nil).Clicked() {
				v.notice = i18n.Wire("ssh.copied")
				if s.writeText == nil || s.writeText(command) != nil {
					v.notice = i18n.Wire("ssh.copyFailed")
				}
			}
			if primary.button(c, i18n.Text("ssh.open"), err != nil || v.launching).Clicked() {
				v.launching = true
				s.fileTask(func(update func(func())) {
					err := launchSSH(s.ctx, args)
					update(func() {
						v.launching = false
						v.notice = i18n.Wire("ssh.opened")
						if err != nil {
							diag.Warn(diag.Terminal, err)
							v.notice = i18n.Wire("ssh.failed")
						}
					})
				})
			}
		})
	})
}

const macSSH = "/usr/bin/ssh"

func checkSSH() error {
	program := "ssh"
	if runtime.GOOS == "darwin" {
		program = macSSH
	}
	_, err := exec.LookPath(program)
	return err
}

func launchSSH(ctx context.Context, args []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkSSH(); err != nil {
		return err
	}
	if runtime.GOOS == "darwin" {
		const script = `on run argv
    set cmd to "` + macSSH + `"
    repeat with arg in argv
        set cmd to cmd & " " & quoted form of (contents of arg)
    end repeat
    tell application "Terminal"
        activate
        do script cmd
    end tell
end run`
		return exec.CommandContext(ctx, "/usr/bin/osascript", append([]string{"-e", script, "--"}, args...)...).Run()
	}
	terminals := [][]string{{"ptyxis", "--"}, {"gnome-terminal", "--"}, {"konsole", "-e"}, {"x-terminal-emulator", "-e"}, {"xterm", "-e"}}
	if runtime.GOOS == "windows" {
		terminals = [][]string{{"wt.exe"}, {"cmd.exe", "/c", "start", "cmd.exe", "/k"}}
	}
	for _, term := range terminals {
		cmd := exec.Command(term[0], append(append(term[1:], "ssh"), args...)...)
		if cmd.Start() == nil {
			go func() {
				defer diag.Catch()
				if err := cmd.Wait(); err != nil {
					diag.Warn(diag.Terminal, err)
				}
			}()
			return nil
		}
	}
	return i18n.Error("ssh.unavailable")
}
