package api

import (
	"context"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"flitkin/internal/i18n"
)

const ComputerLAN = "computer-lan"
const ClipboardLimit = 1 << 20
const MaxBatchFiles = 10000

type PairDecision struct{ Allow, Trusted bool }
type ConfirmPair func(context.Context, string, string) PairDecision

type OfferedFile struct {
	Name string
	Size int64
}
type Offer struct {
	ID, Name, Pin string
	Files         []OfferedFile
	Until         time.Time
}

type DeviceIcon string

const (
	IconDefault     DeviceIcon = ""
	IconLaptop      DeviceIcon = "laptop"
	IconWorkstation DeviceIcon = "workstation"
	IconLinux       DeviceIcon = "linux"
	IconMac         DeviceIcon = "mac"
	IconAndroid     DeviceIcon = "android"
	IconWindows     DeviceIcon = "windows"
	IconServer      DeviceIcon = "server"
	IconMiniPC      DeviceIcon = "mini-pc"
)

func (id DeviceIcon) Valid() bool {
	switch id {
	case IconDefault, IconLaptop, IconWorkstation, IconLinux, IconMac, IconAndroid, IconWindows, IconServer, IconMiniPC:
		return true
	}
	return false
}

type Device struct {
	Expires           int64 `json:",omitempty"`
	Pin, Name, Policy string
	OS                string     `json:",omitempty"`
	Icon              DeviceIcon `json:",omitempty"`
	Clipboard         bool       `json:",omitempty"`
	ClipSync          uint8      `json:",omitempty"`
	ClipReady         bool       `json:",omitempty"`
	ClipNotice        string     `json:",omitempty"`
	ClipNoticeExpires int64      `json:",omitempty"`
	ClipNoticeSize    uint32     `json:",omitempty"`
	ClipNoticeImage   bool       `json:",omitempty"`
	ClipNoticeDirect  bool       `json:",omitempty"`
	ImageClipboard    bool       `json:",omitempty"`
	Manual            bool       `json:",omitempty"`
	Inviter           bool       `json:",omitempty"`
}

func DeviceName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", i18n.Error("device.nameRequired")
	}
	if !utf8.ValidString(name) || strings.IndexFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		return "", i18n.Error("device.nameInvisible")
	}
	if utf8.RuneCountInString(name) > 64 {
		return "", i18n.Error("device.nameTooLong")
	}
	return name, nil
}

type Diagnostic struct {
	TailWarning            string `json:",omitempty"`
	PhoneIP, DesktopIP     string
	PhoneNode, DesktopNode string
	Path, Origin           string
	Micros                 int64
	At                     time.Time
}

type LANEvent struct {
	Method    string    `json:"method"`
	Previous  string    `json:"previous,omitempty"`
	Endpoint  string    `json:"endpoint"`
	At        time.Time `json:"at"`
	ElapsedMS int64     `json:"elapsed_ms"`
}

type Presence struct {
	LostAt             time.Time `json:",omitzero"`
	LANIssue           string    `json:",omitempty"`
	TailIssue          string    `json:",omitempty"`
	LANEvent           *LANEvent `json:",omitempty"`
	LANEndpoint        string    `json:",omitempty"`
	LANPeer, TailPeer  string
	Sending, Receiving string
	LastTest           *Diagnostic `json:",omitempty"`
	HintSent           bool
	Standby            bool
	Sleeping           bool `json:",omitempty"`
	Parked             bool `json:",omitempty"`
	Text               string
	Online, Offline    bool
	At                 time.Time
}

type Transfer struct {
	FileVersion                          string `json:",omitempty"`
	BatchID                              string `json:",omitempty"`
	Route                                string
	Digest                               string `json:",omitempty"`
	Direction                            string
	At                                   time.Time
	Path, Name, Peer, Pin                string
	Size, ElapsedMillis                  int64
	Status, Reason, ID                   string
	Temporary, OneShot, Unsaved, Missing bool
}

const (
	Sent      = "sent"
	Received  = "received"
	Confirmed = "confirmed"
	Uncertain = "uncertain"
	Failed    = "failed"
	Stopped   = "stopped"
)

type File struct {
	Path      string
	Temporary bool
}

const (
	Send     = "send"
	Upload   = "upload"
	Download = "download"
)

