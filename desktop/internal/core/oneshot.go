package core

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

const (
	oneShotClaimTTL     = 120 * time.Second
	oneShotMaxAttempts  = 5
	oneShotMaxFiles     = api.MaxBatchFiles
	oneShotConfirmWait  = 45 * time.Second
	oneShotOfferWait    = 60 * time.Second
	oneShotStreamBuffer = 256 << 10
)

func generateOneShotCert() (tls.Certificate, string, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return tls.Certificate{}, "", err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "FlitKin OneShot"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, "", err
	}
	cert := tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  key,
	}
	return cert, fingerprint(der), nil
}

type oneShotQRData struct {
	Endpoints []netip.AddrPort
	Pin       string
	Token     [32]byte
	Expires   time.Time
}

func formatOneShotQR(primary netip.AddrPort, secondary *netip.AddrPort, pin string, token [32]byte, until time.Time) string {
	base := fmt.Sprintf("FKT1|%s|%d|%s|%s|%d",
		primary.Addr().String(), primary.Port(), pin, hex.EncodeToString(token[:]), until.Unix())
	if secondary != nil && secondary.IsValid() {
		return fmt.Sprintf("%s|%s|%d", base, secondary.Addr().String(), secondary.Port())
	}
	return base
}

var errOneShotExpired = errors.New(i18n.Wire("oneshot.expired"))

func parseOneShotQR(raw string, now time.Time) (oneShotQRData, error) {
	parts := strings.Split(strings.TrimSpace(raw), "|")
	if (len(parts) != 6 && len(parts) != 8) || parts[0] != "FKT1" {
		return oneShotQRData{}, errors.New(i18n.Wire("oneshot.invalidQR"))
	}
	parseEP := func(ipStr, portStr string) (netip.AddrPort, error) {
		ip, err := netip.ParseAddr(ipStr)
		if err != nil || ip.Zone() != "" || ip.Is4In6() {
			return netip.AddrPort{}, errors.New(i18n.Wire("oneshot.invalidQR"))
		}
		if !(ip.Is4() && (ip.IsPrivate() || ip.IsLoopback()) || ip.Is6() && (ip.As16()[0]&0xe0 == 0x20 || ip.IsLoopback())) {
			return netip.AddrPort{}, errors.New(i18n.Wire("oneshot.invalidQR"))
		}
		port, err := strconv.ParseUint(portStr, 10, 16)
		if err != nil || port < 1024 {
			return netip.AddrPort{}, errors.New(i18n.Wire("oneshot.invalidQR"))
		}
		return netip.AddrPortFrom(ip, uint16(port)), nil
	}
	ep1, err := parseEP(parts[1], parts[2])
	if err != nil {
		return oneShotQRData{}, err
	}
	eps := []netip.AddrPort{ep1}
	pin := parts[3]
	if !validPin(pin) {
		return oneShotQRData{}, errors.New(i18n.Wire("oneshot.invalidQR"))
	}
	tokBytes, err := hex.DecodeString(parts[4])
	if err != nil || len(tokBytes) != 32 || parts[4] != strings.ToLower(parts[4]) {
		return oneShotQRData{}, errors.New(i18n.Wire("oneshot.invalidQR"))
	}
	exp, err := strconv.ParseInt(parts[5], 10, 64)
	if err != nil {
		return oneShotQRData{}, errors.New(i18n.Wire("oneshot.invalidQR"))
	}
	until := time.Unix(exp, 0)
	if !until.After(now) {
		return oneShotQRData{}, errOneShotExpired
	}
	if len(parts) == 8 {
		ep2, err := parseEP(parts[6], parts[7])
		if err != nil {
			return oneShotQRData{}, err
		}
		eps = append(eps, ep2)
	}
	var out oneShotQRData
	out.Endpoints = eps
	out.Pin = pin
	copy(out.Token[:], tokBytes)
	out.Expires = until
	return out, nil
}

type oneShotFile struct {
	path string
	name string
	size int64
	info os.FileInfo
}

type oneShotDiagnostics struct {
	task     diag.Task
	parent   context.Context
	finished bool
}

// Close, timeouts and network failures can race. The session lock protects the first outcome.
func (d *oneShotDiagnostics) finish(err error, detail diag.Detail) {
	if d.finished {
		return
	}
	d.finished = true
	if d.parent != nil && d.parent.Err() != nil && detail.Reason != "completed" {
		detail.Reason, err = "cancelled", d.parent.Err()
	}
	code := ""
	switch detail.Reason {
	case "receipt_uncertain":
		code = "RECEIPT_UNCERTAIN"
	case "source_changed":
		code = "FILE_CHANGED"
	case "checksum_mismatch":
		code = "CHECKSUM_MISMATCH"
	case "attempts_exhausted", "rejected", "auth_failed":
		code = "ACCESS_DENIED"
	case "invalid_manifest", "exporter_failed", "receipt_rejected":
		code = "TRANSFER_FAILED"
	}
	if code != "" && err == nil {
		err, code = api.Fail(code, ""), ""
	}
	d.task.FinishDetail(err, code, detail)
}

