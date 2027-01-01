package core

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"flitkin/internal/api"
)

func TestSearchRechecksEarlierRootDuringNextWalk(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		t.Run(fmt.Sprint("singleSlot=", reverse), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				roots := []api.FolderItem{{ID: "a", Name: "A", Size: -1}, {ID: "b", Name: "B", Size: -1}}
				const route = "LAN"
				query := make(chan string, 1)
				query <- "report"
				release := make(chan struct{})
				seen, hidden := false, false
				live := &liveSearch{ctx: ctx, queries: query,
					singleSlot: func(string) bool { return reverse },
					emit: func(u api.SearchUpdate) error {
						if len(u.Page.Matches) > 0 {
							if hidden {
								t.Fatal("stale names reappeared without a grant check")
							}
							seen = true
						}
						if u.Partial != "" && !hidden {
							hidden = true
							close(release)
						}
						return nil
					},
				}
				r := remoteResolver{route: route, live: live, cache: &searchCache{}, pages: map[string]api.FolderPage{"": {Items: roots, Route: route}}}
				r.roots = func(context.Context) (api.FolderPage, error) {
					if reverse && !hidden {
						t.Error("competing for the only reverse slot")
					}
					return api.FolderPage{Route: route, Items: roots[1:]}, nil
				}
				r.stream = func(id string, emit func(api.RemoteMatch) error) error {
					if id == "a" {
						for i := range 130 {
							if err := emit(api.RemoteMatch{Path: fmt.Sprintf("/report%d", i)}); err != nil {
								return err
							}
						}
						return nil
					}
					select {
					case <-r.ctx.Done():
						return r.ctx.Err()
					case <-release:
						return nil
					}
				}
				_, err := r.resolve(api.RemoteRequest{Op: "search", Paths: []string{"/"}})
				cancel()
				if err != errAccess || !seen || hidden != reverse || len(r.cache.entries) != 0 {
					t.Fatal(err, seen, hidden, len(r.cache.entries) != 0)
				}
			})
		})
	}
}
