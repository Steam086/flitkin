package cli

import (
	"fmt"
	"io"
	"regexp"
	"slices"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

var operationName = regexp.MustCompile("^[a-z][a-z0-9_]{0,39}$")

func printStats(w io.Writer, st api.ServerStats) {
	fmt.Fprintf(w, i18n.Text("stats.header"), st.StartedAt.UTC().Format(time.RFC3339), time.Duration(st.UptimeMS)*time.Millisecond)
	ms := func(n uint64) float64 { return float64(n) / 1e6 }
	names := api.ScanOperations()
	var extra []string
	for name := range st.Operations {
		if !slices.Contains(names, name) && operationName.MatchString(name) {
			extra = append(extra, name)
		}
	}
	slices.Sort(extra)
	for _, name := range append(names, extra...) {
		a, ok := st.Operations[name]
		if !ok {
			continue
		}
		fmt.Fprintf(w, i18n.Text("stats.requests"), name, a.Requests, a.Succeeded, a.Failed, a.Canceled, a.Disconnected, a.TimedOut, a.Rejected, a.Active, a.Peak)
		if a.Duration.Samples == 0 {
			continue
		}
		fmt.Fprintf(w, i18n.Text("stats.scans"), a.Scans, a.Directories, a.Entries, a.ReadDirs, a.Lstats, a.CheckLstats, a.Filtered, a.Skipped, a.Returned)
		if st.MetadataCache {
			fmt.Fprintf(w, i18n.Text("stats.cache"), a.CacheHits, a.CacheLookups, a.FullDirs, a.PartialDirs, a.TargetLstats, a.BulkCalls, a.BulkRows, a.CacheBypasses, a.CacheFallbacks)
		}
		if a.Verifications+a.Uncertain+a.BulkCalls+a.StatAt != 0 {
			fmt.Fprintf(w, i18n.Text("stats.validation"), a.Verifications, a.Uncertain, a.StatAt, a.VerifiedRows, ms(a.BulkReadNS), ms(a.BulkCompareNS), a.BulkPeak)
		}
		d := a.Duration
		fmt.Fprintf(w, i18n.Text("stats.latency"), ms(d.MeanNS), ms(d.MaxNS), ms(d.P50NS), ms(d.P95NS), ms(d.P99NS))
		fmt.Fprintf(w, i18n.Text("stats.time"), ms(d.TotalNS), ms(a.WalkNS), ms(a.SortNS), ms(a.WriteNS), ms(a.SlotNS))
		if a.SlotWaitNS != 0 || a.QueueWaitNS != 0 {
			fmt.Fprintf(w, i18n.Text("stats.wait"), ms(a.SlotWaitNS), ms(a.QueueWaitNS))
		}
		fmt.Fprintf(w, i18n.Text("stats.writes"), a.WrittenBytes, a.Frames, a.WriteErrors, a.Aborted)
		if a.FirstBatch.Samples > 0 {
			fmt.Fprintf(w, i18n.Text("stats.firstBatch"), ms(a.FirstBatch.P50NS))
		}
		fmt.Fprintln(w)
	}
	if m := st.Media; m.Duration.Samples != 0 {
		fmt.Fprintf(w, i18n.Text("stats.media"), m.Duration.Samples, m.Items, m.Busy, m.Hits, m.Lookups, m.CacheBytes,
			ms(m.FirstFrame.MeanNS), ms(m.Duration.MeanNS))
	}
	idx := st.Snapshots
	ratio := i18n.Text("stats.na")
	if idx.Queries > 0 {
		ratio = fmt.Sprintf("%.1f%%", 100*idx.HitRatio)
	}
	fmt.Fprintf(w, i18n.Text("stats.snapshots"), idx.Active, idx.Bytes, idx.PeakBytes, idx.Created, idx.Hits, idx.Queries, ratio, idx.Expired, idx.Evicted)
	h := st.Handles
	fmt.Fprintf(w, i18n.Text("stats.handles"), h.Retained, h.Created, h.Hits, h.Lookups, h.Evicted, h.Pruned)
	p := st.Slots
	fmt.Fprintf(w, i18n.Text("stats.slots"), p.Active, p.Capacity, p.Peak, p.Acquired, p.Rejected, ms(p.HeldNS))
	if p.SessionLimit > 0 {
		fmt.Fprintf(w, i18n.Text("stats.streams"), p.Sessions, p.SessionLimit, p.PeakSessions, p.SessionRejected, p.Writers, p.PeakWriters)
		fmt.Fprintf(w, i18n.Text("stats.treeWait"), p.Waiting, p.PeakWaiting, ms(p.WaitNS), p.Timeouts, p.Yields, p.Resumed)
		fmt.Fprintf(w, i18n.Text("stats.frameBuffer"), p.BufferBytes, p.PeakBufferBytes, p.QueueFull, st.DirectoryCache.ReaderBytes, st.DirectoryCache.PeakReaderBytes)
	}
	if !st.MetadataCache {
		fmt.Fprintln(w, i18n.Text("stats.cacheUnavailable"))
		return
	}
	c := st.DirectoryCache
	fmt.Fprintf(w, i18n.Text("stats.cacheSummary"), c.Directories, c.Entries, c.NameIndices)
	fmt.Fprintf(w, i18n.Text("stats.memory"), c.Bytes, c.Budget, c.PeakBytes, c.DerivedBytes)
	fmt.Fprintf(w, i18n.Text("stats.hits"), c.Hits, c.Lookups, 100*c.HitRatio, c.Misses, c.Expired, c.IdentityChanges, c.Changed)
	fmt.Fprintf(w, i18n.Text("stats.builds"), c.Builds, c.Published, c.Failed, c.Canceled, c.Stale, c.Active, c.Peak)
	fmt.Fprintf(w, i18n.Text("stats.evictions"), c.Invalidated, c.Evicted, c.OverBudget, c.Fallbacks, c.Coalesced, c.Waits, ms(c.WaitNS))
}
