package diag

func validMediaField(s string) bool {
	switch s {
	case "listen", "serve", "http", "open", "read", "claim", "download", "validate", "connect", "authenticate",
		"manifest", "offer", "confirm", "source", "payload", "digest", "receipt", "receive", "destination", "publish", "stage_cleanup":
		return true
	case "stopped", "expired", "cancelled", "completed", "declined", "approval_timeout", "no_progress", "busy",
		"listen_failed", "accept_failed", "serve_failed", "invalid_network", "invalid_request", "open_failed", "read_failed",
		"write_failed", "flush_failed", "server_error", "handler_panic", "source_changed", "malformed_range", "invalid_range":
		return true
	case "source_denied", "ended", "claimed", "origin", "subnet", "claim_busy", "invalid_session", "invalid_file",
		"range_limit", "content_failed", "already_sent", "player_timeout", "playback_idle", "method", "unexpected_body",
		"upstream_failed", "retry", "invalid_frame", "access_lost", "reconnected":
		return true
	case "setup_failed", "connect_failed", "handshake_failed", "protocol_mismatch", "exporter_failed", "auth_failed",
		"attempts_exhausted", "rejected", "invalid_manifest", "prepare_failed", "directory_changed", "checksum_mismatch",
		"publish_failed", "receipt_rejected", "receipt_uncertain":
		return true
	}
	return false
}
