package api

import "time"

const (
	ScanStats          = "scan-stats"
	ScanBrowse         = "browse"
	ScanSorted         = "sorted"
	ScanNameTree       = "name_tree"
	ScanStreamTree     = "stream_tree"
	ScanFindChild      = "find_child"
	ScanProviderSearch = "provider_search"
)

func ScanOperations() []string {
	return []string{ScanBrowse, ScanSorted, ScanNameTree, ScanStreamTree, ScanFindChild, ScanProviderSearch}
}

type StatsService interface {
	Stats() (ServerStats, error)
}

type ServerStats struct {
	StartedAt      time.Time                 `json:"started_at"`
	UptimeMS       int64                     `json:"uptime_ms"`
	Operations     map[string]OperationStats `json:"operations"`
	Snapshots      SnapshotStats             `json:"sorted_snapshots"`
	Handles        HandleStats               `json:"handles"`
	Slots          SlotStats                 `json:"process_slots"`
	DirectoryCache DirectoryCacheStats       `json:"directory_cache"`
	Media          MediaStats                `json:"media"`
	MetadataCache  bool                      `json:"metadata_cache_implemented"`
}

type MediaStats struct {
	Items      uint64  `json:"items"`
	Busy       uint64  `json:"busy_batches"`
	Lookups    uint64  `json:"cache_lookups"`
	Hits       uint64  `json:"cache_hits"`
	CacheBytes int     `json:"cache_bytes"`
	FirstFrame Latency `json:"first_frame"`
	Duration   Latency `json:"duration"`
}

type Latency struct {
	Samples uint64 `json:"samples"`
	TotalNS uint64 `json:"total_ns"`
	MeanNS  uint64 `json:"mean_ns"`
	MaxNS   uint64 `json:"max_ns"`
	P50NS   uint64 `json:"p50_upper_ns"`
	P95NS   uint64 `json:"p95_upper_ns"`
	P99NS   uint64 `json:"p99_upper_ns"`
}

type OperationStats struct {
	Requests        uint64  `json:"requests"`
	Active          uint64  `json:"active"`
	Peak            uint64  `json:"peak"`
	Succeeded       uint64  `json:"succeeded"`
	Failed          uint64  `json:"failed"`
	Canceled        uint64  `json:"canceled"`
	Disconnected    uint64  `json:"disconnected"`
	TimedOut        uint64  `json:"timed_out"`
	Rejected        uint64  `json:"rejected"`
	Duration        Latency `json:"duration"`
	FirstBatch      Latency `json:"first_batch"`
	EntriesPerFrame float64 `json:"entries_per_frame"`
	ScanWork
}

type DirectoryCacheStats struct {
	ReaderBytes       int     `json:"stream_reader_bytes"`
	PeakReaderBytes   int     `json:"peak_stream_reader_bytes"`
	BuildingBytes     int     `json:"reserved_build_bytes"`
	PeakBuildingBytes int     `json:"peak_reserved_build_bytes"`
	Lookups           uint64  `json:"lookups"`
	Hits              uint64  `json:"hits"`
	Misses            uint64  `json:"misses"`
	HitRatio          float64 `json:"hit_ratio"`
	Expired           uint64  `json:"expired"`
	Changed           uint64  `json:"directory_changes"`
	IdentityChanges   uint64  `json:"identity_changes"`
	Invalidated       uint64  `json:"invalidated"`
	Evicted           uint64  `json:"evicted"`
	OverBudget        uint64  `json:"budget_bypasses"`
	Builds            uint64  `json:"builds"`
	Published         uint64  `json:"published"`
	Failed            uint64  `json:"failed_builds"`
	Canceled          uint64  `json:"canceled_builds"`
	Stale             uint64  `json:"stale_publications_blocked"`
	Coalesced         uint64  `json:"coalesced_loads"`
	Waits             uint64  `json:"waits"`
	WaitNS            uint64  `json:"wait_ns"`
	Fallbacks         uint64  `json:"safety_fallbacks"`
	Directories       int     `json:"directories"`
	Entries           int     `json:"entries"`
	Bytes             int     `json:"estimated_bytes"`
	PeakBytes         int     `json:"peak_estimated_bytes"`
	Budget            int     `json:"budget_bytes"`
	NameIndices       int     `json:"name_indices"`
	DerivedBytes      int     `json:"derived_bytes"`
	Active            int     `json:"active_builds"`
	Peak              int     `json:"peak_builds"`
}

