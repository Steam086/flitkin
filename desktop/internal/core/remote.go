package core

import (
	"context"
	"strings"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/files"
	"flitkin/internal/i18n"
	"golang.org/x/text/unicode/norm"
)

// Reject .. before normalization can change the authorized root.
func remoteParts(raw string) ([]string, error) {
	if raw == "/" {
		return nil, nil
	}
	if !strings.HasPrefix(raw, "/") || len(raw) > 4096 {
		return nil, errPath
	}
	parts := strings.Split(raw[1:], "/")
	for i, s := range parts {
		parts[i] = norm.NFC.String(s)
		if files.ValidateName(parts[i], files.MaxNameBytes) != nil {
			return nil, errPath
		}
	}
	return parts, nil
}

var (
	errPath   = api.Fail("INVALID_REMOTE_PATH", i18n.Wire("remote.path"))
	errAccess = api.Fail("ACCESS_DENIED", i18n.Wire("remote.denied"))
)

type remoteResolver struct {
	ctx         context.Context
	roots       func(context.Context) (api.FolderPage, error)
	browse      func(api.BrowseRequest) (api.FolderPage, error)
	stream      func(string, func(api.RemoteMatch) error) error
	live        *liveSearch
	child       func(string, string) (api.FolderItem, uint32, error)
	foundOffset uint32
	bulk        func(string) (api.FolderPage, error)
	cache       *searchCache
	pages       map[string]api.FolderPage
	remaining   int
	pin         string
	route       string
}

func (r *remoteResolver) list(parent string) (api.FolderPage, error) {
	if page, ok := r.pages[parent]; ok {
		return page, nil
	}
	var out api.FolderPage
	seen := map[string]bool{}
	for {
		p, err := r.browse(api.BrowseRequest{Parent: parent, Offset: uint32(len(out.Items))})
		if err != nil {
			return out, err
		}
		if r.route != "" && p.Route != r.route {
			return out, api.Fail("ROUTE_CHANGED", i18n.Wire("remote.routeChanged"))
		}
		r.route, out.Route = p.Route, p.Route
		out.Media = p.Media
		out.LimitedProvider = p.LimitedProvider
		r.remaining -= len(p.Items)
		if r.remaining < 0 {
			return out, api.Fail("LIST_LIMIT", i18n.Wire("remote.tooMany"))
		}
		for _, f := range p.Items {
			if seen[f.ID] {
				return out, api.Fail("STALE_ENTRY", i18n.Wire("remote.duplicateID"))
			}
			seen[f.ID] = true
			out.Items = append(out.Items, f)
		}
		if !p.More {
			break
		}
		if len(p.Items) != pageSize {
			return out, errManifest
		}
	}
	r.pages[parent] = out
	return out, nil
}

type resolved struct {
	page   api.FolderPage
	resume []bool
}

func (r *remoteResolver) find(parent, name, grant string) (api.FolderItem, error) {
	if parent != "" && r.child != nil {
		item, offset, err := r.child(parent, name)
		r.foundOffset = offset
		return item, err
	}
	page, err := r.list(parent)
	if err != nil {
		return api.FolderItem{}, err
	}
	var target api.FolderItem
	for _, v := range page.Items {
		if parent == "" && grant != "" && v.ID != grant {
			continue
		}
		if norm.NFC.String(v.Name) != name {
			continue
		}
		if target.ID != "" {
			return api.FolderItem{}, api.Fail("PATH_AMBIGUOUS", i18n.Wire("remote.duplicateName"))
		}
		target = v
	}
	if target.ID != "" {
		return target, nil
	}
	if parent == "" && grant != "" {
		return target, api.Fail("ACCESS_LOST", i18n.Wire("remote.shareLost"))
	}
	return target, api.Fail("REMOTE_NOT_FOUND", i18n.Wire("remote.missing"))
}