type oneShotSender struct {
	oneShotDiagnostics
	d         *desktop
	files     []oneShotFile
	cert      tls.Certificate
	pin       string
	token     [32]byte
	code      string
	shortID   string
	confirm   bool
	listeners []*net.TCPListener
	cancel    context.CancelFunc
	stopAdv   context.CancelFunc

	mu        sync.Mutex
	state     api.OneShotSendState
	claimed   bool
	attempts  int
	answer    chan bool
	afterRead func(index int, written int64)
}

func startOneShotSend(parent context.Context, d *desktop, local *net.IPNet, extra *net.IPNet, req api.OneShotSendRequest) (_ *oneShotSender, result error) {
	task := diag.BeginContext(parent, diag.OneShotSend, len(req.Paths), 0)
	startup := diag.Detail{Stage: "source", Reason: "invalid_file"}
	defer func() {
		if result != nil {
			task.FinishDetail(result, "", startup)
		}
	}()
	if len(req.Paths) == 0 || len(req.Paths) > oneShotMaxFiles {
		return nil, errors.New(i18n.Wire("share.empty"))
	}
	files := make([]oneShotFile, 0, len(req.Paths))
	var total int64
	for _, p := range req.Paths {
		info, err := fileops.Snapshot(p)
		if err != nil || !filepath.IsAbs(p) || !info.Mode().IsRegular() {
			return nil, errors.New(i18n.Wire("folder.regularFile"))
		}
		name, err := fileops.NormalizeMetadata(filepath.Base(p), info.Size())
		if err != nil {
			return nil, err
		}
		files = append(files, oneShotFile{path: p, name: name, size: info.Size(), info: info})
		total += info.Size()
	}
	startup = diag.Detail{Stage: "authenticate", Reason: "setup_failed"}
	cert, pin, err := generateOneShotCert()
	if err != nil {
		return nil, err
	}
	code, err := randomCode()
	if err != nil {
		return nil, err
	}
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, err
	}
	var shortRaw [8]byte
	if _, err := rand.Read(shortRaw[:]); err != nil {
		return nil, err
	}
	shortID := hex.EncodeToString(shortRaw[:])

	startup = diag.Detail{Stage: "listen", Reason: "listen_failed"}
	l1, err := net.ListenTCP("tcp", &net.TCPAddr{IP: local.IP})
	if err != nil {
		return nil, err
	}
	listeners := []*net.TCPListener{l1}
	ep1Addr := l1.Addr().(*net.TCPAddr).AddrPort()
	ep1 := netip.AddrPortFrom(ep1Addr.Addr().Unmap(), ep1Addr.Port())

	var ep2 *netip.AddrPort
	var advEndpoints []pairEndpoint
	if ifaceName := interfaceName(local.IP); ifaceName != "" {
		if iface, err := net.InterfaceByName(ifaceName); err == nil {
			advEndpoints = append(advEndpoints, pairEndpoint{lan: local, addr: ep1, iface: iface})
		}
	}
	if req.Dual && extra != nil && local.IP.To4() != nil && extra.IP.To4() == nil {
		if l2, err := net.ListenTCP("tcp6", &net.TCPAddr{IP: extra.IP}); err == nil {
			listeners = append(listeners, l2)
			a2 := l2.Addr().(*net.TCPAddr).AddrPort()
			v := netip.AddrPortFrom(a2.Addr().Unmap(), a2.Port())
			ep2 = &v
			if ifaceName := interfaceName(extra.IP); ifaceName != "" {
				if iface, err := net.InterfaceByName(ifaceName); err == nil {
					advEndpoints = append(advEndpoints, pairEndpoint{lan: extra, addr: v, iface: iface})
				}
			}
		}
	}

	until := time.Now().Add(oneShotClaimTTL).Truncate(time.Second)
	qr := formatOneShotQR(ep1, ep2, pin, token, until)
	ctx, cancel := context.WithCancel(parent)
	advCtx, stopAdv := context.WithCancel(ctx)

	s := &oneShotSender{
		oneShotDiagnostics: oneShotDiagnostics{task: task, parent: parent},
		d:                  d,
		files:              files,
		cert:               cert,
		pin:                pin,
		token:              token,
		code:               code,
		shortID:            shortID,
		confirm:            req.Confirm,
		listeners:          listeners,
		cancel:             cancel,
		stopAdv:            stopAdv,
		attempts:           oneShotMaxAttempts,
		state: api.OneShotSendState{
			QR:        qr,
			Code:      code,
			ShortID:   shortID,
			Until:     until,
			Dual:      ep2 != nil,
			Total:     total,
			FileCount: len(files),
		},
	}

	if len(advEndpoints) > 0 {
		go func() {
			defer diag.Catch()
			advertiseOneShot(advCtx, advEndpoints, shortID, until)
		}()
	}
	go s.run(ctx)
	return s, nil
}

func (s *oneShotSender) Status() (api.OneShotSendState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state, nil
}

func (s *oneShotSender) Approve(prompt uint64, allow bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Prompt != prompt || s.answer == nil {
		return errors.New(i18n.Wire("share.requestExpired"))
	}
	s.answer <- allow
	s.answer = nil
	return nil
}

func (s *oneShotSender) Close() error {
	s.stop(i18n.Wire("share.stopped"), "", "serve", "stopped", nil)
	return nil
}

