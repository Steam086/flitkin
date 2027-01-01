package core

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/hex"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"flitkin/internal/api"
)

func TestInteropAndroidTailPair(t *testing.T) {
	root, env, e, phone, listener := tailInteropFixture(t)
	must(t, e.Forget(phone.Pin))
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "./gradlew", "testDebugUnitTest", "--tests", "*TailPairTest.interop", "--rerun")
	cmd.Dir = "../../../android"
	cmd.Env = append(env, "FLITKIN_TAIL_PAIR_FIXTURE="+root)
	var log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &log, &log
	must(t, cmd.Start())
	done := make(chan error, 1)
	go func() { done <- cmd.Wait(); listener.Close() }()
	accept := func() net.Conn {
		c, err := listener.Accept()
		if err != nil {
			t.Fatalf("JVM %v: %s", <-done, log.String())
		}
		return c
	}
	conn := tls.Server(accept(), &tls.Config{
		Certificates: []tls.Certificate{e.d.cert}, ClientAuth: tls.RequireAnyClientCert,
		MinVersion: tls.VersionTLS13, NextProtos: []string{tailPairALPN},
	})
	defer conn.Close()
	must(t, conn.SetDeadline(time.Now().Add(15*time.Second)))
	must(t, conn.HandshakeContext(ctx))
	cs := conn.ConnectionState()
	if cs.NegotiatedProtocol != tailPairALPN || fingerprint(cs.PeerCertificates[0].Raw) != phone.Pin {
		t.Fatal("wrong phone or protocol")
	}
	host := fingerprint(e.d.cert.Certificate[0])
	code, _, err := tailPairKeys(cs, host, phone.Pin)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(root, "code"), []byte(code), 0600))
	// JDK 17 has no exporter. Supply it only on this mutually authenticated loopback fixture.
	key, err := cs.ExportKeyingMaterial(tailPairExporter, []byte(host+phone.Pin), 32)
	must(t, err)
	_, err = conn.Write(key)
	must(t, err)
	h := e.tailHub()
	h.mu.Lock()
	h.always = true
	h.statusCmd = func(context.Context) ([]byte, error) { return nil, errTailCLIMissing }
	h.mu.Unlock()
	e.OnTailPairRequest(func(req api.TailPairRequest) {
		if err := e.DecideTailPair(req.ID, code, req.Name == "Android" && req.Code == code); err != nil {
			t.Error(err)
		}
	})
	e.serveTailHandshake(conn, h, net.ParseIP("100.64.0.17"))
	conn.Close()
	e.serveTail(accept())
	if err := <-done; err != nil {
		t.Fatalf("JVM %v: %s", err, log.String())
	}
	peer, err := e.d.readPair(phone.Pin)
	must(t, err)
	discovery, err := os.ReadFile(filepath.Join(root, "discovery"))
	must(t, err)
	if peer.isComputer() || peer.Policy != "auto" || len(discovery) != 32 || peer.Discovery != hex.EncodeToString(discovery) {
		t.Fatal("pair identity, route or LAN discovery mismatch")
	}
}
