package core

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/hex"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"flitkin/internal/api"
)

func TestNearbyPhoneInvitation(t *testing.T) {
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	n := &net.IPNet{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(8, 32)}
	i, err := d.invite(n)
	must(t, err)
	defer i.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	start := make(chan api.Invite, 8)
	done := make(chan error, 1)
	requests := make(chan string, 1)
	go func() {
		_, err := (&Engine{d: d}).localPair(ctx, i, true, requests, func(v api.Invite) { start <- v }, nil)
		done <- err
	}()
	var inv api.Invite
	select {
	case inv = <-start:
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	connect := func() *tls.Conn {
		t.Helper()
		c, err := tls.Dial("tcp", i.Addr().String(), &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13, NextProtos: []string{"flitkin-phone-discover/1"}})
		must(t, err)
		t.Cleanup(func() { c.Close() })
		c.SetDeadline(time.Now().Add(5 * time.Second))
		return c
	}
	reject := func(frame []byte) {
		t.Helper()
		c := connect()
		_, err := c.Write(frame)
		must(t, err)
		var buf [1]byte
		if _, err = c.Read(buf[:]); err == nil || os.IsTimeout(err) {
			t.Fatal("discovery did not reject invalid phone", err)
		}
	}
	const id = "0123456789abcdef0123456789abcdef"
	frame, err := hex.DecodeString(inv.LocalID + id + "00")
	must(t, err)
	stale := bytes.Clone(frame)
	stale[0] ^= 1
	reject(stale)
	reject(append(bytes.Clone(frame[:44]), 2))
	reject(append(append(bytes.Clone(frame[:44]), 1), make([]byte, 32)...))
	c := connect()
	cs := c.ConnectionState()
	proof, err := cs.ExportKeyingMaterial(bleExporter, i.bleChallenge, 32)
	must(t, err)
	_, err = c.Write(append(append(bytes.Clone(frame[:44]), 1), proof...))
	must(t, err)
	var b [1]byte
	_, err = io.ReadFull(c, b[:])
	must(t, err)
	if b[0] != 0 {
		t.Fatal("unsolicited request")
	}
	_, err = c.Write(b[:])
	must(t, err)
	select {
	case v := <-start:
		if len(v.Candidates) != 1 || v.Candidates[0].ID != id {
			t.Fatal("missing phone", v.Candidates)
		}
	case <-ctx.Done():
		t.Fatal("phone did not appear")
	}
	reject(frame)
	requests <- id
	_, err = io.ReadFull(c, b[:])
	must(t, err)
	if b[0] != 1 {
		t.Fatal("missing phone request")
	}
	_, err = c.Write(b[:])
	must(t, err)
	select {
	case v := <-start:
		if len(v.Candidates) != 1 || !v.Candidates[0].Requested || !v.Candidates[0].Phone.IsValid() {
			t.Fatal("request not acknowledged", v.Candidates)
		}
	case <-ctx.Done():
		t.Fatal("missing confirmation")
	}
	_, err = c.Write([]byte{2})
	must(t, err)
	select {
	case v := <-start:
		if len(v.Candidates) != 0 || v.Code != inv.Code || v.LocalID != inv.LocalID {
			t.Fatal("stale phone or changed invitation", v.Candidates)
		}
	case <-ctx.Done():
		t.Fatal("phone outlived its connection")
	}
	cancel()
	<-done
	if peers, err := d.devices(); err != nil || len(peers) != 0 {
		t.Fatal("discovery saved a pairing", err)
	}
}

func TestPhoneDiscoveryStopsAtExpiry(t *testing.T) {
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	i, err := d.invite(&net.IPNet{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(8, 32)})
	must(t, err)
	defer i.Close()
	i.phones = &phoneDiscovery{localID: fixtureID}
	i.until = time.Now().Add(time.Second)
	i.stopDiscovery = func() {}
	done := make(chan error, 1)
	go func() {
		_, err := d.pair(t.Context(), i, func(context.Context, string, string) api.PairDecision {
			t.Error("discovery reached the approval flow")
			return api.PairDecision{}
		})
		done <- err
	}()
	config := &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS13, NextProtos: []string{phoneDiscoveryALPN}}
	c, err := tls.Dial("tcp", i.Addr().String(), config)
	must(t, err)
	defer c.Close()
	c.SetDeadline(i.until.Add(2 * time.Second))
	id, err := hex.DecodeString(fixtureID)
	must(t, err)
	_, err = c.Write(append(id, make([]byte, 17)...))
	must(t, err)
	var b [1]byte
	_, err = io.ReadFull(c, b[:])
	must(t, err)
	_, err = c.Write(b[:])
	must(t, err)
	if _, err = c.Read(b[:]); err == nil || os.IsTimeout(err) {
		t.Fatal("phone remained visible after expiry", err)
	}
	select {
	case err := <-done:
		if err == nil || len(i.phones.appendTo(nil)) != 0 {
			t.Fatal("phone outlived invitation")
		}
	case <-time.After(time.Second):
		t.Fatal("phone blocked invitation cleanup")
	}
}

func TestInteropPhoneDiscovery(t *testing.T) {
	if os.Getenv("FLITKIN_INTEROP") != "1" {
		t.Skip("set FLITKIN_INTEROP=1 with the Android SDK")
	}
	d, err := loadDesktop(t.TempDir())
	must(t, err)
	i, err := d.invite(&net.IPNet{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(8, 32)})
	must(t, err)
	defer i.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	requests := make(chan string, 1)
	invite := make(chan string, 1)
	done := make(chan error, 1)
	confirmed := false
	go func() {
		_, err := (&Engine{d: d}).localPair(ctx, i, false, requests, func(v api.Invite) {
			if len(v.Candidates) == 0 {
				select {
				case invite <- v.LocalID:
				default:
				}
			}
			for _, candidate := range v.Candidates {
				if candidate.ID == "abcdef0102030405060708090a0b0c0d" && candidate.Phone.IsLoopback() {
					if candidate.Requested {
						confirmed = true
					} else {
						requests <- candidate.ID
					}
				}
			}
		}, nil)
		done <- err
	}()
	var id string
	select {
	case id = <-invite:
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cmd := exec.CommandContext(ctx, "./gradlew", "testDebugUnitTest", "--tests", "*PairingTest.interopPhoneDiscovery", "--rerun")
	cmd.Dir = "../../../android"
	cmd.Env = append(os.Environ(), "FLITKIN_PHONE_DISCOVERY="+id+","+strconv.Itoa(i.Addr().(*net.TCPAddr).Port))
	log, err := cmd.CombinedOutput()
	cancel()
	<-done
	if err != nil || !confirmed {
		t.Fatalf("phone invitation acknowledged=%t, JVM %v %s", confirmed, err, log)
	}
}
