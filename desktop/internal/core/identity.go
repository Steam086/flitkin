package core

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/diag"
	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
	"flitkin/internal/privatefile"
)

type device struct {
	// Older daemons must ignore frozen grants.
	FrozenFolders *folderGrants `json:",omitempty"`
	Folders       *folderGrants `json:",omitempty"`
	Deposits      *folderGrants `json:",omitempty"` // Keep upload-only grants out of legacy readable roots.

	Expires        int64 `json:",omitempty"`
	Pin, Name, IP  string
	OS             string         `json:",omitempty"`
	Icon           api.DeviceIcon `json:",omitempty"`
	Clipboard      bool           `json:",omitempty"`
	ClipSync       uint8          `json:",omitempty"`
	ImageClipboard bool           `json:",omitempty"`
	Policy         string         `json:",omitempty"`
	IPv4, IPv6     string
	Discovery      string `json:",omitempty"`
	TailIP         string `json:",omitempty"`
	TailHint       string `json:",omitempty"`
	Port           int    `json:",omitempty"`
	Bind           string `json:",omitempty"`
	LANInterface   string `json:",omitempty"`
	Computer       bool   `json:",omitempty"`
	Inviter        bool   `json:",omitempty"`
}

func (p device) isComputer() bool { return p.Port != 0 || p.Computer }
func (p device) isInviter() bool  { return p.Bind != "" || p.Inviter }

type desktop struct {
	arrivals       inboxFeedback
	preparation    inboxPreparation
	inbox          atomic.Pointer[string]
	requests       requests
	accessMu       sync.Mutex
	partialLocks   sync.Map
	receipts       savedReceipts
	scans          scanMetrics
	browser        folderBrowser
	dialTail       func(context.Context, device) (*channel, error)
	writeClipboard func(context.Context, []byte) error
	imageWrite     sync.Mutex
	writeImage     func(context.Context, []byte) error
	receiving      sync.RWMutex
	reserveMu      sync.Mutex
	admitted       uint64
	phonePaths     sync.Map
	standbys       sync.Map
	incoming       sync.Map
	tails          sync.Map
	links          sync.Map
	pairs          sync.Mutex
	dir            string
	cert           tls.Certificate
}

func fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

func generate() (tls.Certificate, []byte, error) {
	var empty tls.Certificate
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return empty, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return empty, nil, err
	}
	now := time.Now()
	// Match Android's allowance for clock corrections after the first boot.
	t := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "FlitKin Desktop"}, NotBefore: now.Add(-24 * time.Hour), NotAfter: now.AddDate(10, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, t, t, &key.PublicKey, key)
	if err != nil {
		return empty, nil, err
	}
	secret, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return empty, nil, err
	}
	data := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: secret})...)
	cert, err := tls.X509KeyPair(data, data)
	return cert, data, err
}

func readText(path string) string {
	b, _ := fileops.ReadMetadata(path, 4096)
	return strings.TrimSpace(string(b))
}

func loadDesktop(dir string) (*desktop, error) {
	d := &desktop{dir: dir, writeClipboard: systemClipboard, writeImage: systemImageClipboard}
	d.scans.started = time.Now()
	d.dialTail = d.dialComputerTail
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	d.expireParts()
	path := filepath.Join(dir, "identity.pem")
	data, err := fileops.ReadMetadata(path, maxIdentity)
	if errors.Is(err, os.ErrNotExist) {
		// A restored peer store without its private key is not a fresh install.
		entries, readErr := os.ReadDir(dir)
		if readErr != nil {
			return nil, readErr
		}
		for _, entry := range entries {
			if validPin(entry.Name()) {
				return nil, errors.New(i18n.Wire("identity.missing"))
			}
		}
		_, data, err = generate()
		if err != nil {
			return nil, err
		}
		f, e := privatefile.Create(path)
		if e != nil {
			return nil, e
		}
		_, err = f.Write(data)
		if e = f.Close(); err == nil {
			err = e
		}
	}
	if err != nil {
		return nil, err
	}
	d.cert, err = tls.X509KeyPair(data, data)
	if err != nil {
		return nil, err
	}
	d.dir = filepath.Join(dir, fingerprint(d.cert.Certificate[0]))
	return d, os.MkdirAll(d.dir, 0700)
}

