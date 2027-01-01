package core

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
)

type pairListener struct {
	*net.TCPListener
	local *net.IPNet
}

type invitation struct {
	pairListener
	extra         *pairListener
	bleChallenge  []byte
	stopDiscovery func()
	phones        *phoneDiscovery
	token         [32]byte
	code          string
	until         time.Time
	text          string
}

func clean(s string) string {
	s = strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, s)
	r := []rune(strings.TrimSpace(s))
	return string(r[:min(len(r), 32)])
}

func sameLAN(n *net.IPNet, peer net.IP) bool {
	if n.IP.To4() != nil {
		return n.Contains(peer) && (peer.IsPrivate() || n.IP.IsLoopback() && peer.IsLoopback())
	}
	return peer.To4() == nil && (&net.IPNet{IP: n.IP, Mask: net.CIDRMask(48, 128)}).Contains(peer)
}

func localName() string {
	host, _ := os.Hostname()
	if name := clean(host); name != "" {
		return name
	}
	return "FlitKin"
}

func randomCode() (string, error) {
	num, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", num), nil
}

func (d *desktop) invite(n *net.IPNet) (*invitation, error) {
	code, err := randomCode()
	if err != nil {
		return nil, err
	}
	l, err := net.ListenTCP("tcp", &net.TCPAddr{IP: n.IP})
	if err != nil {
		return nil, err
	}
	i := &invitation{pairListener: pairListener{l, n}, code: code, until: time.Now().Add(120 * time.Second).Truncate(time.Second)}
	rand.Read(i.token[:])
	i.text = fmt.Sprintf("FK3|%s|%s|%d|%s|%s|%d", base64.RawURLEncoding.EncodeToString([]byte(localName())), n.IP, l.Addr().(*net.TCPAddr).Port, fingerprint(d.cert.Certificate[0]), hex.EncodeToString(i.token[:]), i.until.Unix())
	return i, nil
}

func (i *invitation) addIPv6(n *net.IPNet) {
	if n == nil || i.extra != nil || i.local.IP.To4() == nil || n.IP.To4() != nil {
		return
	}
	l, err := net.ListenTCP("tcp6", &net.TCPAddr{IP: n.IP})
	if err != nil {
		return
	}
	i.extra = &pairListener{l, n}
	i.text = fmt.Sprintf("FK4|%s|%s|%d", strings.TrimPrefix(i.text, "FK3|"), n.IP, l.Addr().(*net.TCPAddr).Port)
}

func (i *invitation) Close() error {
	if i.extra != nil {
		i.extra.Close()
	}
	return i.TCPListener.Close()
}

func pairSource(local *net.IPNet, peer net.IP, qr bool) bool {
	return sameLAN(local, peer) || qr && files.CampusIPv6(local, peer)
}

type approval = api.ConfirmPair

type pairHello struct {
	conn *tls.Conn
	data [33]byte
}

func (d *desktop) readHellos(ctx context.Context, i *invitation, ready chan<- pairHello) {
	defer diag.Catch()
	defer close(ready)
	var listeners sync.WaitGroup
	limit := make(chan struct{}, 8)
	if i.extra != nil {
		listeners.Go(func() {
			defer diag.Catch()
			d.readPairListener(ctx, *i.extra, i.stopDiscovery == nil, i.bleChallenge, i.phones, limit, ready)
		})
	}
	d.readPairListener(ctx, i.pairListener, false, i.bleChallenge, i.phones, limit, ready)
	listeners.Wait()
}