func (s *oneShotSender) closeListeners() {
	s.stopAdv()
	for _, l := range s.listeners {
		l.Close()
	}
}

func (s *oneShotSender) fail(stage, reason string, err error) {
	s.stop(i18n.Wire("oneshot.failed"), err.Error(), stage, reason, err)
}

func (s *oneShotSender) stop(result, errMsg, stage, reason string, err error) {
	s.mu.Lock()
	if s.state.Result == "" {
		s.state.Result = result
		s.state.Error = errMsg
		s.finish(err, diag.Detail{Stage: stage, Reason: reason, Completed: s.state.Complete})
	}
	if s.answer != nil {
		select {
		case s.answer <- false:
		default:
		}
		s.answer = nil
	}
	s.mu.Unlock()
	s.cancel()
	s.closeListeners()
}

func (s *oneShotSender) run(ctx context.Context) {
	defer diag.Catch()
	defer s.closeListeners()

	timer := time.AfterFunc(time.Until(s.state.Until), func() {
		s.mu.Lock()
		claimed := s.claimed
		s.mu.Unlock()
		if !claimed {
			s.stop(i18n.Wire("share.expired"), "", "claim", "expired", nil)
		}
	})
	defer timer.Stop()

	limit := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for _, l := range s.listeners {
		listener := l
		wg.Go(func() {
			defer diag.Catch()
			for {
				raw, err := listener.AcceptTCP()
				if err != nil {
					if ctx.Err() == nil && !errors.Is(err, net.ErrClosed) {
						s.task.Warn(diag.OneShotSend, err, diag.Detail{Stage: "listen", Reason: "accept_failed"})
					}
					return
				}
				select {
				case limit <- struct{}{}:
					wg.Go(func() {
						defer diag.Catch()
						defer func() { <-limit }()
						s.handleConn(ctx, raw)
					})
				default:
					raw.Close()
				}
			}
		})
	}
	<-ctx.Done()
	s.closeListeners()
	wg.Wait()
	s.mu.Lock()
	s.finish(ctx.Err(), diag.Detail{Stage: "serve", Reason: "cancelled", Completed: s.state.Complete})
	s.mu.Unlock()
}

func (s *oneShotSender) authWarning(reason string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.claimed && !s.finished {
		s.task.Warn(diag.OneShotSend, err, diag.Detail{Stage: "authenticate", Reason: reason})
	}
}

func (s *oneShotSender) handleConn(ctx context.Context, raw *net.TCPConn) {
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()

	raw.SetDeadline(time.Now().Add(10 * time.Second))
	conn := tls.Server(raw, &tls.Config{
		Certificates: []tls.Certificate{s.cert},
		MinVersion:   tls.VersionTLS13,
		ClientAuth:   tls.NoClientCert,
		NextProtos:   []string{oneShotQRALPN, oneShotCodeALPN},
	})
	if err := conn.HandshakeContext(ctx); err != nil {
		if ctx.Err() == nil && !errors.Is(err, io.EOF) {
			s.authWarning("handshake_failed", err)
		}
		return
	}
	cs := conn.ConnectionState()
	proto := cs.NegotiatedProtocol
	if proto != oneShotQRALPN && proto != oneShotCodeALPN {
		s.authWarning("protocol_mismatch", nil)
		return
	}
	exporter, err := cs.ExportKeyingMaterial(oneShotExporter, nil, 32)
	if err != nil || len(exporter) != 32 {
		s.authWarning("exporter_failed", err)
		return
	}

	switch proto {
	case oneShotQRALPN:
		var proof [32]byte
		if _, err := io.ReadFull(conn, proof[:]); err != nil {
			return
		}
		expected := oneShotQRProof(exporter, s.token[:])
		if subtle.ConstantTimeCompare(proof[:], expected[:]) != 1 {
			s.authWarning("auth_failed", nil)
			_, _ = conn.Write([]byte{0})
			return
		}
	case oneShotCodeALPN:
		var pA [spake2ElementSize]byte
		if _, err := io.ReadFull(conn, pA[:]); err != nil {
			return
		}
		pB, cB, expectedCA, err := spake2ServerStep(exporter, s.code, pA[:])
		if err != nil {
			s.failAttempt(err)
			return
		}
		var out [spake2ElementSize + 32]byte
		copy(out[:spake2ElementSize], pB[:])
		copy(out[spake2ElementSize:], cB[:])
		if _, err := conn.Write(out[:]); err != nil {
			return
		}
		var cA [32]byte
		if _, err := io.ReadFull(conn, cA[:]); err != nil {
			s.failAttempt(err)
			return
		}
		if subtle.ConstantTimeCompare(cA[:], expectedCA[:]) != 1 {
			_, _ = conn.Write([]byte{0})
			s.failAttempt(nil)
			return
		}
	}

	peerIP := raw.RemoteAddr().(*net.TCPAddr).IP.String()
	s.mu.Lock()
	if s.claimed || s.state.Result != "" || !time.Now().Before(s.state.Until) {
		s.mu.Unlock()
		_, _ = conn.Write([]byte{0})
		return
	}
	s.claimed = true
	s.state.Peer = peerIP
	s.mu.Unlock()

	s.closeListeners()

	if _, err := conn.Write([]byte{1}); err != nil {
		s.fail("claim", "write_failed", err)
		return
	}

	s.serveTransfer(ctx, conn, peerIP)
}

