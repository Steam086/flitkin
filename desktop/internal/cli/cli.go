package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/i18n"
	"flitkin/internal/ipc"
)

type result map[string]any
type command struct {
	ctx   context.Context
	in    io.Reader
	log   io.Writer
	tty   bool
	flags map[string]string
	args  []string
	api.Service
	state api.Snapshot
	out   result
}

func usage() error { return api.Fail("INVALID_ARGUMENT", i18n.Text("cli.usage")) }

func MachineOutput(args []string) bool {
	for _, arg := range args {
		switch arg {
		case "--":
			return false
		case "--json":
			return true
		}
	}
	return false
}

func LanguageOverride(args []string) (i18n.Locale, bool, error) {
	valueFlags := strings.Fields(values)
	var locale i18n.Locale
	found := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		k, flag := strings.CutPrefix(a, "--")
		if !flag {
			continue
		}
		key, v, set := strings.Cut(k, "=")
		if key != "lang" && key != "language" {
			if !set && slices.Contains(valueFlags, key) && i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
				i++
			}
			continue
		}
		if found {
			return "", false, usage()
		}
		if !set {
			i++
			if i == len(args) || strings.HasPrefix(args[i], "--") {
				return "", false, usage()
			}
			v = args[i]
		}
		if v == "" {
			return "", false, usage()
		}
		parsed, ok := i18n.ParseLocale(v)
		if !ok {
			return "", false, api.Fail("INVALID_ARGUMENT", i18n.Text("cli.invalidLanguage", v))
		}
		locale, found = parsed, true
	}
	return locale, found, nil
}

func Run(ctx context.Context, args []string, in io.Reader, out, log io.Writer, tty bool) int {
	override, hasLang, langErr := LanguageOverride(args)
	if hasLang && langErr == nil {
		prev := i18n.Language()
		i18n.SetLanguage(override)
		defer i18n.SetLanguage(prev)
	}
	c := &command{ctx: ctx, in: in, log: log, tty: tty, flags: map[string]string{}, out: result{"schema_version": 1}}
	err := c.parse(args)
	if langErr != nil {
		err = langErr
	}
	machine := MachineOutput(args)
	c.tty = tty && !machine && !c.has("non-interactive")
	if err == nil {
		err = c.run()
	}
	code := 0
	if err != nil {
		diag.Warn(diag.Command, err)
		code = 1
		if api.Code(err) == "INVALID_ARGUMENT" {
			code = 2
		}
		msg := i18n.Display(err.Error())
		if code == 2 {
			hint := ""
			if len(c.args) > 0 {
				hint = commandLines(c.args[0], c.args[0] == "remote")
			}
			if hint == "" {
				hint = "flitkin --help"
			}
			if machine {
				c.out["hint"] = hint
			} else {
				msg += "\n" + hint
			}
		}
		if machine {
			c.out["error"] = result{"code": api.Code(err), "message": msg}
		} else {
			fmt.Fprintf(log, "%s: %s\n", api.Code(err), msg)
		}
	}
	if machine {
		if failure := json.NewEncoder(out).Encode(c.out); failure != nil {
			diag.Warn(diag.Command, failure)
			return 1
		}
	} else {
		delete(c.out, "schema_version")
		if msg, ok := c.out["help"]; ok {
			fmt.Fprintln(out, msg)
		} else if len(c.out) > 0 {
			printResult(out, c.out)
		}
	}
	return code
}

const values = "timeout files-from name ip access ttl tree-hash lang language icon search direction status os type limit"

func (c *command) parse(args []string) error {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			c.args = append(c.args, args[i+1:]...)
			break
		}
		if a == "-h" {
			a = "--help"
		}
		k, flag := strings.CutPrefix(a, "--")
		if !flag {
			c.args = append(c.args, a)
			continue
		}
		key, v, set := strings.Cut(k, "=")
		if c.has(key) {
			return usage()
		}
		if slices.Contains(strings.Fields(values), key) {
			if !set {
				i++
				if i == len(args) || strings.HasPrefix(args[i], "--") {
					return usage()
				}
				v = args[i]
			}
			if v == "" {
				return usage()
			}
		} else if set {
			return usage()
		}
		c.flags[key] = v
	}
	if len(c.args) == 0 && c.has("version") {
		delete(c.flags, "version")
		c.args = []string{"version"}
	}
	return nil
}
func (c *command) has(k string) bool { _, ok := c.flags[k]; return ok }
func (c *command) valid(min, max int, flags ...string) bool {
	for k := range c.flags {
		if k != "json" && k != "non-interactive" && k != "lang" && k != "language" && !slices.Contains(flags, k) {
			return false
		}
	}
	return len(c.args) >= min && len(c.args) <= max
}
func (c *command) require(cap string) error {
	if c.state.IPCVersion != 1 || !slices.Contains(c.state.Capabilities, cap) {
		return api.Fail("UNSUPPORTED_CAPABILITY", i18n.Text("daemon.upgradeCapability", cap))
	}
	return nil
}

