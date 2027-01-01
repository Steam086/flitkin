package core

import (
	"fmt"
	"testing"

	"flitkin/internal/api"
)

func TestRemotePaths(t *testing.T) {
	for _, s := range []string{"", ".", "relative", "/a//b", "/a/../b", "/a/.hidden", "/a/b/", "/a/b\\c", "/a/b:c", "/a/\x00"} {
		if _, err := remoteParts(s); err == nil {
			t.Fatal(s)
		}
	}
}

func TestRemoteResolvePagesAndPermissions(t *testing.T) {
	roots := []api.FolderItem{
		{ID: "box", Name: "仅投递", Size: -1, RootAccess: 3, Resume: true},
		{ID: "old", Name: "旧版", Size: -1},
		{ID: "new", Name: "资料", Size: -1, RootAccess: 2, Resume: true},
	}
	run := func(op string, paths ...string) (resolved, error) {
		r := remoteResolver{remaining: 2048, pages: map[string]api.FolderPage{}}
		r.browse = func(q api.BrowseRequest) (api.FolderPage, error) {
			p := api.FolderPage{Route: "Tailscale"}
			if q.Mkdir != "" {
				if q.Parent != "nested" || q.Mkdir != "新 目录" {
					t.Fatalf("unexpected write %+v", q)
				}
				p.Saved = q.Mkdir
				return p, nil
			}
			switch q.Parent {
			case "":
				p.Items = roots
			case "new":
				switch q.Offset {
				case 0:
					for i := range pageSize {
						p.Items = append(p.Items, api.FolderItem{ID: fmt.Sprint(i), Name: fmt.Sprint(i)})
					}
					p.More = true
				case pageSize:
					p.Items = []api.FolderItem{{ID: "nested", Name: "子 目录", Size: -1}}
				default:
					t.Fatal(q)
				}
			case "nested", "old":
				p.Items = []api.FolderItem{{ID: "a", Name: "报告.txt", Size: 1}, {ID: "b", Name: "空", Size: 0}}
			default:
				t.Fatalf("unpermitted browse: %+v", q)
			}
			return p, nil
		}
		return r.resolve(api.RemoteRequest{Op: op, Paths: paths})
	}
	for _, tt := range []struct{ op, path string }{
		{"ls", "/仅投递"}, {"mkdir", "/仅投递/x"}, {api.Download, "/仅投递/x"}, {api.Upload, "/仅投递/子目录"}, {api.Upload, "/旧版"}, {"mkdir", "/旧版/x"},
	} {
		if _, err := run(tt.op, tt.path); api.Code(err) != "ACCESS_DENIED" {
			t.Fatal(tt, err)
		}
	}
	plan, err := run(api.Upload, "/仅投递")
	must(t, err)
	if plan.page.Items[0].ID != "box" {
		t.Fatal(plan)
	}
	plan, err = run(api.Download, "/资料/子 目录/报告.txt", "/旧版/空")
	must(t, err)
	if len(plan.page.Items) != 2 || !plan.resume[0] || plan.resume[1] {
		t.Fatal(plan)
	}
	plan, err = run("locate", "/资料/子 目录")
	must(t, err)
	if plan.page.FoundOffset != pageSize {
		t.Fatal("folder location lost its parent page", plan.page.FoundOffset)
	}
	plan, err = run("mkdir", "/资料/子 目录/新 目录")
	must(t, err)
	if plan.page.Saved != "新 目录" {
		t.Fatal(plan)
	}
	roots = append(roots, api.FolderItem{ID: "ambiguous", Name: "资料", Size: -1})
	if _, err = run("ls", "/资料"); api.Code(err) != "PATH_AMBIGUOUS" {
		t.Fatal(err)
	}
}