func (s *oneShotSender) failAttempt(err error) {
	s.mu.Lock()
	if s.claimed || s.state.Result != "" {
		s.mu.Unlock()
		return
	}
	s.attempts--
	exhausted := s.attempts <= 0
	s.mu.Unlock()
	if exhausted {
		s.stop(i18n.Wire("pair.attempts"), "", "authenticate", "attempts_exhausted", err)
	} else {
		s.authWarning("auth_failed", err)
	}
}

func (s *oneShotSender) serveTransfer(ctx context.Context, conn *tls.Conn, peerIP string) {
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	senderName := localName()
	nameBytes := []byte(senderName)
	if len(nameBytes) > 128 {
		nameBytes = nameBytes[:128]
	}
	var hdr [6]byte
	binary.BigEndian.PutUint16(hdr[0:2], uint16(len(nameBytes)))
	if _, err := conn.Write(hdr[:2]); err != nil {
		s.fail("manifest", "write_failed", err)
		return
	}
	if len(nameBytes) > 0 {
		if _, err := conn.Write(nameBytes); err != nil {
			s.fail("manifest", "write_failed", err)
			return
		}
	}
	binary.BigEndian.PutUint32(hdr[0:4], uint32(len(s.files)))
	if _, err := conn.Write(hdr[:4]); err != nil {
		s.fail("manifest", "write_failed", err)
		return
	}
	for _, f := range s.files {
		nb := []byte(f.name)
		var entry [10]byte
		binary.BigEndian.PutUint16(entry[0:2], uint16(len(nb)))
		if _, err := conn.Write(entry[:2]); err != nil {
			s.fail("manifest", "write_failed", err)
			return
		}
		if _, err := conn.Write(nb); err != nil {
			s.fail("manifest", "write_failed", err)
			return
		}
		binary.BigEndian.PutUint64(entry[0:8], uint64(f.size))
		if _, err := conn.Write(entry[:8]); err != nil {
			s.fail("manifest", "write_failed", err)
			return
		}
	}

	conn.SetReadDeadline(time.Now().Add(oneShotOfferWait + approvalGrace))
	var decision [1]byte
	if _, err := io.ReadFull(conn, decision[:]); err != nil {
		s.fail("offer", "read_failed", err)
		return
	}
	if decision[0] != 1 {
		s.stop(i18n.Wire("transfer.declined"), "", "offer", "declined", nil)
		return
	}

	if s.confirm {
		ch := make(chan bool, 1)
		s.mu.Lock()
		s.state.Prompt++
		s.state.Pending = peerIP
		s.answer = ch
		s.mu.Unlock()

		allowed := false
		approvalReason := "declined"
		select {
		case allowed = <-ch:
		case <-ctx.Done():
			approvalReason = "cancelled"
		case <-time.After(oneShotConfirmWait):
			approvalReason = "approval_timeout"
		}
		s.mu.Lock()
		s.state.Pending = ""
		s.answer = nil
		s.mu.Unlock()
		if !allowed || ctx.Err() != nil {
			conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			_, _ = conn.Write([]byte{2})
			s.stop(i18n.Wire("transfer.declined"), "", "confirm", approvalReason, nil)
			return
		}
	}
	for _, f := range s.files {
		cur, err := fileops.Snapshot(f.path)
		if err != nil || !fileops.SameSource(f.info, cur) {
			conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			_, _ = conn.Write([]byte{2})
			s.stop(i18n.Wire("file.changed"), "", "source", "source_changed", err)
			return
		}
	}
	conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err := conn.Write([]byte{1}); err != nil {
		s.fail("confirm", "write_failed", err)
		return
	}

	batchID := rand.Text()
	buf := make([]byte, oneShotStreamBuffer)
	var sentBase int64
	for idx, f := range s.files {
		fileStart := time.Now()
		before, err := fileops.Snapshot(f.path)
		if err != nil || !fileops.SameSource(f.info, before) {
			s.stop(i18n.Wire("file.changed"), "", "source", "source_changed", err)
			return
		}
		fh, err := os.Open(f.path)
		if err != nil {
			s.fail("source", "open_failed", err)
			return
		}
		info, err := fileops.SourceInfo(fh)
		if err != nil || !fileops.SameSource(f.info, info) {
			fh.Close()
			s.stop(i18n.Wire("file.changed"), "", "source", "source_changed", err)
			return
		}
		hash := sha256.New()
		var written int64
		for written < f.size {
			conn.SetDeadline(time.Now().Add(transferStall))
			toRead := int64(len(buf))
			if f.size-written < toRead {
				toRead = f.size - written
			}
			n, rerr := fh.Read(buf[:toRead])
			if n > 0 {
				hash.Write(buf[:n])
				if _, werr := conn.Write(buf[:n]); werr != nil {
					fh.Close()
					s.fail("payload", "write_failed", werr)
					return
				}
				written += int64(n)
				s.mu.Lock()
				s.state.Sent = sentBase + written
				afterRead := s.afterRead
				s.mu.Unlock()
				if afterRead != nil {
					afterRead(idx, written)
				}
			}
			if rerr != nil {
				if errors.Is(rerr, io.EOF) && written == f.size {
					break
				}
				fh.Close()
				if errors.Is(rerr, io.EOF) {
					s.stop(i18n.Wire("file.changed"), "", "source", "source_changed", rerr)
				} else {
					s.fail("source", "read_failed", rerr)
				}
				return
			}
		}
		var extra [1]byte
		en, eerr := fh.Read(extra[:])
		end, serr := fileops.SourceInfo(fh)
		fh.Close()
		if en != 0 || !errors.Is(eerr, io.EOF) || serr != nil || !fileops.SameSource(f.info, end) {
			if !errors.Is(eerr, io.EOF) && eerr != nil {
				serr = eerr
			}
			s.stop(i18n.Wire("file.changed"), "", "source", "source_changed", serr)
			return
		}
		conn.SetDeadline(time.Now().Add(transferStall))
		digest := hash.Sum(nil)
		if _, err := conn.Write(digest); err != nil {
			s.fail("digest", "write_failed", err)
			return
		}

		var ack [1]byte
		if _, err := io.ReadFull(conn, ack[:]); err != nil || ack[0] != 1 {
			reason := "receipt_uncertain"
			if err == nil && ack[0] == 0 {
				reason = "receipt_rejected"
			}
			s.stop(i18n.Wire("transfer.noReceipt"), "", "receipt", reason, err)
			return
		}
		var savedLen uint16
		if err := binary.Read(conn, binary.BigEndian, &savedLen); err != nil || savedLen == 0 || savedLen > 255 {
			s.stop(i18n.Wire("transfer.noReceipt"), "", "receipt", "receipt_uncertain", err)
			return
		}
		savedName := make([]byte, savedLen)
		if _, err := io.ReadFull(conn, savedName); err != nil {
			s.stop(i18n.Wire("transfer.noReceipt"), "", "receipt", "receipt_uncertain", err)
			return
		}

		sentBase += f.size
		s.mu.Lock()
		s.state.Sent = sentBase
		s.state.Complete++
		s.mu.Unlock()

		if s.d != nil {
			rec := transfer{
				BatchID:       batchID,
				Route:         i18n.Wire("route.lan"),
				Direction:     sent,
				At:            time.Now(),
				Path:          f.path,
				Name:          f.name,
				Size:          f.size,
				ElapsedMillis: time.Since(fileStart).Milliseconds(),
				Status:        confirmed,
				OneShot:       true,
			}
			_ = s.d.saveTransfer(&rec)
		}
	}

	s.stop(i18n.Wire("share.done"), "", "receipt", "completed", nil)
}