type ScanWork struct {
	CacheLookups     uint64 `json:"cache_lookups"`
	CacheHits        uint64 `json:"cache_hits"`
	CacheBypasses    uint64 `json:"cache_bypasses"`
	CacheFallbacks   uint64 `json:"cache_fallbacks"`
	FullDirs         uint64 `json:"complete_enumerations"`
	PartialDirs      uint64 `json:"partial_enumerations"`
	TargetLstats     uint64 `json:"target_lstat_calls"`
	StatAt           uint64 `json:"fstatat_calls"`
	VerifiedRows     uint64 `json:"fstatat_verified_rows"`
	BulkReadNS       uint64 `json:"bulk_read_ns"`
	BulkCompareNS    uint64 `json:"bulk_compare_ns"`
	BulkPeak         int    `json:"peak_bulk_buffer_bytes"`
	Verifications    uint64 `json:"full_verifications"`
	Uncertain        uint64 `json:"uncertain_fallbacks"`
	BulkCalls        uint64 `json:"bulk_verification_calls"`
	BulkRows         uint64 `json:"bulk_verified_rows"`
	Scans            uint64 `json:"scans"`
	Directories      uint64 `json:"directories"`
	MaxDepth         uint64 `json:"max_depth"`
	ReadDirs         uint64 `json:"read_dir_calls"`
	Entries          uint64 `json:"raw_entries"`
	Lstats           uint64 `json:"lstat_calls"`
	CheckLstats      uint64 `json:"identity_lstat_calls"`
	LstatErrors      uint64 `json:"lstat_errors"`
	Files            uint64 `json:"files"`
	Subdirs          uint64 `json:"subdirectories"`
	Filtered         uint64 `json:"filtered"`
	Skipped          uint64 `json:"offset_skipped"`
	Returned         uint64 `json:"returned"`
	WalkNS           uint64 `json:"walk_including_inline_encoding_ns"`
	SortNS           uint64 `json:"sort_ns"`
	EncodingSamples  uint64 `json:"encoding_samples"`
	EncodingSampleNS uint64 `json:"encoding_sample_ns"`
	EncodedRows      uint64 `json:"encoded_rows"`
	WriteNS          uint64 `json:"write_ns"`
	EncodedBytes     uint64 `json:"encoded_bytes"`
	WrittenBytes     uint64 `json:"written_bytes"`
	WriteErrors      uint64 `json:"write_errors"`
	Frames           uint64 `json:"data_frames"`
	Aborted          uint64 `json:"aborted_scans"`
	ErrorTerminals   uint64 `json:"error_terminals"`
	SlotWaitNS       uint64 `json:"slot_wait_ns"`
	QueueWaitNS      uint64 `json:"queue_wait_ns"`
	SlotNS           uint64 `json:"slot_ns"`
}

type SnapshotStats struct {
	SnapshotUsage
	SnapshotInventory
	HitRatio float64 `json:"hit_ratio"`
}

type SnapshotUsage struct {
	Builds       uint64 `json:"build_requests"`
	Queries      uint64 `json:"reuse_queries"`
	Hits         uint64 `json:"hits"`
	Invalid      uint64 `json:"invalid_queries"`
	EntryLimits  uint64 `json:"entry_limits"`
	MemoryLimits uint64 `json:"memory_limits"`
	Timeouts     uint64 `json:"scan_timeouts"`
	OrderHits    uint64 `json:"order_hits"`
	Sorts        uint64 `json:"sorts"`
}

type SnapshotInventory struct {
	Created     uint64 `json:"created"`
	Invalidated uint64 `json:"invalidated"`
	Expired     uint64 `json:"expired"`
	Evicted     uint64 `json:"evicted"`
	Active      int    `json:"active"`
	Bytes       int    `json:"estimated_bytes"`
	PeakBytes   int    `json:"peak_estimated_bytes"`
}

type HandleStats struct {
	Created  uint64 `json:"created"`
	Retained int    `json:"retained"`
	Lookups  uint64 `json:"lookups"`
	Hits     uint64 `json:"hits"`
	Misses   uint64 `json:"misses"`
	Evicted  uint64 `json:"evicted"`
	Pruned   uint64 `json:"pruned"`
}

type SlotStats struct {
	StartedAt       time.Time `json:"started_at"`
	Capacity        int       `json:"capacity"`
	Active          int       `json:"active"`
	Peak            int       `json:"peak"`
	Acquired        uint64    `json:"acquired"`
	Rejected        uint64    `json:"rejected"`
	Sessions        int       `json:"active_streams"`
	PeakSessions    int       `json:"peak_streams"`
	SessionLimit    int       `json:"stream_limit"`
	SessionRejected uint64    `json:"stream_rejected"`
	Writers         int       `json:"active_writers"`
	PeakWriters     int       `json:"peak_writers"`
	Waiting         int       `json:"waiting"`
	PeakWaiting     int       `json:"peak_waiting"`
	Resumed         uint64    `json:"reacquired"`
	Yields          uint64    `json:"yields"`
	WaitNS          uint64    `json:"wait_ns"`
	Timeouts        uint64    `json:"wait_timeouts"`
	QueueFull       uint64    `json:"queue_full"`
	BufferBytes     int       `json:"frame_buffer_bytes"`
	PeakBufferBytes int       `json:"peak_frame_buffer_bytes"`
	HeldNS          uint64    `json:"held_ns"`
}
