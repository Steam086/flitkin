#!/usr/bin/env python3
"""Verify the Compose deployment with two temporary identities, without a radio."""
import contextlib
import json
import os
from pathlib import Path
import re
import secrets
import select
import subprocess
import tempfile
import time

ROOT = Path(__file__).resolve().parents[1]
HOME = "/home/flitkin"


def run(*args):
    return subprocess.check_output(args, cwd=ROOT, timeout=60, text=True).strip()


def cli(container, *args):
    return json.loads(run("docker", "exec", container, "flitkin", "--json", *args))


def ready(container, command="status"):
    for _ in range(40):
        try:
            status = cli(container, command)
            if command == "status" or status["devices"] and status["devices"][0]["online"]:
                return status
        except subprocess.CalledProcessError:
            pass
        time.sleep(0.25)
    raise RuntimeError(f"Timed out waiting for {command}")


@contextlib.contextmanager
def terminal(container, *args, exit_code=0):
    # Keep pairing codes in a private PTY, out of argv and test logs.
    master, slave = os.openpty()
    proc = subprocess.Popen(["docker", "exec", "-it", container, "flitkin", "--lang", "en", *args],
                            stdin=slave, stdout=slave, stderr=slave)
    os.close(slave)

    def expect(pattern):
        data = b""
        deadline = time.monotonic() + 15
        while select.select([master], [], [], max(0, deadline - time.monotonic()))[0]:
            data += os.read(master, 4096)
            match = re.search(pattern, data)
            if match:
                return match
        raise RuntimeError(f"Timed out waiting for {args[0]} prompt")

    def send(value):
        os.write(master, value + b"\n")

    try:
        yield expect, send
        if proc.wait(timeout=15) != exit_code:
            raise RuntimeError(f"{args[0]} failed")
    finally:
        os.close(master)
        if proc.poll() is None:
            proc.kill()
            proc.wait()


def pair(server, peer, ip):
    with terminal(server, "pair", "--qr", "--ip", ip) as (invite, accept):
        match = invite(rb"LAN address (\S+)  Port (\d+)  Pairing code (\d{6})")
        address, port, code = match.groups()
        assert address == ip.encode() and "█".encode() in match.string
        with terminal(peer, "pair", "join") as (join, answer):
            join(b"six-digit-code")
            answer(address + b":" + port + b"#" + code)
            verify = rb"verification code (\d{6})"
            first = invite(verify)[1]
            second = join(verify)[1]
            if first != second:
                raise RuntimeError("Pairing verification codes differ")
            accept(first)
            answer(second)
            invite(b"trusted")
            join(b"trusted")
            accept(b"trusted")
            answer(b"trusted")


def check_bluez_proxy(root):
    proxy = root / "xdg-dbus-proxy"
    proxy.write_text('#!/bin/sh\nprintf "%s\\n" "$@"\n')
    proxy.chmod(0o700)
    env = dict(os.environ, PATH=f"{root}:{os.environ['PATH']}", XDG_RUNTIME_DIR=str(root))
    args = subprocess.check_output([ROOT / "docker/bluez-proxy.sh"], env=env, text=True).splitlines()
    assert "--filter" in args and "--talk=org.bluez" not in args
    for method in ("Adapter1.ConnectDevice", "Bearer.LE1.Connect", "Bearer.LE1.Disconnect",
                   "Device1.Connect", "Device1.Disconnect"):
        assert f"--call=org.bluez=org.bluez.{method}" in args, method