const RemoteTree = "remote-tree"
const LiveSearch = "live-search"

const (
	MaxSearchQueryBytes  = 220
	MaxSearchResults     = 256
	SearchAccessInterval = 5 * time.Second
	SearchIndexLifetime  = 2 * time.Minute
)

type SearchUpdate struct {
	Refreshing     bool `json:",omitempty"`
	Query          string
	Scanned, Total int
	Done           bool
	Partial        string
	Page           FolderPage
	Spans          [][][2]int
}
type SearchService interface {
	Search(context.Context, string, RemoteRequest, <-chan string, func(SearchUpdate) error) error
}

type Favorite struct {
	ID, Pin, GrantID, Path string
	Directory              bool
}

type FavoriteRequest struct {
	Op, Pin, ID, Path, GrantID string
}

type RemoteRequest struct {
	GrantID   string `json:",omitempty"`
	Query     string `json:",omitempty"`
	Recursive bool   `json:",omitempty"`
	Op        string
	Paths     []string
}

type Batch struct {
	DiagnosticTrace uint64   `json:"-"`
	QuickConnect    bool     `json:",omitempty"`
	GrantID         string   `json:",omitempty"`
	Recursive       bool     `json:",omitempty"`
	TreeHash        string   `json:",omitempty"`
	Remote          []string `json:",omitempty"`
	Kind            string
	Files           []File
	Parent          string
	Items           []FolderItem
	Resume, Wait    bool
}

func FileSendBatch(files []File, wait bool) Batch {
	return Batch{Kind: Send, Files: files, Wait: wait, QuickConnect: !wait}
}

type Job struct {
	ConnectAttempts  int    `json:",omitempty"`
	ConnectIssue     string `json:",omitempty"`
	ConnectRemaining int    `json:",omitempty"`

	Destination     string `json:",omitempty"`
	Kind, ErrorCode string
	Manifest        []OfferedFile `json:",omitempty"`
	Target          Device
	Waiting         bool
	ID              string
	Count, Index    int
	Active          *Transfer
	Sent, Total     int64
	Started, Done   bool
	Results         []Transfer
	Error           string
}

type InboxNotice struct {
	ID, Peer, Name, Problem string
	Count, Saved            int
	Bytes, Total, Done      int64
	Started, Finished       time.Time
	Samples                 []Transfer
}

type Snapshot struct {
	DaemonInstance     string        `json:",omitempty"`
	Playback           *Playback     `json:",omitempty"`
	Receiving          *InboxNotice  `json:",omitempty"`
	Arrivals           []InboxNotice `json:",omitempty"`
	LANGeneration      uint64
	Inbox              string
	ClipboardAvailable bool
	Version            string
	IPCVersion         int
	Capabilities       []string
	Aliases            map[string]string
	Offer              *Offer            `json:",omitempty"`
	TailAvailable      bool              `json:",omitempty"`
	TailDiscoverable   bool              `json:",omitempty"`
	TailPairRequests   []TailPairRequest `json:",omitempty"`
	LocalPin           string
	TailIPs            []string
	PID                int
	Devices            []Device
	States             map[string]Presence
	Running            string
	Received           *Transfer
}

const PairBLE = "pair-ble"
const AutomaticBLE = "automatic-ble"
const AutomaticLAN = "automatic-lan"
const RestartDaemon = "restart-daemon"
const NearbyReplySize = 16 + 12 + 4 + 2*16 + 16

type Nearby struct {
	ReplyID string       `json:",omitempty"`
	Reply   func([]byte) `json:"-"`
	Code    string
	Service string
	Records map[string][]byte
	Until   time.Time
}

type PairRequest struct {
	PhoneRequests <-chan string `json:"-"`
	Bluetooth     bool
	Discover      bool
	IP            string
	Dual          bool
}

type PairCandidate struct {
	Phone     netip.Addr `json:",omitzero"`
	Requested bool       `json:",omitempty"`
	ID        string
	V4, V6    netip.AddrPort
}

type Invite struct {
	Beacon     *Nearby         `json:",omitempty"`
	LocalID    string          `json:",omitempty"`
	Candidates []PairCandidate `json:",omitempty"`
	Dual       bool            `json:",omitempty"`
	Text, Code string
	Port       int
	Until      time.Time
}

