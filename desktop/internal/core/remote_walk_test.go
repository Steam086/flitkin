package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/cli"
	"flitkin/internal/ipc"
)

func cliResult(t *testing.T, ctx context.Context, want string, args ...string) map[string]any {
	t.Helper()
	var out, log bytes.Buffer
	code := cli.Run(ctx, append(args, "--json"), nil, &out, &log, false)
	var row map[string]any
	must(t, json.Unmarshal(out.Bytes(), &row))
	if want == "" && code != 0 || want != "" && (code == 0 || row["error"].(map[string]any)["code"] != want) || log.Len() != 0 {
		t.Fatalf("CLI %v: %d %s %s", args, code, out.String(), log.String())
	}
	return row
}

func exerciseTree(t *testing.T, ctx context.Context, client *ipc.Client, pin, share, inbox string) string {
	t.Helper()
	dir := filepath.Join(share, "子 目录")
	must(t, os.MkdirAll(filepath.Join(dir, "下级", "空目录"), 0700))
	must(t, os.WriteFile(filepath.Join(dir, ".hidden"), []byte("private"), 0600))
	large := bytes.Repeat([]byte("01234567"), api.ResumeMin/8)
	must(t, os.WriteFile(filepath.Join(dir, "下级", "ONE.txt"), large, 0600))
	endpoint := pin + ":/共享/子 目录"
	saved := cliResult(t, ctx, "", "remote", "favorite", "add", endpoint)
	favorite := saved["favorites"].([]any)[0].(map[string]any)
	id, grant := favorite["id"].(string), favorite["grant_id"].(string)
	again := cliResult(t, ctx, "", "remote", "favorite", "add", endpoint)
	if again["favorites"].([]any)[0].(map[string]any)["id"] != id {
		t.Fatal("duplicate favorite")
	}
	search := cliResult(t, ctx, "", "remote", "search", "@"+id, "oNe")
	if len(search["matches"].([]any)) != 2 || search["truncated"] != false {
		t.Fatal(search)
	}
	cliResult(t, ctx, "", "remote", "ls", "@"+id+"/下级")
	preview := cliResult(t, ctx, "", "remote", "download", "--recursive", "--dry-run", "@"+id)
	if preview["count"] != float64(3) || len(preview["directories"].([]any)) != 3 {
		t.Fatal(preview)
	}
	if _, err := os.Stat(filepath.Join(inbox, "子 目录")); !os.IsNotExist(err) {
		t.Fatal("dry-run mutated inbox")
	}
	page, err := client.Remote(ctx, pin, api.RemoteRequest{Op: api.Download, Recursive: true, Paths: []string{"/共享/子 目录"}, GrantID: grant})
	must(t, err)
	if page.Tree.Hash != preview["tree_hash"] || page.Tree.Bytes != int64(preview["bytes"].(float64)) {
		t.Fatal("GUI and CLI previews disagree")
	}
	must(t, os.WriteFile(filepath.Join(dir, "下级", "one.txt.bak"), nil, 0600))
	job, err := client.SubmitBatch(pin, api.Batch{Kind: api.Download, Remote: []string{"/共享/子 目录"}, Recursive: true, GrantID: grant, TreeHash: page.Tree.Hash})
	must(t, err)
	cliResult(t, ctx, "FILE_CHANGED", "job", "wait", job)
	existing := filepath.Join(inbox, "子 目录")
	must(t, os.Mkdir(existing, 0700))
	preview = cliResult(t, ctx, "", "remote", "download", "--recursive", "--dry-run", "@"+id)
	submitted := cliResult(t, ctx, "", "remote", "download", "--recursive", "--tree-hash", preview["tree_hash"].(string), "--detach", "@"+id)
	status := cliResult(t, ctx, "", "job", "wait", submitted["job_id"].(string))
	dest := filepath.Join(inbox, "子 目录 (1)")
	if status["status"] != api.Confirmed || status["destination"] != dest || len(status["files"].([]any)) != 4 {
		t.Fatal(status)
	}
	if names, err := os.ReadDir(existing); err != nil || len(names) > 0 {
		t.Fatal("merged existing destination", names, err)
	}
	for _, row := range status["files"].([]any) {
		r := row.(map[string]any)
		rel := strings.TrimPrefix(r["relative_path"].(string), "子 目录/")
		if r["path"] != filepath.Join(dest, rel) || r["route"] != "lan" || r["status"] != api.Confirmed {
			t.Fatal(r)
		}
		data, err := os.ReadFile(r["path"].(string))
		must(t, err)
		source, err := os.ReadFile(filepath.Join(dir, rel))
		must(t, err)
		if !bytes.Equal(source, data) {
			t.Fatal("wrong download", rel)
		}
	}
	if _, err := os.Stat(filepath.Join(dest, ".hidden")); !os.IsNotExist(err) {
		t.Fatal("hidden file published")
	}
	if info, err := os.Stat(filepath.Join(dest, "下级", "空目录")); err != nil || !info.IsDir() {
		t.Fatal("empty folder missing")
	}
	empty := cliResult(t, ctx, "", "remote", "download", "--recursive", "@"+id+"/下级/空目录")
	if empty["status"] != api.Confirmed || empty["count"] != float64(0) || empty["destination"] != filepath.Join(inbox, "空目录") {
		t.Fatal(empty)
	}
	return id
}

