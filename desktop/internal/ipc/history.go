package ipc

import (
	"context"
	"net"
	"slices"
	"time"

	"flitkin/internal/api"
)

const (
	historyBatch = 128
	historyBytes = 128 << 10
)

func sendHistory(ctx context.Context, c net.Conn, source api.HistorySource) (last []api.Transfer, warning error, connected bool) {
	rows := make([]api.Transfer, 0, historyBatch)
	bytes := 0
	var writeErr error
	err := source.WalkHistory(ctx, func(row api.Transfer) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		n := len(row.FileVersion) + len(row.BatchID) + len(row.Route) + len(row.Digest) + len(row.Direction) + len(row.Path) + len(row.Name) + len(row.Peer) + len(row.Pin) + len(row.Status) + len(row.Reason) + len(row.ID)
		if len(rows) == historyBatch || len(rows) > 0 && bytes+n > historyBytes {
			if writeErr = write(c, response{Records: rows, MoreHistory: true}, nil); writeErr != nil {
				return writeErr
			}
			clear(rows)
			rows = rows[:0]
			bytes = 0
		}
		rows = append(rows, row)
		bytes += n
		return nil
	})
	return rows, err, writeErr == nil && ctx.Err() == nil
}

func (cl *Client) History() ([]api.Transfer, error) {
	var rows []api.Transfer
	err := cl.readHistory(context.Background(), func(batch []api.Transfer) error {
		if rows == nil {
			rows = batch
		} else {
			rows = append(rows, batch...)
		}
		return nil
	})
	slices.SortFunc(rows, api.CompareHistory)
	return rows, err
}

func (cl *Client) WalkHistory(ctx context.Context, visit func(api.Transfer) error) error {
	return cl.readHistory(ctx, func(batch []api.Transfer) error {
		for _, row := range batch {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := visit(row); err != nil {
				return err
			}
		}
		return nil
	})
}

func (cl *Client) readHistory(ctx context.Context, visit func([]api.Transfer) error) error {
	c, err := cl.open(ctx, request{Op: "history", StreamHistory: true})
	if err != nil {
		return err
	}
	defer c.Close()
	for {
		c.SetReadDeadline(time.Now().Add(10 * time.Second))
		frame, err := c.read()
		if stop := ctx.Err(); stop != nil {
			return stop
		}
		if stop := visit(frame.Records); stop != nil {
			return stop
		}
		if err != nil || !frame.MoreHistory {
			return err
		}
	}
}

func (cl *Client) HistoryThumbnails(ctx context.Context, ids []string) ([][]byte, error) {
	r, err := cl.callContext(ctx, request{Op: api.HistoryThumbnails, IDs: ids})
	return r.Thumbnails, err
}