type oneShotReceiver struct {
	oneShotDiagnostics
	d      *desktop
	cancel context.CancelFunc

	mu     sync.Mutex
	state  api.OneShotReceiveState
	answer chan bool
}

func startOneShotReceive(parent context.Context, d *desktop, req api.OneShotReceiveRequest) (_ *oneShotReceiver, result error) {
	task := diag.BeginContext(parent, diag.OneShotReceive, 0, 0)
	defer func() {
		if result == nil {
			return
		}
		reason := "invalid_request"
		if errors.Is(result, errOneShotExpired) {
			reason = "expired"
		}
		task.FinishDetail(result, "", diag.Detail{Stage: "validate", Reason: reason})
	}()
	ctx, cancel := context.WithCancel(parent)
	r := &oneShotReceiver{
		oneShotDiagnostics: oneShotDiagnostics{task: task, parent: parent},
		d:                  d,
		cancel:             cancel,
		state:              api.OneShotReceiveState{Stage: "connecting"},
	}
	if req.QR != "" {
		qr, err := parseOneShotQR(req.QR, time.Now())
		if err != nil {
			cancel()
			return nil, err
		}
		go r.runQR(ctx, qr)
		return r, nil
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(req.IP))
	if err != nil || ip.Zone() != "" || ip.Is4In6() || req.Port < 1024 || req.Port > 65535 {
		cancel()
		return nil, errors.New(i18n.Wire("join.ip"))
	}
	code := strings.TrimSpace(req.Code)
	if len(code) != 6 {
		cancel()
		return nil, errors.New(i18n.Wire("join.code"))
	}
	for _, ch := range code {
		if ch < '0' || ch > '9' {
			cancel()
			return nil, errors.New(i18n.Wire("join.code"))
		}
	}
	eps := []netip.AddrPort{netip.AddrPortFrom(ip, uint16(req.Port))}
	if req.IP2 != "" && req.Port2 >= 1024 && req.Port2 <= 65535 {
		if ip2, err := netip.ParseAddr(strings.TrimSpace(req.IP2)); err == nil && ip2.Zone() == "" && !ip2.Is4In6() {
			eps = append(eps, netip.AddrPortFrom(ip2, uint16(req.Port2)))
		}
	}
	go r.runCode(ctx, eps, code)
	return r, nil
}

func (r *oneShotReceiver) Status() (api.OneShotReceiveState, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state, nil
}

