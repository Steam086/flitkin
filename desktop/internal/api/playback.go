package api

const (
	VideoPlayback      = "video-playback"
	PlayerWaiting      = "waiting"
	PlayerConnecting   = "connecting"
	PlayerStreaming    = "streaming"
	PlayerReconnecting = "reconnecting"
	PlayerIdle         = "idle"
)

type Playback struct {
	ID, Pin, Name             string
	State, Route, Problem     string
	Delivered, BytesPerSecond int64
}

// Only the launch reply can contain a read capability.
type PlaybackStart struct {
	Playback Playback
	URL      string
}

type PlaybackService interface {
	StartPlayback(string, FolderItem) (PlaybackStart, error)
	StopPlayback(string) error
}