func TestRemoteWalkPagesLimitsAndIsolation(t *testing.T) {
	root := api.FolderItem{ID: "grant", Name: "共享", Size: -1, RootAccess: 1, Resume: true}
	drop := api.FolderItem{ID: "drop", Name: "不可见", Size: -1, RootAccess: 3, Resume: true}
	entries := []api.FolderItem{}
	for i := range 2 * pageSize {
		entries = append(entries, api.FolderItem{ID: strconv.Itoa(i), Name: fmt.Sprintf("报告%03d", i), Size: 1})
	}
	entries = append(entries, api.FolderItem{ID: "child", Name: "子目录", Size: -1})
	leaf := api.FolderItem{ID: "leaf", Name: "报告Café.PDF", Size: 7}
	run := func(q api.RemoteRequest, budget int, fail error) (resolved, error) {
		r := remoteResolver{pages: map[string]api.FolderPage{}, remaining: budget}
		r.browse = func(b api.BrowseRequest) (api.FolderPage, error) {
			p := api.FolderPage{Route: "fk:route.lan"}
			switch b.Parent {
			case "":
				p.Items = []api.FolderItem{root, drop}
			case "grant":
				start := int(b.Offset)
				p.Items = entries[start:min(len(entries), start+pageSize)]
				p.More = start+pageSize < len(entries)
			case "child":
				if fail != nil {
					return p, fail
				}
				p.Items = []api.FolderItem{leaf}
			default:
				t.Fatalf("unexpected handle %q", b.Parent)
			}
			return p, nil
		}
		return r.resolve(q)
	}
	search := api.RemoteRequest{Op: "search", Query: "CAFE\u0301", Paths: []string{"/"}}
	result, err := run(search, treeLimit, nil)
	must(t, err)
	if len(result.page.Matches) != 1 || result.page.Matches[0].Path != "/共享/子目录/报告Café.PDF" || result.page.Matches[0].GrantID != "grant" {
		t.Fatal(result)
	}
	search.Query = "报告"
	result, err = run(search, treeLimit, nil)
	must(t, err)
	if !result.page.More || len(result.page.Matches) != maxMatches {
		t.Fatal("missing truncation")
	}
	for _, q := range []api.RemoteRequest{
		{Op: "search", Paths: []string{"/不可见"}, Query: "报告"},
		{Op: api.Download, Recursive: true, Paths: []string{"/不可见"}},
		{Op: "locate", Paths: []string{"/不可见"}},
	} {
		if _, err = run(q, treeLimit, nil); api.Code(err) != "ACCESS_DENIED" {
			t.Fatal(q, err)
		}
	}
	q := api.RemoteRequest{Op: api.Download, Recursive: true, Paths: []string{"/共享"}}
	if _, err := run(q, 100, nil); api.Code(err) != "LIST_LIMIT" {
		t.Fatal(err)
	}
	for _, failure := range []error{context.Canceled, api.Fail("ACCESS_LOST", "revoked")} {
		plan, err := run(q, treeLimit, failure)
		if !errors.Is(err, failure) || plan.page.Tree != nil {
			t.Fatal("partial plan returned", err)
		}
	}
	first, err := run(q, treeLimit, nil)
	must(t, err)
	if len(first.page.Items) != 257 || !first.resume[0] {
		t.Fatal("incomplete plan")
	}
	slices.Reverse(entries)
	leaf.ID = "new"
	second, err := run(q, treeLimit, nil)
	must(t, err)
	if first.page.Tree.Hash != second.page.Tree.Hash {
		t.Fatal("ephemeral IDs or ordering changed preview")
	}
	entries[2].Name = entries[1].Name
	if _, err := run(q, treeLimit, nil); api.Code(err) != "PATH_AMBIGUOUS" {
		t.Fatal(err)
	}
}

func TestDownloadTreeRejectsReplacedDirectory(t *testing.T) {
	inbox := t.TempDir()
	tree, err := newDownloadTree(t.Context(), inbox, &api.DownloadTree{Directories: []string{"a", "a/b"}})
	must(t, err)
	defer tree.root.Close()
	dir := filepath.Join(tree.dest, "b")
	must(t, os.Rename(dir, dir+".moved"))
	must(t, os.Mkdir(dir, 0700))
	if _, err := tree.open("a/b"); err == nil {
		t.Fatal("new directory accepted")
	}
	must(t, os.Remove(dir))
	if os.Symlink(t.TempDir(), dir) == nil {
		if _, err := tree.open("a/b"); err == nil {
			t.Fatal("followed link")
		}
	}
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	if _, err := newDownloadTree(ctx, inbox, &api.DownloadTree{Directories: []string{"new"}}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