func (d *desktop) readPairListener(ctx context.Context, l pairListener, qrOnly bool, challenge []byte, phones *phoneDiscovery, limit chan struct{}, ready chan<- pairHello) {
	protocols := []string{manualALPN, phoneALPN}
	if len(challenge) == 16 {
		protocols = append(protocols, blePhoneALPN)
	}
	config := &tls.Config{
		Certificates: []tls.Certificate{d.cert}, MinVersion: tls.VersionTLS13,
		ClientAuth: tls.RequireAnyClientCert, NextProtos: protocols,
	}
	if phones != nil {
		configurePhoneDiscovery(config)
	}
	var workers sync.WaitGroup
	defer workers.Wait()
	for {
		raw, err := l.AcceptTCP()
		if err != nil {
			return
		}
		peer := raw.RemoteAddr().(*net.TCPAddr).IP
		if !pairSource(l.local, peer, true) && !blePairSource(l.local, peer, challenge) {
			raw.Close()
			continue
		}
		select {
		case limit <- struct{}{}:
			workers.Go(func() {
				defer diag.Catch()
				defer func() { <-limit }()
				stop := context.AfterFunc(ctx, func() { raw.Close() })
				raw.SetDeadline(time.Now().Add(5 * time.Second))
				h := pairHello{conn: tls.Server(raw, config)}
				handshake := h.conn.HandshakeContext(ctx)
				ok := handshake == nil
				if !ok && ctx.Err() == nil {
					diag.FromContext(ctx).Warn(diag.PairVerify, handshake, diag.Detail{Stage: "handshake"})
				}
				proto := h.conn.ConnectionState().NegotiatedProtocol
				if ok && proto == phoneDiscoveryALPN {
					phone := phones.register(h.conn, l.local, challenge)
					stop()
					if phone == nil {
						raw.Close()
					} else {
						workers.Go(func() {
							defer diag.Catch()
							phones.serve(ctx, h.conn, phone)
						})
					}
					return
				}
				if ok && proto == blePhoneALPN {
					ok = !qrOnly && blePairSource(l.local, peer, challenge) && readBeaconProof(h.conn, challenge)
				} else {
					ok = ok && (!qrOnly || proto == "") && pairSource(l.local, peer, proto == "")
				}
				if ok {
					_, err := io.ReadFull(h.conn, h.data[:])
					ok = err == nil
				}
				if stop() && ok {
					select {
					case ready <- h:
						return
					case <-ctx.Done():
					}
				}
				raw.Close()
			})
		default:
			raw.Close()
		}
	}
}

func (d *desktop) pair(parent context.Context, i *invitation, confirm approval) (device, error) {
	ctx, cancel := context.WithDeadline(parent, i.until)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { i.Close() })
	defer stop()
	reading, end := context.WithCancel(ctx)
	ready := make(chan pairHello)
	go d.readHellos(reading, i, ready)
	defer func() {
		end()
		i.Close()
		for h := range ready {
			h.conn.NetConn().Close()
		}
	}()
	attempts := 5
	for h := range ready {
		conn, hello := h.conn, h.data
		raw := conn.NetConn()
		remote := raw.RemoteAddr().(*net.TCPAddr).IP
		closeConn := context.AfterFunc(ctx, func() { raw.Close() })
		var err error
		proto := conn.ConnectionState().NegotiatedProtocol
		manual := proto == manualALPN || proto == phoneALPN || proto == blePhoneALPN
		proof := i.token[:]
		var keys manualKeys
		if i.stopDiscovery != nil && !manual {
			closeConn()
			raw.Close()
			continue
		}
		if manual {
			keys, err = d.manualKeys(conn, i.code, true)
			proof = keys.join
		}
		if err != nil || subtle.ConstantTimeCompare(hello[:32], proof) != 1 || hello[32] == 0 || hello[32] > 128 {
			closeConn()
			raw.Close()
			if manual {
				attempts--
				if attempts == 0 {
					return device{}, errors.New(i18n.Wire("pair.attempts"))
				}
			}
			continue
		}
		defer closeConn()
		defer raw.Close()
		end()
		i.Close()
		if i.stopDiscovery != nil {
			i.stopDiscovery()
		}
		name := make([]byte, int(hello[32]))
		if _, err = io.ReadFull(conn, name); err != nil {
			return device{}, err
		}
		peer := device{Pin: fingerprint(conn.ConnectionState().PeerCertificates[0].Raw), Name: clean(string(name)), IP: remote.String()}
		if peer.Name == "" || peer.Pin == fingerprint(d.cert.Certificate[0]) {
			return device{}, errors.New(i18n.Wire("pair.identity"))
		}
		existing := d.paired(peer.Pin)
		if i.stopDiscovery != nil && existing {
			old, err := d.readPair(peer.Pin)
			wasComputer := old.isComputer()
			if err != nil || wasComputer != (proto == manualALPN) {
				return device{}, errors.New(i18n.Wire("pair.alreadyPaired"))
			}
		}
		if proto == manualALPN {
			listener := raw.LocalAddr().(*net.TCPAddr)
			peer.Port = listener.Port
			peer.Bind = listener.IP.String()
			return d.acceptManual(ctx, conn, peer, keys, existing, confirm)
		}
		conn.SetDeadline(i.until)
		if proto == phoneALPN || proto == blePhoneALPN {
			if err := sendIdentity(conn, keys.invite); err != nil {
				return device{}, err
			}
			if err := binary.Write(conn, binary.BigEndian, i.until.Unix()); err != nil {
				return device{}, err
			}
			if err := approveManual(ctx, conn, &peer, keys.check, confirm); err != nil {
				return device{}, err
			}
		} else {
			code, err := randomCode()
			if err != nil {
				return device{}, err
			}
			if _, err = io.WriteString(conn, code); err != nil {
				return device{}, err
			}
			choice := confirm(ctx, peer.Name, code)
			if !choice.Allow || ctx.Err() != nil {
				return device{}, confirmFailure(ctx, nil)
			}
			if err := readPairApproval(ctx, conn); err != nil {
				return device{}, err
			}
			peer.setTrust(choice.Trusted)
		}
		local := raw.LocalAddr().(*net.TCPAddr).IP
		probe, err := pairProbe(ctx, func() (*channel, error) {
			return d.open(ctx, peer.Pin, route{local, remote}, 0)
		})
		if err != nil {
			var failure *pairProbeError
			if ctx.Err() == nil && errors.As(err, &failure) {
				conn.SetWriteDeadline(time.Now().Add(time.Second))
				_, _ = conn.Write([]byte{failure.status})
			}
			return device{}, err
		}
		probe.Close()
		peer.IPv4 = probe.v4.String()
		if ctx.Err() != nil {
			return device{}, ctx.Err()
		}
		if err = pairReceipt(conn, true, i18n.Wire("pair.phoneReceipt")); err != nil {
			return device{}, err
		}
		peer, err = d.saveConfirmed(ctx, peer, existing)
		if err != nil {
			return device{}, err
		}
		_, err = conn.Write([]byte{1})
		if err == nil && peer.Policy != "tail" {
			raw.Close()
			d.enroll(ctx, &peer, probe.route)
			if peer.Discovery != "" {
				err = d.updateRoute(ctx, peer)
			}
		}
		return peer, err
	}
	reason := "expired"
	if errors.Is(ctx.Err(), context.Canceled) {
		reason = "cancelled"
	}
	return device{}, transferProblem("invite", reason, errors.New(i18n.Wire("pair.expired")), ctx.Err())
}

