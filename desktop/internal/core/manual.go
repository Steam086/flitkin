package core

import (
	"context"
	"crypto/hmac"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

const manualALPN = "flitkin-pair/1"
const phoneALPN = "flitkin-phone-pair/1"

type manualKeys struct {
	join, invite     []byte
	check, discovery string
}

func (d *desktop) manualKeys(c *tls.Conn, code string, inviting bool) (manualKeys, error) {
	cs := c.ConnectionState()
	if (cs.NegotiatedProtocol != manualALPN && cs.NegotiatedProtocol != phoneALPN && cs.NegotiatedProtocol != blePhoneALPN) || len(cs.PeerCertificates) != 1 {
		return manualKeys{}, errors.New(i18n.Wire("pair.updateManual"))
	}
	host, guest := fingerprint(d.cert.Certificate[0]), fingerprint(cs.PeerCertificates[0].Raw)
	if host == guest {
		return manualKeys{}, errors.New(i18n.Wire("pair.self"))
	}
	if !inviting {
		host, guest = guest, host
	}
	key, err := cs.ExportKeyingMaterial("EXPORTER-FlitKin-pair-v1", []byte(host+guest), 32)
	if err != nil {
		return manualKeys{}, err
	}
	return manualKeys{
		join: tag(key, "join", []byte(code)), invite: tag(key, "invite", []byte(code)),
		discovery: hex.EncodeToString(tag(key, "FlitKin/5/computer-discovery")),
		check:     fmt.Sprintf("%06d", binary.BigEndian.Uint64(tag(key, "check"))%1000000),
	}, nil
}

func sendIdentity(c net.Conn, proof []byte) error {
	name := localName()
	_, err := c.Write(append(append(proof, byte(len(name))), name...))
	return err
}

var errPairCanceled = errors.New(i18n.Wire("pair.canceled"))

func confirmFailure(ctx context.Context, cause error) error {
	reason := "user_cancelled"
	var timeout net.Error
	switch {
	case ctx.Err() != nil:
		cause = ctx.Err()
		reason = "cancelled"
		if errors.Is(cause, context.DeadlineExceeded) {
			reason = "timeout"
		}
	case errors.As(cause, &timeout) && timeout.Timeout():
		reason = "timeout"
	case cause != nil:
		reason = "transport"
	}
	return transferProblem("confirm", reason, errPairCanceled, cause)
}

func readPairApproval(ctx context.Context, c net.Conn) error {
	var reply [1]byte
	if _, err := io.ReadFull(c, reply[:]); err != nil || ctx.Err() != nil {
		return confirmFailure(ctx, err)
	}
	if reply[0] != 1 {
		return transferProblem("confirm", "protocol_mismatch", errPairCanceled, nil)
	}
	return nil
}

func approveManual(ctx context.Context, c net.Conn, peer *device, check string, confirm approval) error {
	deadline, _ := ctx.Deadline()
	c.SetDeadline(deadline)
	wait, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	remote := make(chan error, 1)
	go func() {
		defer diag.Catch()
		err := readPairApproval(ctx, c)
		if err != nil {
			stop(err)
		}
		remote <- err
	}()
	choice := confirm(wait, peer.Name, check)
	peer.setTrust(choice.Trusted)
	if ctx.Err() != nil {
		return confirmFailure(ctx, nil)
	}
	if wait.Err() != nil {
		return context.Cause(wait)
	}
	if !choice.Allow {
		return confirmFailure(ctx, nil)
	}
	if _, err := c.Write([]byte{1}); err != nil {
		return confirmFailure(ctx, err)
	}
	if err := <-remote; err != nil {
		return err
	}
	if ctx.Err() != nil {
		return confirmFailure(ctx, nil)
	}
	return nil
}

func pairReceipt(c net.Conn, write bool, message string) error {
	var err error
	if write {
		_, err = c.Write([]byte{1})
	}
	var b [1]byte
	if err == nil {
		_, err = io.ReadFull(c, b[:])
	}
	if err != nil {
		return transferProblem("pair_receipt", "receipt_lost", errors.New(message), err)
	}
	if b[0] != 1 {
		return transferProblem("pair_receipt", "receipt_rejected", errors.New(message), nil)
	}
	return nil
}

func (d *desktop) acceptManual(ctx context.Context, c *tls.Conn, p device, keys manualKeys, existing bool, confirm approval) (device, error) {
	p.Discovery = keys.discovery
	if err := sendIdentity(c, keys.invite); err != nil {
		return device{}, err
	}
	if err := approveManual(ctx, c, &p, keys.check, confirm); err != nil {
		return device{}, err
	}
	if err := pairReceipt(c, false, i18n.Wire("pair.notSaved")); err != nil {
		return device{}, err
	}
	saved, err := d.saveConfirmed(ctx, p, existing)
	if err == nil {
		_, err = c.Write([]byte{1})
	}
	return saved, err
}

func (d *desktop) dialLAN(ctx context.Context, ip string, port int, proto, pin string) (*channel, error) {
	candidates := routes(files.Interfaces(), []string{ip}, sameLAN)
	if len(candidates) == 0 {
		return nil, errors.New(i18n.Wire("pair.subnet"))
	}
	return d.dialPinned(ctx, candidates[0], port, proto, pin)
}

func (d *desktop) dialPinned(ctx context.Context, r route, port int, proto, pin string) (*channel, error) {
	dialer := net.Dialer{LocalAddr: &net.TCPAddr{IP: r.local}, Timeout: 4 * time.Second}
	raw, err := dialer.DialContext(ctx, "tcp", (&net.TCPAddr{IP: r.remote, Port: port}).String())
	if err != nil {
		return nil, errors.New(i18n.Wire("pair.unreachable"))
	}
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	raw.SetDeadline(time.Now().Add(5 * time.Second))
	conn := tls.Client(raw, &tls.Config{
		MinVersion: tls.VersionTLS13, NextProtos: []string{proto}, Certificates: []tls.Certificate{d.cert},
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if proto != cs.NegotiatedProtocol || len(cs.PeerCertificates) != 1 {
				return errors.New(i18n.Wire("pair.checkPort"))
			}
			if pin == "" && proto == manualALPN {
				return nil
			}
			if fingerprint(cs.PeerCertificates[0].Raw) != pin {
				return errUnknown
			}
			return nil
		},
	})
	c := &channel{Conn: conn, route: r, stop: stop}
	if err := c.HandshakeContext(ctx); err != nil {
		if ctx.Err() == nil {
			diag.Warn(diag.Handshake, err)
		}
		c.Close()
		return nil, err
	}
	return c, nil
}

