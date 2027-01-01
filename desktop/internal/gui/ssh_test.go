package gui

import (
	"context"
	"runtime"
	"strings"
	"testing"
)

func TestSystemSSHWithEmptyPath(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS system SSH")
	}
	t.Setenv("PATH", t.TempDir())
	if err := checkSSH(); err != nil {
		t.Fatal(err)
	}
}

func TestSSHCommand(t *testing.T) {
	p := device{Manual: true, Policy: "auto"}
	both := presence{online: true, lan: "192.168.1.2", tail: "100.64.0.2"}
	v := sshDialog{user: "dev-user", port: "2222"}
	expect := func(status presence, want string) {
		t.Helper()
		args, _, err := v.args(p, status)
		if want == "" {
			if err == nil {
				t.Fatal("unexpected command", args)
			}
			return
		}
		if err != nil || strings.Join(args, " ") != want {
			t.Fatal(args, err)
		}
	}
	expect(both, "-p 2222 dev-user@192.168.1.2")
	expect(presence{online: true, tail: both.tail}, "-p 2222 dev-user@100.64.0.2")
	v.preferTail = true
	expect(both, "-p 2222 dev-user@100.64.0.2")
	v = sshDialog{}
	p.Policy = "tail"
	expect(both, both.tail)
	expect(presence{online: true, lan: both.lan}, "")
	p.Policy = ""
	expect(both, both.lan)
	expect(presence{online: true, tail: both.tail}, "")
	expect(presence{online: true, lan: "2001:db8::1"}, "2001:db8::1")
	expect(presence{online: true, lan: "fe80::1%en0"}, "")
	expect(presence{online: true, lan: "-oProxyCommand=anything"}, "")
	expect(presence{lan: both.lan}, "")
	for _, user := range []string{"-o", "a b", "a;b", "a@host", "x\n", "$(cmd)"} {
		v.user = user
		expect(both, "")
	}
	for _, port := range []string{"0", "65536", "22 -v", "-1"} {
		v = sshDialog{port: port}
		expect(both, "")
	}
	for _, alias := range []string{"-o", "a b", "$x", "foo;id", "user@host"} {
		v = sshDialog{alias: alias}
		expect(both, "")
	}
	v = sshDialog{alias: "fedora"}
	expect(presence{}, "fedora")
	p.Expires = 1
	expect(both, "")
	p = device{}
	expect(both, "")
}

func TestComputerRouteSheet(t *testing.T) {
	s, v := dropPanel(t)
	p := &s.list[0]
	p.Manual = true
	s.states[p.Pin] = presence{online: true, lan: "192.168.1.2", tail: "100.64.0.2"}
	s.d.(*fakeService).list = append([]device{}, s.list...)
	var got string
	s.writeText = func(command string) error { got = command; return nil }
	v.Frame()
	must(t, v.Click("连接方式"))
	must(t, v.Click("自动"))
	must(t, v.Click("网络详情"))
	must(t, v.Click("SSH 连接"))
	must(t, v.Click("复制命令"))
	if got != "ssh 192.168.1.2" {
		t.Fatal(got)
	}
	must(t, v.Click("本次 SSH 使用 Tailscale"))
	must(t, v.Click("复制命令"))
	if got != "ssh 100.64.0.2" {
		t.Fatal(got)
	}
	s.ssh.alias = "fedora"
	v.Frame()
	must(t, v.Click("复制命令"))
	if got != "ssh fedora" {
		t.Fatal(got)
	}
	must(t, v.Click("返回"))
	must(t, v.Click("网络详情"))
	must(t, v.Click("仅 Tailscale"))
	must(t, v.Click("连接诊断"))
	must(t, v.Click("测试 Tailscale"))
	if !v.HasText("Tailscale  直连 · 往返 7.2 ms") {
		t.Fatal(v.Texts())
	}
	must(t, v.Click("返回连接方式"))
	must(t, v.Click("返回设备"))
	p.Expires = 1
	p.Policy = ""
	v.Frame()
	must(t, v.Click("连接方式"))
	must(t, v.Click("网络详情"))
	if v.HasText("SSH 连接") || v.HasText("连接偏好") {
		t.Fatal("temporary peer offered remote access")
	}
}

func TestTerminalLaunchAfterShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := launchSSH(ctx, nil); err != context.Canceled {
		t.Fatal(err)
	}
}