func (r *oneShotReceiver) Approve(prompt uint64, allow bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state.Prompt != prompt || r.answer == nil {
		return errors.New(i18n.Wire("share.requestExpired"))
	}
	r.answer <- allow
	r.answer = nil
	return nil
}

func (r *oneShotReceiver) Close() error {
	r.fail(i18n.Wire("share.stopped"), "receive", "stopped", nil)
	return nil
}

func (r *oneShotReceiver) fail(msg, stage, reason string, err error) {
	r.mu.Lock()
	if r.state.Stage != "done" && r.state.Stage != "error" {
		r.state.Stage = "error"
		r.state.Result = msg
		r.state.Error = msg
		r.finish(err, diag.Detail{Stage: stage, Reason: reason, Completed: r.state.Complete, Published: reason == "receipt_uncertain"})
	}
	if r.answer != nil {
		select {
		case r.answer <- false:
		default:
		}
		r.answer = nil
	}
	r.mu.Unlock()
	r.cancel()
}

func dialOneShotTLS(ctx context.Context, eps []netip.AddrPort, alpn string, pin string) (*tls.Conn, error) {
	type res struct {
		conn *tls.Conn
		err  error
	}
	dialCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	dial := func(target netip.AddrPort, delayed bool) res {
		if delayed {
			select {
			case <-time.After(80 * time.Millisecond):
			case <-dialCtx.Done():
				return res{err: dialCtx.Err()}
			}
		}
		dialer := net.Dialer{Timeout: 4 * time.Second}
		raw, err := dialer.DialContext(dialCtx, "tcp", target.String())
		if err != nil {
			return res{err: err}
		}
		raw.SetDeadline(time.Now().Add(8 * time.Second))
		cfg := &tls.Config{
			MinVersion:         tls.VersionTLS13,
			NextProtos:         []string{alpn},
			InsecureSkipVerify: true, // QR mode pins the certificate. Code mode authenticates the TLS exporter.
		}
		if pin != "" {
			cfg.VerifyConnection = func(cs tls.ConnectionState) error {
				if len(cs.PeerCertificates) == 0 || fingerprint(cs.PeerCertificates[0].Raw) != pin {
					return errors.New(i18n.Wire("phone.mismatch"))
				}
				return nil
			}
		}
		conn := tls.Client(raw, cfg)
		if err := conn.HandshakeContext(dialCtx); err != nil {
			raw.Close()
			return res{err: err}
		}
		if conn.ConnectionState().NegotiatedProtocol != alpn {
			conn.Close()
			return res{err: errors.New(i18n.Wire("oneshot.failed"))}
		}
		return res{conn: conn}
	}
	ch := make(chan res)
	for i, ep := range eps {
		go func() {
			defer diag.Catch()
			out := dial(ep, i > 0)
			select {
			case ch <- out:
			case <-dialCtx.Done():
				if out.conn != nil {
					out.conn.Close()
				}
			}
		}()
	}
	var lastErr error
	for range eps {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case out := <-ch:
			if out.conn != nil {
				return out.conn, nil
			}
			lastErr = out.err
		}
	}
	if lastErr == nil {
		lastErr = errors.New(i18n.Wire("oneshot.failed"))
	}
	return nil, lastErr
}