func (d *desktop) join(parent context.Context, q api.JoinRequest, confirm approval) (device, error) {
	addr, err := q.Endpoint()
	if err != nil {
		return device{}, err
	}
	ctx, cancel := context.WithTimeout(parent, 120*time.Second)
	defer cancel()
	c, err := d.dialLAN(ctx, addr.Addr().String(), int(addr.Port()), manualALPN, "")
	if err != nil {
		return device{}, err
	}
	defer c.Close()
	if q.LocalID != "" {
		pin := fingerprint(c.ConnectionState().PeerCertificates[0].Raw)
		if !matchesLocalID(q.LocalID, pin) || d.paired(pin) {
			return device{}, errors.New(i18n.Wire("pair.changed"))
		}
	}
	keys, err := d.manualKeys(c.Conn, q.Code, false)
	if err != nil {
		return device{}, err
	}
	if err := sendIdentity(c, keys.join); err != nil {
		return device{}, err
	}
	var reply [33]byte
	if _, err := io.ReadFull(c, reply[:]); err != nil || !hmac.Equal(reply[:32], keys.invite) || reply[32] == 0 || reply[32] > 128 {
		return device{}, transferProblem("pair_proof", "", errors.New(i18n.Wire("pair.wrongCode")), err)
	}
	name := make([]byte, reply[32])
	if _, err := io.ReadFull(c, name); err != nil || clean(string(name)) == "" {
		return device{}, transferProblem("pair_identity", "", errors.New(i18n.Wire("pair.badName")), err)
	}
	p := device{Pin: fingerprint(c.ConnectionState().PeerCertificates[0].Raw), Name: clean(string(name)), IP: c.remote.String(), Port: int(addr.Port()), Discovery: keys.discovery}
	existing := d.paired(p.Pin)
	if err := approveManual(ctx, c.Conn, &p, keys.check, confirm); err != nil {
		return device{}, err
	}
	saved, err := d.saveConfirmed(ctx, p, existing)
	if err != nil {
		return device{}, err
	}
	return saved, pairReceipt(c, true, i18n.Wire("pair.receipt"))
}
