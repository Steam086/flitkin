package cli

import (
	"context"
	"errors"
	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

func (c *command) jobs() error {
	a := c.args
	switch a[0] {
	case "send":
		if !c.valid(2, api.MaxBatchFiles+2, "dry-run", "no-wait", "wait-online", "detach", "timeout", "files-from", "null", "name", "yes") {
			return usage()
		}
		if _, err := c.timeout(); err != nil {
			return err
		}
		d, err := c.device(a[1])
		if err != nil {
			return err
		}
		return c.send(d, a[2:])
	case "jobs":
		if !c.valid(1, 1) {
			return usage()
		}
		list, err := c.Jobs()
		rows := []result{}
		for _, j := range list {
			rows = append(rows, c.jobRow(j))
		}
		c.out["jobs"] = rows
		return err
	}
	if !c.valid(3, 3, "timeout") || c.has("timeout") && a[1] != "wait" {
		return usage()
	}
	c.out["job_id"] = a[2]
	switch a[1] {
	case "cancel":
		if err := c.Cancel(a[2]); err != nil {
			return err
		}
		c.out["status"] = "cancel_requested"
		return nil
	case "wait", "status":
		return c.inspect(a[2], a[1] == "wait", 0)
	}
	return usage()
}

func (c *command) timeout() (time.Duration, error) {
	if !c.has("timeout") {
		return 0, nil
	}
	d, err := time.ParseDuration(c.flags["timeout"])
	if err != nil || d <= 0 {
		return 0, api.Fail("INVALID_ARGUMENT", i18n.Text("cli.badTimeout"))
	}
	return d, nil
}

func (c *command) submit(d api.Device, b api.Batch) error {
	if len(b.Files)+len(b.Items) > api.MaxBatchFiles {
		return usage()
	}
	timeout, err := c.timeout()
	if err != nil {
		return err
	}
	if err := c.require("jobs"); err != nil {
		return err
	}
	c.out["target"] = c.deviceOutput(d)
	c.out["kind"] = b.Kind
	if c.has("dry-run") {
		rows := []result{}
		var size int64
		for _, f := range b.Files {
			info, err := os.Lstat(f.Path)
			if err != nil {
				return err
			}
			row := result{"name": filepath.Base(f.Path), "bytes": info.Size(), "status": "preview", "route": "unknown"}
			if !f.Temporary {
				row["path"] = f.Path
			}
			rows = append(rows, row)
			size += info.Size()
		}
		for _, f := range b.Items {
			rows = append(rows, result{"name": f.Name, "bytes": f.Size, "status": "preview", "route": "unknown"})
			size += f.Size
		}
		c.out["status"], c.out["files"], c.out["count"], c.out["bytes"] = "preview", rows, len(rows), size
		c.out["summary"] = fileSummary{Total: len(rows), NotStarted: len(rows)}
		return nil
	}
	if err := c.ctx.Err(); err != nil {
		return err
	}
	b.Wait = c.has("wait-online")
	b.QuickConnect = b.Kind == api.Send && !b.Wait && !c.has("no-wait") && !d.Manual && d.Policy == "" && d.Expires == 0
	id, err := c.SubmitBatch(d.Pin, b)
	if err != nil {
		return err
	}
	count := len(b.Files) + len(b.Items)
	if b.Kind == api.Download && !b.Recursive {
		count += len(b.Remote)
	}
	c.out["job_id"], c.out["status"], c.out["count"] = id, "submitted", count
	c.out["summary"] = fileSummary{Total: count, NotStarted: count}
	if c.has("detach") {
		return nil
	}
	return c.inspect(id, true, timeout)
}

func (c *command) jobRow(j api.Job) result {
	status := "running"
	switch {
	case j.Done && j.Error == "":
		status = api.Confirmed
	case j.Done && j.ErrorCode == "RECEIPT_UNCERTAIN":
		status = api.Uncertain
	case j.Done && j.ErrorCode == "CANCELLED":
		status = api.Stopped
	case j.Done:
		status = api.Failed
	case j.Waiting:
		status = "waiting"
	}
	r := result{"job_id": j.ID, "kind": j.Kind, "target": c.deviceOutput(j.Target), "status": status,
		"count": j.Count, "index": j.Index, "transferred": j.Sent, "total": j.Total, "active": c.activeOutput(j.Active)}
	if j.ConnectAttempts > 0 {
		r["connect_attempts"] = j.ConnectAttempts
	}
	if j.Waiting && j.ConnectRemaining > 0 {
		r["remaining_seconds"] = j.ConnectRemaining
	}
	if j.ConnectIssue != "" {
		r["connect_issue"] = j.ConnectIssue
	}
	if j.Destination != "" {
		r["destination"] = j.Destination
	}
	return r
}

func route(v string) string {
	switch v {
	case i18n.Wire("route.both"):
		return "both"
	case i18n.Wire("route.lan"):
		return "lan"
	case "Tailscale":
		return "tailscale"
	}
	return "unknown"
}

func waitError(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return api.Fail("WAIT_TIMEOUT", i18n.Text("cli.timeout"))
	}
	return api.Fail("WAIT_INTERRUPTED", i18n.Text("cli.waitStopped"))
}