func (r *remoteResolver) resolve(q api.RemoteRequest) (resolved, error) {
	var out resolved
	needle, fuzzy := strings.CutPrefix(strings.TrimSpace(q.Query), "?")
	needle = strings.TrimSpace(needle)
	if q.Op == "search" && r.live == nil && (needle == "" || len(q.Query) > api.MaxSearchQueryBytes) {
		return out, api.Fail("INVALID_ARGUMENT", i18n.Wire("remote.query"))
	}
	if q.Recursive && q.Op != api.Download || q.Query != "" && q.Op != "search" {
		return out, errPath
	}
	multi := q.Op == api.Download && !q.Recursive && q.GrantID == ""
	if len(q.Paths) == 0 || len(q.Paths) > api.MaxBatchFiles || !multi && len(q.Paths) != 1 {
		return out, errPath
	}
	for _, raw := range q.Paths {
		parts, err := remoteParts(raw)
		if err != nil {
			return out, err
		}
		if q.GrantID != "" && len(parts) == 0 {
			return out, errPath
		}
		var mkdir string
		switch q.Op {
		case "mkdir":
			if len(parts) < 2 {
				return out, errPath
			}
			mkdir = parts[len(parts)-1]
			parts = parts[:len(parts)-1]
		case api.Download:
			if len(parts) == 0 || !q.Recursive && len(parts) < 2 {
				return out, api.Fail("WRONG_TYPE", i18n.Wire("remote.recursive"))
			}
		case "locate":
			if len(parts) == 0 {
				return out, errPath
			}
		case api.Upload:
			if len(parts) == 0 {
				return out, errPath
			}
		case "ls", "search":
		default:
			return out, errPath
		}
		var target api.FolderItem
		var trail []api.FolderItem
		var resume bool
		for i, name := range parts {
			target, err = r.find(target.ID, name, q.GrantID)
			if err != nil {
				return out, err
			}
			if q.Recursive || q.Op == "search" || q.Op == "locate" {
				trail = append(trail, target)
			}
			leaf := i > 0 && i == len(parts)-1
			anyType := leaf && q.Op == "locate"
			wantFile := leaf && q.Op == api.Download && !q.Recursive
			if !anyType && wantFile != (target.Size >= 0) {
				return out, api.Fail("WRONG_TYPE", i18n.Wire("remote.type"))
			}
			if i == 0 {
				access := target.Access()
				resume = target.Resume
				if access == api.DropOnly && (q.Op != api.Upload || len(parts) != 1) {
					return out, errAccess
				}
				if (q.Op == api.Upload || q.Op == "mkdir") && access == "" {
					return out, errAccess
				}
			}
		}
		if q.Op == "search" {
			return r.search(raw, q.GrantID, trail, needle, fuzzy)
		}
		if q.Recursive {
			return r.walk(trail, resume, nil)
		}
		switch q.Op {
		case "locate":
			out.page.Trail, out.page.Route = trail, r.route
			out.page.Media = r.pages[""].Media
			out.page.LimitedProvider = r.pages[""].LimitedProvider
			if r.child != nil {
				out.page.FoundOffset = r.foundOffset
			} else if len(trail) > 1 {
				for n, item := range r.pages[trail[len(trail)-2].ID].Items {
					if item.ID == target.ID {
						out.page.FoundOffset = uint32(n / pageSize * pageSize)
						break
					}
				}
			}
		case "ls":
			out.page, err = r.list(target.ID)
		case "mkdir":
			out.page, err = r.browse(api.BrowseRequest{Parent: target.ID, Mkdir: mkdir})
		case api.Upload:
			out.page.Items = []api.FolderItem{target}
		case api.Download:
			out.page.Items = append(out.page.Items, target)
			out.resume = append(out.resume, resume)
		}
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

func (e *Engine) resolve(ctx context.Context, pin string, q api.RemoteRequest) (resolved, error) {
	return e.resolveWith(ctx, pin, q, nil)
}

func (e *Engine) resolveWith(ctx context.Context, pin string, q api.RemoteRequest, live *liveSearch) (resolved, error) {
	limit := 65536
	if q.Recursive {
		limit = treeLimit
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
	}
	r := remoteResolver{ctx: ctx, live: live, pin: pin, pages: make(map[string]api.FolderPage), remaining: limit, cache: &e.search}
	r.roots = func(ctx context.Context) (api.FolderPage, error) {
		return e.Browse(ctx, pin, api.BrowseRequest{})
	}
	r.browse = func(req api.BrowseRequest) (api.FolderPage, error) {
		if err := r.ctx.Err(); err != nil {
			return api.FolderPage{}, err
		}
		if (q.Op == "search" || q.Op == "locate") && req.Parent == "" && req.Offset == 0 {
			var a browseAttempt
			page, err := e.browse(r.ctx, pin, req, &a)
			if err == nil && a.canStream && r.stream == nil {
				r.child = func(id, name string) (api.FolderItem, uint32, error) {
					return e.lookupChild(r.ctx, pin, page.Route, id, name)
				}
				r.stream = func(id string, collect func(api.RemoteMatch) error) error {
					_, err := e.browse(r.ctx, pin, api.BrowseRequest{Parent: id}, &browseAttempt{stream: collect, expectedRoute: page.Route})
					return err
				}
			} else if err == nil && !a.canStream && a.canTree && r.bulk == nil {
				r.remaining = directoryLimit
				r.bulk = func(id string) (api.FolderPage, error) {
					if err := r.ctx.Err(); err != nil {
						return api.FolderPage{}, err
					}
					return e.browse(r.ctx, pin, api.BrowseRequest{Parent: id}, &browseAttempt{tree: true})
				}
			}
			return page, err
		}
		return e.Browse(r.ctx, pin, req)
	}
	plan, err := r.resolve(q)
	if ctx.Err() == context.DeadlineExceeded {
		return resolved{}, api.Fail("SCAN_TIMEOUT", i18n.Wire("remote.timeout"))
	}
	if ctx.Err() != nil {
		return resolved{}, ctx.Err()
	}
	return plan, err
}

func (e *Engine) Remote(ctx context.Context, pin string, q api.RemoteRequest) (api.FolderPage, error) {
	plan, err := e.resolve(ctx, pin, q)
	if err != nil {
		return api.FolderPage{}, err
	}
	return plan.page, nil
}