func commandLines(cmd string, notes bool) string {
	var lines []string
	for _, line := range strings.Split(i18n.Text("cli.help"), "\n")[1:] {
		name, _, _ := strings.Cut(strings.TrimSpace(line), " ")
		if name == cmd || notes && name == cmd+":" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

func (c *command) run() error {
	a := c.args
	if c.has("help") || c.valid(0, 0) || len(a) > 0 && a[0] == "help" {
		if len(a) > 0 && a[0] == "help" {
			a = a[1:]
		}
		help := i18n.Text("cli.help")
		switch {
		case len(a) == 0:
		case a[0] == "pair":
			help = i18n.Text("cli.pairHelp")
		default:
			lines := commandLines(a[0], true)
			if lines == "" {
				return usage()
			}
			header, _, _ := strings.Cut(help, "\n")
			help = header + "\n" + lines
		}
		c.out["help"] = help
		return nil
	}
	if len(a) == 0 {
		return usage()
	}
	if c.has("nearby") && (a[0] != "pair" || !(c.valid(1, 1, "nearby", "ip") || c.valid(2, 2, "nearby", "ip") && a[1] == "join")) {
		return api.Fail("INVALID_ARGUMENT", i18n.Text("cli.nearbyUsage"))
	}
	if a[0] == "devices" {
		os := c.flags["os"]
		if !c.valid(1, 1, "online", "os", "type") || os != "" && os != "unknown" && platforms[os] == "" ||
			!slices.Contains([]string{"", "mobile", "computer", "unknown"}, c.flags["type"]) {
			return usage()
		}
	}
	for _, pair := range [][2]string{
		{"detach", "timeout"}, {"dry-run", "timeout"}, {"dry-run", "detach"}, {"no-wait", "wait-online"},
		{"limit", "all"}, {"lan-only", "tailscale"}, {"files-from", "name"}, {"tree-hash", "dry-run"},
	} {
		if c.has(pair[0]) && c.has(pair[1]) {
			return api.Fail("INVALID_ARGUMENT", i18n.Text("cli.conflict", pair[0], pair[1]))
		}
	}
	localVersion := a[0] == "version" && c.valid(1, 1)
	if localVersion {
		c.out["version"] = api.Version
	}
	if c.Service == nil {
		dir, err := ipc.ConfigDir()
		if err == nil {
			c.Service, err = ipc.New(dir)
		}
		if err != nil {
			if localVersion {
				return nil
			}
			return api.Fail("DAEMON_UNAVAILABLE", err.Error())
		}
	}
	waiting := len(a) == 3 && a[0] == "job" && a[1] == "wait"
	if waiting {
		timeout, err := c.timeout()
		if err != nil {
			return err
		}
		c.out["job_id"] = a[2]
		if timeout > 0 {
			var cancel context.CancelFunc
			c.ctx, cancel = context.WithTimeout(c.ctx, timeout)
			defer cancel()
		}
	}
	s, err := api.ReadSnapshot(c.ctx, c.Service)
	if waiting && c.ctx.Err() != nil {
		return waitError(c.ctx.Err())
	}
	c.state = s
	if localVersion {
		if err == nil {
			c.versionInfo()
		}
		return nil
	}
	if err != nil {
		return api.Fail("DAEMON_UNAVAILABLE", i18n.Text("daemon.unavailable"))
	}
	switch a[0] {
	case "stats":
		if !c.valid(1, 1) {
			return usage()
		}
		if err := c.require(api.ScanStats); err != nil {
			return err
		}
		service, ok := c.Service.(api.StatsService)
		if !ok {
			return api.Fail("UNSUPPORTED_CAPABILITY", i18n.Text("cli.upgrade"))
		}
		stats, err := service.Stats()
		if err != nil {
			return err
		}
		c.out["stats"] = stats
	case "share":
		return c.share()
	case "clipboard":
		return c.clipboard()
	case "rename", "tail-address", "rediscover":
		return c.manageDevice()
	case "lan-address":
		if err := c.require(api.ComputerLAN); err != nil {
			return err
		}
		if !c.valid(2, 3) {
			return usage()
		}
		d, err := c.device(a[1])
		if err != nil {
			return err
		}
		if len(a) == 3 {
			return c.receipt(c.SetComputerLAN(c.ctx, d.Pin, a[2]), "updated", d.Pin, "")
		}
		addr := s.States[d.Pin].LANEndpoint
		if addr == "" {
			return api.Fail("UNAVAILABLE", i18n.Text("cli.noListener"))
		}
		c.out["endpoint"] = addr
	case "pair", "trust", "forget", "route":
		return c.pairing()
	case "inbox":
		return c.inbox()
	case "remote":
		return c.remote()
	case "folder":
		return c.folder()
	case "send", "jobs", "job":
		if err := c.require("jobs"); err != nil {
			return err
		}
		return c.jobs()
	case "status":
		if !c.valid(1, 1) {
			return usage()
		}
		c.versionInfo()
		c.out["local_pin"], c.out["pid"], c.out["job_id"] = s.LocalPin, s.PID, s.Running
		c.out["devices"] = len(s.Devices)
		c.out["inbox"] = s.Inbox
		c.out["clipboard_available"] = s.ClipboardAvailable
		if s.IPCVersion == 1 && slices.Contains(s.Capabilities, api.TailAuto) {
			c.out["tail_available"] = s.TailAvailable
		}
	case "devices":
		c.out["devices"] = c.deviceList()
	case "history":
		return c.history()
	case "reconnect", "ping", "diagnose":
		if !c.valid(2, 2, "tailscale") || a[0] != "diagnose" && c.has("tailscale") {
			return usage()
		}
		d, err := c.device(a[1])
		if err != nil {
			return err
		}
		c.out["pin"] = d.Pin
		if a[0] == "reconnect" {
			if err := c.Reconnect(d.Pin); err != nil {
				return err
			}
			c.out["status"] = "reconnect_requested"
			if c.tailHints() {
				fmt.Fprintf(c.log, "%s: %s\n", i18n.Text("route.preference"), policyLabel(d.Policy))
				if d.Policy == "" {
					fmt.Fprintln(c.log, i18n.Text("cliTail.testLAN", d.Pin))
				} else {
					c.printTailSetup(d)
					if d.Manual {
						fmt.Fprintln(c.log, i18n.Text("cliTail.test", d.Pin))
					}
				}
			}
			return nil
		}
		if a[0] == "diagnose" {
			state := c.state.States[d.Pin]
			c.out["lan_peer"], c.out["tail_peer"] = state.LANPeer, state.TailPeer
			c.out["policy"] = map[string]string{"": "lan", "auto": "auto", "tail": "tail"}[d.Policy]
			if state.LANEndpoint != "" {
				c.out["lan_listener"] = state.LANEndpoint
			}
			if state.LANEvent != nil {
				c.out["lan_event"] = state.LANEvent
			}
			if state.Sending != "" {
				c.out["sending"] = route(state.Sending)
			}
			if state.Receiving != "" {
				c.out["receiving"] = route(state.Receiving)
			}
		}
		if a[0] == "ping" {
			if err = c.Probe(c.ctx, d.Pin); err == nil {
				c.out["status"] = "reachable"
			}
			return err
		}
		tail := c.has("tailscale")
		sample, err := c.Diagnose(c.ctx, d.Pin, tail)
		if err != nil {
			if tail && c.tailHints() {
				c.printTailSetup(d)
			}
			return err
		}
		c.out["sample"] = c.diagnosticOutput(sample)
		if c.tty {
			via := i18n.Text("route.lan")
			if tail {
				via = "Tailscale"
			}
			fmt.Fprintln(c.log, i18n.Text("cliTail.verified", via))
		}
	case "alias":
		if err := c.require("aliases"); err != nil {
			return err
		}
		switch {
		case c.valid(2, 2) && a[1] == "list":
			if s.Aliases == nil {
				s.Aliases = map[string]string{}
			}
			c.out["aliases"] = s.Aliases
		case c.valid(3, 3) && a[1] == "remove":
			return c.receipt(c.SetAlias(a[2], ""), "removed", s.Aliases[a[2]], a[2])
		case c.valid(4, 4) && a[1] == "set":
			if strings.HasPrefix(a[2], "@") {
				return api.Fail("INVALID_ARGUMENT", i18n.Text("cli.reservedAlias"))
			}
			d, err := c.device(a[3])
			if err != nil {
				return err
			}
			return c.receipt(c.SetAlias(a[2], d.Pin), "set", d.Pin, a[2])
		default:
			return usage()
		}
	default:
		return usage()
	}
	return nil
}

func (c *command) versionInfo() {
	c.out["daemon_version"] = c.state.Version
	c.out["ipc_version"] = c.state.IPCVersion
	c.out["capabilities"] = c.state.Capabilities
}

func (c *command) receipt(err error, status, pin, id string) error {
	if err != nil {
		return err
	}
	c.out["status"] = status
	if pin != "" {
		c.out["pin"] = pin
	}
	if id != "" {
		c.out["id"] = id
	}
	return nil
}
