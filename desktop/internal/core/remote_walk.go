package core

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
	"golang.org/x/text/unicode/norm"
)

const (
	treeLimit    = 2048
	maxTreeDirs  = 256
	maxTreeDepth = 32
	maxMatches   = api.MaxSearchResults
)

func (r *remoteResolver) walk(trail []api.FolderItem, resume bool, collect func(api.RemoteMatch) error) (resolved, error) {
	var out resolved
	p := &out.page
	p.Trail = trail
	var root, base, parent, grant string
	if len(trail) > 0 {
		last := trail[len(trail)-1]
		root, parent, grant = last.Name, last.ID, trail[0].ID
		for _, v := range trail {
			base += "/" + v.Name
		}
	}
	hash := sha256.New()
	if collect == nil {
		p.Tree = &api.DownloadTree{Directories: []string{root}}
		fmt.Fprintf(hash, "%s\x00%s\x00%s\n", r.pin, grant, base)
	}
	visited := map[string]bool{parent: true}
	dirs := 0
	var walk func(string, string, string, string, int) error
	walk = func(id, full, relative, grant string, depth int) error {
		dirs++
		if collect == nil && (dirs > maxTreeDirs || depth > maxTreeDepth) || depth > streamDepth {
			return api.Fail("LIST_LIMIT", i18n.Wire("remote.depth"))
		}
		if collect != nil && id != "" && r.stream != nil {
			return r.stream(id, func(m api.RemoteMatch) error {
				m.GrantID, m.Path = grant, full+m.Path
				return collect(m)
			})
		}
		if collect != nil && id != "" && r.bulk != nil {
			page, err := r.bulk(id)
			if err != nil {
				return err
			}
			if page.Route != r.route {
				return api.Fail("ROUTE_CHANGED", i18n.Wire("remote.routeChanged"))
			}
			r.remaining -= len(page.Matches)
			if r.remaining < 0 {
				return errSearchLimit
			}
			slices.SortFunc(page.Matches, func(a, b api.RemoteMatch) int { return strings.Compare(a.Path, b.Path) })
			for _, m := range page.Matches {
				if m.Size < 0 {
					dirs++
					if dirs > maxTreeDirs || depth+strings.Count(m.Path, "/") > maxTreeDepth {
						return errSearchLimit
					}
				}
				m.GrantID, m.Path = grant, full+m.Path
				if err := collect(m); err != nil {
					return err
				}
			}
			return nil
		}
		page, err := r.list(id)
		if err != nil {
			return err
		}
		items := slices.Clone(page.Items)
		slices.SortFunc(items, func(a, b api.FolderItem) int { return strings.Compare(a.Name, b.Name) })
		names := make(map[string]bool, len(items))
		for _, item := range items {
			name := norm.NFC.String(item.Name)
			if files.ValidateName(name, files.MaxNameBytes) != nil || item.ID == "" || id == "" && item.Size >= 0 {
				return errManifest
			}
			if names[name] {
				return api.Fail("PATH_AMBIGUOUS", i18n.Wire("search.duplicate"))
			}
			names[name] = true
			if visited[item.ID] {
				return api.Fail("STALE_ENTRY", i18n.Wire("remote.duplicateFolder"))
			}
			visited[item.ID] = true
			g := grant
			if id == "" {
				if item.Access() == api.DropOnly {
					continue
				}
				g = item.ID
			}
			path := full + "/" + name
			if len(path) > 4096 {
				return errPath
			}
			rel := relative + "/" + name
			if collect != nil {
				if err := collect(api.RemoteMatch{GrantID: g, Path: path, Size: item.Size, Modified: item.Modified}); err != nil {
					return err
				}
			} else {
				fmt.Fprintf(hash, "%s\x00%d\x00%d\n", rel, item.Size, item.Modified)
				if item.Size < 0 {
					p.Tree.Directories = append(p.Tree.Directories, rel)
				} else {
					p.Tree.Bytes += item.Size
					p.Tree.Files = append(p.Tree.Files, rel)
					p.Items = append(p.Items, item)
					out.resume = append(out.resume, resume)
				}
			}
			if item.Size < 0 {
				if err := walk(item.ID, path, rel, g, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(parent, base, root, grant, 0); err != nil {
		return resolved{}, err
	}
	p.Route = r.route
	if p.Tree != nil {
		p.Tree.Hash = fmt.Sprintf("%x", hash.Sum(nil))
	}
	return out, nil
}