func (r *oneShotReceiver) runQR(ctx context.Context, qr oneShotQRData) {
	defer diag.Catch()
	conn, err := dialOneShotTLS(ctx, qr.Endpoints, oneShotQRALPN, qr.Pin)
	if err != nil {
		r.fail(err.Error(), "connect", "connect_failed", err)
		return
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	cs := conn.ConnectionState()
	exporter, err := cs.ExportKeyingMaterial(oneShotExporter, nil, 32)
	if err != nil || len(exporter) != 32 {
		r.fail(i18n.Wire("oneshot.failed"), "authenticate", "exporter_failed", err)
		return
	}
	proof := oneShotQRProof(exporter, qr.Token[:])
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := conn.Write(proof[:]); err != nil {
		r.fail(err.Error(), "authenticate", "write_failed", err)
		return
	}
	r.receiveClaim(ctx, conn)
}

func (r *oneShotReceiver) runCode(ctx context.Context, eps []netip.AddrPort, code string) {
	defer diag.Catch()
	conn, err := dialOneShotTLS(ctx, eps, oneShotCodeALPN, "")
	if err != nil {
		r.fail(err.Error(), "connect", "connect_failed", err)
		return
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()

	cs := conn.ConnectionState()
	exporter, err := cs.ExportKeyingMaterial(oneShotExporter, nil, 32)
	if err != nil || len(exporter) != 32 {
		r.fail(i18n.Wire("oneshot.failed"), "authenticate", "exporter_failed", err)
		return
	}
	client, err := newSpake2Client(exporter, code)
	if err != nil {
		r.fail(err.Error(), "authenticate", "auth_failed", err)
		return
	}
	conn.SetDeadline(time.Now().Add(15 * time.Second))
	if _, err := conn.Write(client.pA[:]); err != nil {
		r.fail(err.Error(), "authenticate", "write_failed", err)
		return
	}
	var reply [spake2ElementSize + 32]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		r.fail(i18n.Wire("oneshot.wrongCode"), "authenticate", "read_failed", err)
		return
	}
	cA, err := client.finish(reply[:spake2ElementSize], reply[spake2ElementSize:])
	if err != nil {
		r.fail(i18n.Wire("oneshot.wrongCode"), "authenticate", "auth_failed", err)
		return
	}
	if _, err := conn.Write(cA[:]); err != nil {
		r.fail(err.Error(), "authenticate", "write_failed", err)
		return
	}
	r.receiveClaim(ctx, conn)
}

func (r *oneShotReceiver) receiveClaim(ctx context.Context, conn *tls.Conn) {
	var ack [1]byte
	if _, err := io.ReadFull(conn, ack[:]); err != nil {
		r.fail(i18n.Wire("oneshot.rejected"), "claim", "read_failed", err)
		return
	}
	if ack[0] != 1 {
		r.fail(i18n.Wire("oneshot.rejected"), "claim", "rejected", nil)
		return
	}
	r.receiveTransfer(ctx, conn)
}

func readOneShotFile(r io.Reader) (api.OfferedFile, error) {
	var n uint16
	if err := binary.Read(r, binary.BigEndian, &n); err != nil {
		return api.OfferedFile{}, err
	}
	if n == 0 || n > fileops.MaxNameBytes {
		return api.OfferedFile{}, os.ErrInvalid
	}
	raw := make([]byte, n)
	if _, err := io.ReadFull(r, raw); err != nil {
		return api.OfferedFile{}, err
	}
	var size int64
	if err := binary.Read(r, binary.BigEndian, &size); err != nil {
		return api.OfferedFile{}, err
	}
	name, err := fileops.NormalizeMetadata(string(raw), size)
	if err != nil {
		return api.OfferedFile{}, err
	}
	return api.OfferedFile{Name: name, Size: size}, nil
}

func (r *oneShotReceiver) receiveTransfer(ctx context.Context, conn net.Conn) {
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	var nameLen uint16
	if err := binary.Read(conn, binary.BigEndian, &nameLen); err != nil || nameLen > 128 {
		r.fail(i18n.Wire("oneshot.failed"), "manifest", "invalid_manifest", err)
		return
	}
	peerName := ""
	if nameLen > 0 {
		nb := make([]byte, nameLen)
		if _, err := io.ReadFull(conn, nb); err != nil || !utf8.Valid(nb) {
			r.fail(i18n.Wire("oneshot.failed"), "manifest", "invalid_manifest", err)
			return
		}
		peerName = clean(string(nb))
	}
	var fileCount uint32
	if err := binary.Read(conn, binary.BigEndian, &fileCount); err != nil || fileCount == 0 || fileCount > oneShotMaxFiles {
		r.fail(i18n.Wire("oneshot.failed"), "manifest", "invalid_manifest", err)
		return
	}
	files := make([]api.OfferedFile, 0, fileCount)
	var total int64
	for range fileCount {
		file, err := readOneShotFile(conn)
		if err != nil {
			r.fail(i18n.Wire("oneshot.failed"), "manifest", "invalid_manifest", err)
			return
		}
		files = append(files, file)
		total += file.Size
	}

	ch := make(chan bool, 1)
	until := time.Now().Add(oneShotOfferWait)
	r.mu.Lock()
	r.state.Stage = "offer"
	r.state.Peer = peerName
	r.state.Files = files
	r.state.Total = total
	r.state.FileCount = len(files)
	r.state.Until = until
	r.state.Prompt++
	r.answer = ch
	r.mu.Unlock()

	allowed := false
	approvalReason := "declined"
	select {
	case allowed = <-ch:
	case <-ctx.Done():
		approvalReason = "cancelled"
	case <-time.After(oneShotOfferWait):
		approvalReason = "approval_timeout"
	}
	r.mu.Lock()
	r.answer = nil
	r.mu.Unlock()
	if !allowed || ctx.Err() != nil {
		conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		_, _ = conn.Write([]byte{2})
		r.fail(i18n.Wire("transfer.declined"), "offer", approvalReason, nil)
		return
	}
	dir := r.d.inboxDir()
	prepared, err := r.d.prepareInboxRoot(diag.WithTask(ctx, r.task), dir)
	if err != nil {
		conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		_, _ = conn.Write([]byte{2})
		r.fail(err.Error(), "destination", "prepare_failed", err)
		return
	}
	defer prepared.close(r.d)
	conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err := conn.Write([]byte{1}); err != nil {
		r.fail(err.Error(), "offer", "write_failed", err)
		return
	}

	conn.SetReadDeadline(time.Now().Add(oneShotConfirmWait + approvalGrace))
	var proceed [1]byte
	if _, err := io.ReadFull(conn, proceed[:]); err != nil || proceed[0] != 1 || ctx.Err() != nil {
		reason := "declined"
		if err != nil {
			reason = "read_failed"
		}
		r.fail(i18n.Wire("transfer.declined"), "confirm", reason, err)
		return
	}

	if !prepared.target.sameDirectory() {
		r.fail(errInboxUnwritable.Error(), "destination", "directory_changed", errInboxUnwritable)
		return
	}
	r.mu.Lock()
	r.state.Stage = "receiving"
	r.mu.Unlock()

	batchID := rand.Text()
	buf := make([]byte, oneShotStreamBuffer)
	var recvBase int64
	for _, f := range files {
		fileStart := time.Now()
		if err := prepared.openStage(".flitkin-os-" + rand.Text()); err != nil {
			r.fail(err.Error(), "destination", "open_failed", err)
			return
		}
		out := prepared.file
		hash := sha256.New()
		var got int64
		for got < f.Size {
			conn.SetDeadline(time.Now().Add(transferStall))
			toRead := int64(len(buf))
			if f.Size-got < toRead {
				toRead = f.Size - got
			}
			n, rerr := conn.Read(buf[:toRead])
			if n > 0 {
				if _, werr := out.Write(buf[:n]); werr != nil {
					r.fail(werr.Error(), "destination", "write_failed", werr)
					return
				}
				hash.Write(buf[:n])
				got += int64(n)
				r.mu.Lock()
				r.state.Received = recvBase + got
				r.mu.Unlock()
			}
			if rerr != nil {
				r.fail(rerr.Error(), "payload", "read_failed", rerr)
				return
			}
		}
		conn.SetDeadline(time.Now().Add(transferStall))
		var expected [32]byte
		if _, err := io.ReadFull(conn, expected[:]); err != nil {
			r.fail(err.Error(), "digest", "read_failed", err)
			return
		}
		if subtle.ConstantTimeCompare(expected[:], hash.Sum(nil)) != 1 {
			_, _ = conn.Write([]byte{0})
			r.fail(i18n.Wire("oneshot.failed"), "digest", "checksum_mismatch", errReceiveChecksum)
			return
		}
		path, err := prepared.publishOneShotFile(ctx, f)
		if err != nil {
			_, _ = conn.Write([]byte{0})
			r.fail(err.Error(), "publish", "publish_failed", err)
			return
		}
		if err := prepared.closeStage(); err != nil {
			r.task.Warn(diag.Cleanup, err, diag.Detail{Stage: "stage_cleanup"})
		}
		savedName := filepath.Base(path)

		recvBase += f.Size
		r.mu.Lock()
		r.state.Received = recvBase
		r.state.Complete++
		r.mu.Unlock()

		rec := transfer{
			BatchID:       batchID,
			Route:         i18n.Wire("route.lan"),
			Direction:     received,
			At:            time.Now(),
			Path:          path,
			Name:          savedName,
			Peer:          peerName,
			Size:          f.Size,
			ElapsedMillis: time.Since(fileStart).Milliseconds(),
			Status:        confirmed,
			OneShot:       true,
		}
		var hdr [3]byte
		hdr[0] = 1
		binary.BigEndian.PutUint16(hdr[1:], uint16(len(savedName)))
		n, err := conn.Write(hdr[:])
		receiptOK := err == nil && n == len(hdr)
		if receiptOK {
			n, err = conn.Write([]byte(savedName))
			receiptOK = err == nil && n == len(savedName)
		}
		_ = r.d.saveTransfer(&rec)
		if !receiptOK {
			if err == nil {
				err = io.ErrShortWrite
			}
			r.fail(i18n.Wire("oneshot.receiptFailed"), "receipt", "receipt_uncertain", err)
			return
		}
	}

	r.mu.Lock()
	r.state.Stage = "done"
	r.state.Result = i18n.Wire("share.done")
	r.finish(nil, diag.Detail{Stage: "receipt", Reason: "completed", Completed: r.state.Complete, Published: true})
	r.mu.Unlock()
}

func (p *preparedDownload) publishOneShotFile(ctx context.Context, file api.OfferedFile) (string, error) {
	if err := p.file.Sync(); err != nil {
		return "", err
	}
	verified, err := p.file.Stat()
	if err != nil || verified.Size() != file.Size {
		return "", errInboxUnwritable
	}
	err = p.file.Close()
	p.file = nil
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	path, err := publishDownload(p.target, p.tmp, file.Name, verified)
	if errors.Is(err, errPath) || errors.Is(err, errManifest) {
		return "", errInboxUnwritable
	}
	return path, err
}

var _ api.OneShotService = (*Engine)(nil)

func (e *Engine) OneShotSend(ctx context.Context, req api.OneShotSendRequest) (api.OneShotSendSession, error) {
	n, err := localNet(req.IP)
	if err != nil {
		diag.BeginContext(ctx, diag.OneShotSend, len(req.Paths), 0).FinishDetail(err, "", diag.Detail{Stage: "listen", Reason: "invalid_network"})
		return nil, err
	}
	var extra *net.IPNet
	if req.Dual && n.IP.To4() != nil {
		extra = fileops.PairingIPv6For(n.IP)
	}
	return startOneShotSend(ctx, e.d, n, extra, req)
}

func (e *Engine) OneShotBrowse(ctx context.Context, show func([]api.OneShotCandidate)) error {
	return browseOneShot(ctx, show)
}

func (e *Engine) OneShotReceive(ctx context.Context, req api.OneShotReceiveRequest) (api.OneShotReceiveSession, error) {
	return startOneShotReceive(ctx, e.d, req)
}
