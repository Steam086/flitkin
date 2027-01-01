package diag

func validTransferField(s string) bool {
	switch s {
	case "confirm", "user_cancelled", "timeout", "transport", "invite", "cancelled", "expired", "handshake", "pair_proof", "pair_identity", "pair_receipt",
		"source_stat", "source_changed", "source_read", "folder_write", "folder_read", "offer_write", "offer_read", "offer_invalid", "offer_rejected",
		"approval", "approval_read", "approval_write", "declined", "approval_timeout", "receiver_busy", "resume_read", "resume_write", "payload_read", "payload_write",
		"digest_read", "digest_write", "digest_mismatch", "verify", "receipt_write", "receipt_read", "receipt_lost", "receipt_rejected", "receipt_invalid",
		"receipt_query", "receipt_query_read", "receipt_query_write", "query_connect", "query_unsupported", "query_write", "query_miss", "query_hit", "recovered",
		"inbox_path", "inbox_overlap", "inbox_save", "inbox_prepare", "inbox_queue", "prepare_busy", "inbox_mkdir", "inbox_open", "inbox_space",
		"directory_identity", "identity_changed", "probe_link", "probe_identity", "probe_cleanup", "part_open", "part_stat", "part_space", "part_cleanup",
		"stage_open", "stage_stat", "stage_sync", "stage_identity", "stage_cleanup", "stage_close", "publish", "publish_identity", "publish_copy", "publish_link":
		return true
	}
	return false
}