const (
	probeTimeout      byte = 2
	probeRefused      byte = 3
	probeDialFailed   byte = 4
	probeVerifyFailed byte = 5
)

type pairProbeError struct {
	status byte
	cause  error
}

func (e *pairProbeError) Unwrap() error { return e.cause }
func (e *pairProbeError) Error() string {
	switch e.status {
	case probeTimeout:
		return i18n.Wire("pair.reverseTimeout")
	case probeRefused:
		return i18n.Wire("pair.reverseRefused")
	case probeDialFailed:
		return i18n.Wire("pair.reverseFailed")
	default:
		return i18n.Wire("pair.reverseVerify")
	}
}

func pairProbe(ctx context.Context, open func() (*channel, error)) (*channel, error) {
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c, err := open()
		if err == nil {
			return c, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var op *net.OpError
		switch {
		case !errors.As(err, &op) || op.Op != "dial":
			return nil, &pairProbeError{probeVerifyFailed, err}
		case errors.Is(err, syscall.ECONNREFUSED):
			return nil, &pairProbeError{probeRefused, err}
		case !op.Timeout():
			return nil, &pairProbeError{probeDialFailed, err}
		case attempt == 3:
			return nil, &pairProbeError{probeTimeout, err}
		}
	}
}

// Serialize confirmation with Forget so a pending request cannot restore trust.
func (d *desktop) saveConfirmed(ctx context.Context, p device, existing bool) (device, error) {
	d.pairs.Lock()
	defer d.pairs.Unlock()
	if ctx.Err() != nil {
		return device{}, ctx.Err()
	}
	if d.paired(p.Pin) != existing {
		return device{}, errors.New(i18n.Wire("pair.statusChanged"))
	}
	if existing {
		old, err := d.readPair(p.Pin)
		if err != nil || old.isComputer() != p.isComputer() {
			return device{}, errors.New(i18n.Wire("pair.conflict"))
		}
		if p.Expires != 0 {
			old.setTrust(false)
		} else {
			if p.Policy == "" {
				p.Policy = old.Policy
			} else if old.Policy == "tail" {
				p.Policy = old.Policy
			}
			if p.isComputer() && !p.isInviter() {
				if p.TailIP == "" {
					p.TailIP = old.TailIP
				}
				if p.Policy == "tail" && p.TailIP == "" {
					return device{}, errors.New(i18n.Wire("pair.switchInviter"))
				}
			}
		}
		old.setLAN(p)
		old.IPv4, old.IPv6, old.TailIP, old.TailHint = p.IPv4, p.IPv6, p.TailIP, p.TailHint
		old.Computer, old.Inviter, old.Policy, old.Expires = p.Computer, p.Inviter, p.Policy, p.Expires
		p = old
	}
	if err := d.save(p); err != nil {
		return device{}, err
	}
	return p, nil
}

func accepted(c net.Conn) bool { return replyByte(c, 1) }
func replyByte(c net.Conn, expected byte) bool {
	var b [1]byte
	_, err := io.ReadFull(c, b[:])
	return err == nil && b[0] == expected
}