def smoke(root, cleanup):
    server_home, peer_home = root / "server", root / "peer"
    server_home.mkdir(mode=0o700)
    peer_home.mkdir(mode=0o700)
    uid, gid = str(os.getuid()), str(os.getgid())
    os.environ.update(FLITKIN_UID=uid, FLITKIN_GID=gid, FLITKIN_HOME=str(server_home),
                      XDG_RUNTIME_DIR=str(root))
    project = "flitkin-smoke-" + secrets.token_hex(6)
    compose = ["docker", "compose", "-p", project, "-f", "docker/compose.yaml"]
    ble = [*compose, "-f", "docker/compose.bluetooth.yaml"]
    cleanup.callback(run, *compose, "down", "--rmi", "local")
    run(*compose, "up", "-d", "--build")
    server = run(*compose, "ps", "-q", "flitkin")
    initial = ready(server)
    assert "pair-ble" not in initial["capabilities"] and initial["devices"] == 0
    assert initial["inbox"] == HOME + "/Downloads/FlitKin"
    assert (server_home / ".config/FlitKin/identity.pem").stat().st_mode & 0o077 == 0
    info = json.loads(run("docker", "inspect", server))[0]
    assert info["HostConfig"]["NetworkMode"] == "host" and not info["HostConfig"]["Privileged"]
    assert info["Config"]["User"] == f"{uid}:{gid}" and len(info["Mounts"]) == 1

    # A separate bridge supplies an isolated LAN and a real interface on the host.
    network = run("docker", "network", "create", "--internal", project)
    cleanup.callback(run, "docker", "network", "rm", network)
    ip = json.loads(run("docker", "network", "inspect", network))[0]["IPAM"]["Config"][0]["Gateway"]
    peer = run("docker", "run", "-d", "--rm", "--network", network, "--hostname", "fixture",
               "--user", f"{uid}:{gid}", "--cap-drop", "ALL", "--read-only",
               "-v", f"{peer_home}:{HOME}:Z", info["Image"])
    cleanup.callback(run, "docker", "stop", peer)
    other = ready(peer)
    pair(server, peer, ip)
    assert ready(server, "devices")["devices"][0]["pin"] == other["local_pin"]
    assert ready(peer, "devices")["devices"][0]["pin"] == initial["local_pin"]
    for sender, name, source, dest in [(server, "fixture", server_home, peer_home),
                                        (peer, "flitkin", peer_home, server_home)]:
        filename = name + ".txt"
        (source / filename).write_text(name)
        cli(sender, "send", name, filename, "--timeout", "15s")
        assert (dest / "Downloads/FlitKin" / filename).read_text() == name
    (server_home / "reports").mkdir()
    (server_home / "reports/notes.txt").write_text("test")
    with terminal(server, "folder", "grant", "fixture", "reports") as (prompt, send):
        prompt(b"Type yes to confirm")
        send(b"yes")
    assert cli(peer, "remote", "ls", "flitkin:/reports")["items"][0]["name"] == "notes.txt"

    # Recreate with an unavailable proxy. Existing LAN connections must recover.
    (root / "flitkin-bluez").mkdir(mode=0o700)
    run(*ble, "up", "-d", "--force-recreate", "--no-build")
    replacement = run(*ble, "ps", "-q", "flitkin")
    assert replacement != server and ready(replacement)["local_pin"] == initial["local_pin"]
    with terminal(replacement, "pair", "--nearby", "--ip", ip, exit_code=1) as (prompt, send):
        prompt(b"LAN discovery is still available")
        send(b"\x03")
        prompt(b"CANCELLED")
    assert ready(replacement, "devices")["devices"][0]["pin"] == other["local_pin"]
    assert (server_home / "Downloads/FlitKin/flitkin.txt").read_text() == "flitkin"
    assert cli(peer, "remote", "ls", "flitkin:/reports")["items"][0]["name"] == "notes.txt"


if __name__ == "__main__":
    if os.getuid() == 0:
        raise SystemExit("Run this test as a regular Docker user")
    with tempfile.TemporaryDirectory() as path:
        check_bluez_proxy(Path(path))
    with tempfile.TemporaryDirectory() as path, contextlib.ExitStack() as cleanup:
        smoke(Path(path), cleanup)
    print("Docker pairing, two-way transfer, sharing and recreation passed")