type fileSummary struct {
	Total        int  `json:"total"`
	Confirmed    int  `json:"confirmed"`
	Failed       int  `json:"failed"`
	Uncertain    int  `json:"uncertain"`
	Stopped      int  `json:"stopped"`
	NotStarted   int  `json:"not_started"`
	Running      int  `json:"running"`
	AllConfirmed bool `json:"all_confirmed"`
}

func (s *fileSummary) update(j api.Job, completed, expected int) {
	// Job reads return only results after the requested offset.
	for _, t := range j.Results {
		switch t.Status {
		case api.Confirmed:
			s.Confirmed++
		case api.Failed:
			s.Failed++
		case api.Uncertain:
			s.Uncertain++
		case api.Stopped:
			s.Stopped++
		}
	}
	s.Total = max(j.Count, expected, completed)
	s.Running = 0
	if j.Active != nil && j.Index >= completed && j.Index < s.Total {
		s.Running = 1
	}
	s.NotStarted = s.Total - completed - s.Running
	s.AllConfirmed = j.Done && j.Error == "" && j.ErrorCode == "" && j.Active == nil &&
		s.Total > 0 && s.Confirmed == s.Total && s.Total == j.Count && s.Total == expected
}

func (c *command) inspect(id string, wait bool, timeout time.Duration) error {
	ctx := c.ctx
	c.out["job_id"] = id
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	var lastProgress time.Time
	var totals fileSummary
	var results []api.Transfer
	var manifest []api.OfferedFile
	for {
		j, err := api.ReadJob(ctx, c.Service, id, len(results))
		if wait && ctx.Err() != nil {
			return waitError(ctx.Err())
		}
		if err != nil {
			return err
		}
		if j.Manifest != nil {
			manifest = j.Manifest
		}
		results = append(results, j.Results...)
		delete(c.out, "connect_issue")
		delete(c.out, "remaining_seconds")
		totals.update(j, len(results), len(manifest))
		c.out["summary"] = totals
		for k, v := range c.jobRow(j) {
			c.out[k] = v
		}
		if !wait || j.Done {
			rows := []result{}
			for i, f := range manifest {
				r := result{"name": f.Name, "bytes": f.Size, "route": "unknown", "status": "not_started"}
				if j.Destination != "" {
					r["relative_path"] = f.Name
				}
				if i < len(results) {
					t := results[i]
					r["name"], r["bytes"], r["route"], r["status"], r["direction"] = t.Name, t.Size, route(t.Route), t.Status, t.Direction
					if t.Direction == api.Received {
						r["path"] = t.Path
					}
					if t.Reason != "" {
						r["reason"] = i18n.Display(t.Reason)
					}
					if t.Digest != "" {
						r["sha256"] = t.Digest
					}
					r["history_saved"], r["elapsed_ms"], r["one_shot"] = !t.Unsaved, t.ElapsedMillis, t.OneShot
				} else if j.Active != nil && i == j.Index {
					r["status"] = "running"
					r["route"] = route(j.Active.Route)
				}
				rows = append(rows, r)
			}
			c.out["files"] = rows
			if j.Error != "" {
				if j.ErrorCode == "" {
					j.ErrorCode = "TRANSFER_FAILED"
				}
				return api.Fail(j.ErrorCode, j.Error)
			}
			return nil
		}
		if !c.has("json") && time.Since(lastProgress) >= time.Second {
			lastProgress = time.Now()
			if j.Waiting {
				fmt.Fprintf(c.log, i18n.Text("cli.waitConnect"), id)
				if j.ConnectRemaining > 0 && j.ConnectAttempts > 0 {
					fmt.Fprintf(c.log, i18n.Text("cli.waitBudget"), j.ConnectAttempts, j.ConnectRemaining)
				}
				if j.ConnectIssue != "" {
					fmt.Fprint(c.log, " · ", valueLabel(j.ConnectIssue))
				}
				fmt.Fprintln(c.log)
			} else if j.Count == 0 {
				fmt.Fprintf(c.log, i18n.Text("cli.preparing"), id)
			} else {
				fmt.Fprintf(c.log, i18n.Text("cli.progress"), id, j.Index+1, j.Count, files.FileSize(j.Sent), files.FileSize(j.Total))
			}
		}
		select {
		case <-ctx.Done():
			return waitError(ctx.Err())
		case <-time.After(250 * time.Millisecond):
		}
	}
}
