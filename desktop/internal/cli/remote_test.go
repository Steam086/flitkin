package cli

import (
	"context"
	"testing"

	"flitkin/internal/api"
)

type treeClient struct {
	api.Service
	state     api.Snapshot
	saved     api.Favorite
	submitted api.Batch
	request   api.RemoteRequest
}

func (s *treeClient) Snapshot() (api.Snapshot, error) { return s.state, nil }
func (s *treeClient) Favorites(context.Context, api.FavoriteRequest) ([]api.Favorite, error) {
	return []api.Favorite{s.saved}, nil
}
func (s *treeClient) Remote(ctx context.Context, pin string, q api.RemoteRequest) (api.FolderPage, error) {
	s.request = q
	return api.FolderPage{}, nil
}
func (s *treeClient) SubmitBatch(pin string, b api.Batch) (string, error) {
	s.submitted = b
	return "new", nil
}

func TestDownloadBatchLimit(t *testing.T) {
	for _, n := range []int{9999, 10000, 10001} {
		svc := &treeClient{state: api.Snapshot{IPCVersion: 1, Capabilities: []string{"jobs", "remote"},
			Devices: []api.Device{{Pin: "abc", Name: "host"}}}}
		args := []string{"remote", "download", "--detach"}
		for range n {
			args = append(args, "host:/report")
		}
		c := command{ctx: t.Context(), Service: svc, out: result{}, flags: map[string]string{}}
		if err := c.parse(args); err != nil {
			t.Fatal(err)
		}
		err := c.run()
		if n > 10000 {
			if api.Code(err) != "INVALID_ARGUMENT" || svc.submitted.Kind != "" {
				t.Fatal("oversize batch reached the daemon", err)
			}
		} else if err != nil || len(svc.submitted.Remote) != n {
			t.Fatal(n, err)
		}
	}
}

func TestRemoteTreeCapabilitiesAndPinnedFavorites(t *testing.T) {
	svc := &treeClient{state: api.Snapshot{IPCVersion: 1, Capabilities: []string{"jobs", "remote"}, Devices: []api.Device{{Pin: "abc", Name: "host"}}}, saved: api.Favorite{Pin: "abc", GrantID: "pinned", Path: "/one/file", ID: "fav"}}
	run := func(want string, args ...string) {
		t.Helper()
		c := command{ctx: t.Context(), Service: svc, out: result{}, flags: map[string]string{}}
		if err := c.parse(append([]string{"remote"}, args...)); err != nil {
			t.Fatal(err)
		}
		if err := c.run(); want == "" && err != nil || want != "" && api.Code(err) != want {
			t.Fatal(args, err)
		}
	}
	run("UNSUPPORTED_CAPABILITY", "download", "@fav", "--detach")
	run("UNSUPPORTED_CAPABILITY", "search", "host:/", "text")
	run("UNSUPPORTED_CAPABILITY", "download", "host:/one", "--recursive", "--detach")
	if svc.submitted.Kind != "" || svc.request.Op != "" {
		t.Fatal("tried old protocol")
	}
	svc.state.Capabilities = append(svc.state.Capabilities, api.RemoteTree)
	run("INVALID_ARGUMENT", "download", "host:/one", "host:/two", "--recursive")
	run("INVALID_ARGUMENT", "download", "@fav", "host:/two", "--detach")
	run("INVALID_ARGUMENT", "upload", "host:/one", "--recursive")
	run("INVALID_ARGUMENT", "download", "host:/one", "--recursive", "--tree-hash", "wrong")
	run("INVALID_ARGUMENT", "download", "host:/one/file", "--tree-hash", "wrong")
	run("WRONG_TYPE", "ls", "@fav")
	run("", "download", "@fav", "--detach")
	if svc.submitted.GrantID != "pinned" || svc.submitted.Remote[0] != "/one/file" {
		t.Fatal(svc.submitted)
	}
	svc.state.Devices = []api.Device{{Pin: "abcdef", Name: "abc"}}
	run("DEVICE_NOT_FOUND", "download", "@fav", "--detach")
}