type JoinRequest struct {
	IP, Port, Code string
	LocalID        string `json:",omitempty"`
}

func (q JoinRequest) Endpoint() (netip.AddrPort, error) {
	return q.validate(true)
}

// Accept the displayed three-digit groups only at the user input boundary.
func PairCodeInput(text string) string {
	code := strings.TrimSpace(text)
	if len(code) > 3 && code[3] == ' ' {
		return code[:3] + code[4:]
	}
	return code
}

func ParseJoinText(text string) (JoinRequest, bool) {
	endpoint, code, hasCode := strings.Cut(strings.TrimSpace(text), "#")
	addr, err := netip.ParseAddrPort(endpoint)
	if err != nil {
		return JoinRequest{}, false
	}
	q := JoinRequest{IP: addr.Addr().String(), Port: strconv.Itoa(int(addr.Port())), Code: PairCodeInput(code)}
	_, err = q.validate(hasCode)
	return q, err == nil
}

func (q JoinRequest) validate(requireCode bool) (netip.AddrPort, error) {
	ip, err := netip.ParseAddr(q.IP)
	if err != nil || ip.Zone() != "" || ip.Is4In6() || !(ip.Is4() && ip.IsPrivate() || ip.Is6() && ip.As16()[0]&0xe0 == 0x20) {
		return netip.AddrPort{}, i18n.Error("join.ip")
	}
	port, err := strconv.ParseUint(q.Port, 10, 16)
	if err != nil || port == 0 {
		return netip.AddrPort{}, i18n.Error("join.port")
	}
	if _, err := strconv.ParseUint(q.Code, 10, 32); requireCode && (err != nil || len(q.Code) != 6) {
		return netip.AddrPort{}, i18n.Error("join.code")
	}
	return netip.AddrPortFrom(ip, uint16(port)), nil
}

type FolderGrant struct {
	ID, Path, Name string
	Tail           bool
	Frozen         bool   `json:",omitempty"`
	Access         string `json:",omitempty"`
	Until          int64
}

const (
	PreviewLimit = 16 << 20
	ResumeMin    = 8 << 20
	AddFiles     = "add"
	DropOnly     = "drop"
)

func RootAccessCode(access string) byte {
	switch access {
	case "":
		return 1
	case AddFiles:
		return 2
	case DropOnly:
		return 3
	}
	return 0
}

func (v FolderItem) Access() string {
	switch v.RootAccess {
	case 2:
		return AddFiles
	case 3:
		return DropOnly
	}
	return ""
}

type FolderItem struct {
	RootAccess     byte `json:",omitempty"`
	Resume         bool `json:",omitempty"`
	ID, Name       string
	Size, Modified int64
}

type BrowseRequest struct {
	Parent  string
	Upload  string
	Mkdir   string
	Resume  bool
	Offset  uint32
	File    *FolderItem
	Preview bool
}

type RemoteMatch struct {
	GrantID, Path  string
	Size, Modified int64
}

type DownloadTree struct {
	Bytes              int64
	Directories, Files []string
	Hash               string
}

type FolderPage struct {
	LimitedProvider  bool          `json:",omitempty"`
	Media            bool          `json:",omitempty"`
	FoundOffset      uint32        `json:",omitempty"`
	Trail            []FolderItem  `json:",omitempty"`
	Matches          []RemoteMatch `json:",omitempty"`
	Tree             *DownloadTree `json:",omitempty"`
	Route            string
	Items            []FolderItem
	More             bool
	Saved, LocalPath string
	Preview          []byte `json:",omitempty"`
}

type FolderAccess struct {
	At                  time.Time
	Route, Action, Name string
}

type ShareRequest struct {
	IP              string
	Paths           []string
	Confirm, Campus bool
}

type ShareState struct {
	Link                           string
	Until                          time.Time
	Pending, Peer, Result, Contact string
	Prompt                         uint64
	Total, Sent, Traffic           int64
	Complete                       int
}

const ShareRequestExpired = "SHARE_REQUEST_EXPIRED"

type ShareSession interface {
	Status() (ShareState, error)
	Approve(prompt uint64, allow bool) error
	Close() error
}

const OneShotTransfer = "oneshot-transfer"