func validPin(pin string) bool {
	data, err := hex.DecodeString(pin)
	return err == nil && len(data) == 32 && pin == strings.ToLower(pin)
}

func (d *desktop) save(p device) error {
	var previous device
	if p.Expires != 0 {
		previous, _ = d.readPair(p.Pin)
	}
	err := d.writePair(p)
	if err == nil && p.Expires != 0 {
		d.browser.invalidateGrants(previous.shared())
		d.browser.prune(p.Pin, nil)
		d.receipts.clear(p.Pin)
	}
	return err
}

func (d *desktop) writePair(p device) error {
	if !validPin(p.Pin) || !validPolicy(p.Policy) {
		return errors.New(i18n.Wire("identity.invalid"))
	}
	previous, err := readPairRecord(filepath.Join(d.dir, p.Pin+".json"))
	if err == nil {
		if _, err := decodePair(previous, p.Pin); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, group := range []*folderGrants{p.Folders, p.Deposits, p.FrozenFolders} {
		if group != nil && len(*group) > maxGrants {
			return errPairRecord
		}
	}
	// Older daemons require a parseable phone IP even before the first verified LAN route.
	if !p.isComputer() && p.IP == "" && validPin(p.Discovery) {
		p.IP = net.IPv4zero.String()
	}
	if err := p.validateRecord(); err != nil {
		return err
	}
	fields, err := mergeRecord(previous, struct {
		SchemaVersion int `json:"schemaVersion"`
		device
	}{storageSchema, p})
	if err != nil {
		return err
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if len(data) > maxPairRecord {
		return errPairRecord
	}
	f, err := privatefile.CreateTemp(d.dir, ".pair-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(d.dir, p.Pin+".json"))
}

const maxPairRecord = 4 << 20
const storageSchema = 1

var errUnsupportedRecord = errors.New("unsupported storage schema or peer policy")

// Inspect the version before decoding fields whose types may have changed.
func checkStorageSchema(data []byte, pair bool) error {
	var header struct {
		SchemaVersion json.RawMessage `json:"schemaVersion"`
		Policy        json.RawMessage
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return err
	}
	if header.SchemaVersion != nil {
		var version int
		if json.Unmarshal(header.SchemaVersion, &version) != nil || version != storageSchema {
			return errUnsupportedRecord
		}
	}
	if pair && header.Policy != nil {
		var policy *string
		if json.Unmarshal(header.Policy, &policy) != nil || policy == nil || !validPolicy(*policy) {
			return errUnsupportedRecord
		}
	}
	return nil
}

var errPairRecord = errors.New(i18n.Wire("identity.record"))

func readPairRecord(path string) ([]byte, error) {
	data, err := fileops.ReadPrivateRecord(path, maxPairRecord)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err
		}
		return nil, transferProblem("", "", errPairRecord, err)
	}
	return data, err
}

func (d *desktop) readPair(pin string) (device, error) {
	if !validPin(pin) {
		return device{}, errors.New(i18n.Wire("identity.invalid"))
	}
	data, err := readPairRecord(filepath.Join(d.dir, pin+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return device{}, os.ErrNotExist
	}
	if err != nil {
		return device{}, err
	}
	return decodePair(data, pin)
}

func (p device) validateRecord() error {
	computer, inviter := p.isComputer(), p.isInviter()
	if (net.ParseIP(p.IP) == nil && !(p.IP == "" && computer)) || !validPolicy(p.Policy) ||
		p.Expires != 0 && (p.Policy != "" || p.Clipboard || p.ImageClipboard || p.ClipSync != 0) ||
		(p.Folders != nil || p.Deposits != nil || p.FrozenFolders != nil) && p.Expires != 0 ||
		p.Port < 0 || p.Port > 65535 || p.Inviter && !computer ||
		p.TailIP != "" && (!computer || inviter || p.Policy == "" || !tailAddress(net.ParseIP(p.TailIP))) ||
		p.TailHint != "" && (!computer || inviter || p.Expires != 0 || p.TailIP != "" || !tailAddress(net.ParseIP(p.TailHint))) ||
		p.Bind != "" && (p.Port == 0 || net.ParseIP(p.Bind) == nil) {
		return errPairRecord
	}
	return nil
}

func decodePair(data []byte, pin string) (device, error) {
	if err := checkStorageSchema(data, true); err != nil {
		if errors.Is(err, errUnsupportedRecord) {
			return device{}, err
		}
		return device{}, errPairRecord
	}
	var p device
	if json.Unmarshal(data, &p) != nil || p.Pin != pin {
		return device{}, errPairRecord
	}
	if err := p.validateRecord(); err != nil {
		return device{}, err
	}
	if !p.isComputer() && p.IP == net.IPv4zero.String() && validPin(p.Discovery) {
		p.IP = ""
	}
	return p, nil
}

func (d *desktop) latest(p device) device {
	if saved, err := d.readPair(p.Pin); err == nil {
		return saved
	}
	return p
}

func (d *desktop) devices() ([]device, error) {
	var out []device
	files, err := os.ReadDir(d.dir)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		pin := strings.TrimSuffix(f.Name(), ".json")
		p, err := d.readPair(pin)
		if errors.Is(err, errUnsupportedRecord) {
			diag.Note(diag.Devices, err, diag.Detail{PeerRef: diag.Peer(pin)})
			continue
		}
		if err != nil {
			return nil, err
		}
		if p.expired() {
			if err := d.forget(p.Pin); err != nil {
				return nil, err
			}
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

func (d *desktop) paired(pin string) bool {
	p, err := d.readPair(pin)
	return err == nil && !p.expired()
}

func (d *desktop) forget(pin string) error {
	if !validPin(pin) {
		return errors.New(i18n.Wire("identity.invalid"))
	}
	d.pairs.Lock()
	defer d.pairs.Unlock()
	previous, err := d.readPair(pin)
	if errors.Is(err, errUnsupportedRecord) {
		return err
	}
	err = os.Remove(filepath.Join(d.dir, pin+".json"))
	if err == nil || errors.Is(err, os.ErrNotExist) {
		d.phonePaths.Delete(pin)
		d.browser.invalidateGrants(previous.shared())
		d.browser.prune(pin, nil)
		d.receipts.clear(pin)
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (d *desktop) updateRoute(ctx context.Context, p device) error {
	d.pairs.Lock()
	defer d.pairs.Unlock()
	if ctx.Err() != nil || !d.paired(p.Pin) {
		return errors.New(i18n.Wire("pair.invalid"))
	}
	saved, err := d.readPair(p.Pin)
	if err != nil {
		return err
	}
	saved.IP, saved.IPv4, saved.IPv6, saved.Discovery = p.IP, p.IPv4, p.IPv6, p.Discovery
	return d.save(saved)
}

func (d *desktop) publish(ctx context.Context, p device, target folderTarget, temp, name string, verified os.FileInfo) (string, error) {
	d.pairs.Lock()
	defer d.pairs.Unlock()
	current, err := d.readPair(p.Pin)
	if ctx.Err() != nil || err != nil || current.expired() || current.Expires != p.Expires {
		return "", errors.New(i18n.Wire("pair.invalid"))
	}
	path, err := publishDownload(target, temp, name, verified)
	if err == nil {
		d.browser.invalidatePath(target.dir, false)
	}
	return path, err
}