type OneShotSendRequest struct {
	IP            string
	Paths         []string
	Confirm, Dual bool
}

type OneShotSendState struct {
	QR, Code, ShortID     string
	Until                 time.Time
	Dual                  bool
	Pending, Peer, Result string
	Error                 string
	Prompt                uint64
	Total, Sent           int64
	Complete, FileCount   int
}

type OneShotSendSession interface {
	Status() (OneShotSendState, error)
	Approve(prompt uint64, allow bool) error
	Close() error
}

type OneShotCandidate struct {
	ID    string
	V4    netip.AddrPort
	V6    netip.AddrPort
	Until time.Time
}

type OneShotReceiveRequest struct {
	QR    string
	IP    string
	Port  int
	IP2   string
	Port2 int
	Code  string
}

type OneShotReceiveState struct {
	Stage               string
	Peer                string
	Files               []OfferedFile
	Until               time.Time
	Prompt              uint64
	Total, Received     int64
	Complete, FileCount int
	Result, Error       string
}

type OneShotReceiveSession interface {
	Status() (OneShotReceiveState, error)
	Approve(prompt uint64, allow bool) error
	Close() error
}

type OneShotService interface {
	OneShotSend(ctx context.Context, req OneShotSendRequest) (OneShotSendSession, error)
	OneShotBrowse(ctx context.Context, show func([]OneShotCandidate)) error
	OneShotReceive(ctx context.Context, req OneShotReceiveRequest) (OneShotReceiveSession, error)
}

type Service interface {
	Snapshot() (Snapshot, error)
	RefreshLAN(selected string) error
	SetAlias(name, pin string) error
	SetInbox(path string) error
	Probe(ctx context.Context, pin string) error
	Diagnose(ctx context.Context, pin string, tail bool) (Diagnostic, error)
	Reconnect(pin string) error
	Rediscover(ctx context.Context, pin string, show func(Nearby)) (Device, error)
	SetRoute(pin, mode string) error
	SetComputerTailIP(ctx context.Context, pin, ip string) error
	SetComputerLAN(ctx context.Context, pin, endpoint string) error
	SetTrusted(pin string, trusted bool) error
	Decide(id string, allow bool) error
	SetClipboard(pin string, allow bool) error
	SetImageClipboard(pin string, allow bool) error
	SetClipSync(pin string, field int, allow bool) error
	ClipAction(pin, action, token string) error
	Folders(pin string) ([]FolderGrant, error)
	Favorites(context.Context, FavoriteRequest) ([]Favorite, error)
	Remote(context.Context, string, RemoteRequest) (FolderPage, error)
	Browse(context.Context, string, BrowseRequest) (FolderPage, error)
	FolderActivity(pin string, clear bool) ([]FolderAccess, error)
	GrantFolder(pin string, folder FolderGrant) error
	UpdateFolder(pin string, before, after FolderGrant) error
	RevokeFolder(pin, id string) error
	SendClipboard(ctx context.Context, pin, text string) error
	Rename(pin, name string) error
	SetDeviceDisplay(pin, name string, icon DeviceIcon) error
	Forget(pin string) error
	Pair(ctx context.Context, req PairRequest, show func(Invite), confirm ConfirmPair) (Device, error)
	Join(ctx context.Context, req JoinRequest, confirm ConfirmPair) (Device, error)
	Submit(pin string, files []File, wait bool) (string, error)
	SubmitBatch(pin string, b Batch) (string, error)
	Jobs() ([]Job, error)
	Job(id string, offset int) (Job, error)
	Cancel(id string) error
	History() ([]Transfer, error)
	Delete(ids []string) (map[string]bool, error)
	Share(ctx context.Context, req ShareRequest) (ShareSession, error)
}

func ReadSnapshot(ctx context.Context, svc Service) (Snapshot, error) {
	if client, ok := svc.(interface {
		SnapshotContext(context.Context) (Snapshot, error)
	}); ok {
		return client.SnapshotContext(ctx)
	}
	return svc.Snapshot()
}

func ReadJob(ctx context.Context, svc Service, id string, offset int) (Job, error) {
	if client, ok := svc.(interface {
		JobContext(context.Context, string, int) (Job, error)
	}); ok {
		return client.JobContext(ctx, id, offset)
	}
	return svc.Job(id, offset)
}
