package core

import (
	"context"
	"crypto/rand"
	"slices"
	"strings"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
)

func (e *Engine) Favorites(ctx context.Context, q api.FavoriteRequest) ([]api.Favorite, error) {
	var next api.Favorite
	if q.Op == "add" {
		page, err := e.Remote(ctx, q.Pin, api.RemoteRequest{Op: "locate", Paths: []string{q.Path}, GrantID: q.GrantID})
		if err != nil {
			return nil, err
		}
		names := make([]string, len(page.Trail))
		for i, v := range page.Trail {
			names[i] = v.Name
		}
		next = api.Favorite{ID: rand.Text(), Pin: q.Pin, GrantID: page.Trail[0].ID, Path: "/" + strings.Join(names, "/"), Directory: page.Trail[len(names)-1].Size < 0}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p := e.settings
	switch q.Op {
	case "list":
		var list []api.Favorite
		for _, v := range p.Favorites {
			if q.Pin == "" || v.Pin == q.Pin {
				list = append(list, v)
			}
		}
		return list, nil
	case "add":
		if c := e.phones[q.Pin]; c == nil || c.phone.Expires != 0 {
			return nil, errUnknown
		}
		for _, v := range p.Favorites {
			if v.Pin == next.Pin && v.GrantID == next.GrantID && v.Path == next.Path {
				if v.Directory != next.Directory {
					return nil, api.Fail("WRONG_TYPE", i18n.Wire("favorite.changed"))
				}
				return []api.Favorite{v}, nil
			}
		}
		if len(p.Favorites) >= maxFavorites {
			return nil, api.Fail("FAVORITE_LIMIT", i18n.Wire("favorite.limit"))
		}
		p.Favorites = append(slices.Clone(p.Favorites), next)
	case "remove":
		i := slices.IndexFunc(p.Favorites, func(v api.Favorite) bool { return v.ID == q.ID && (q.Pin == "" || q.Pin == v.Pin) })
		if i < 0 {
			return nil, api.Fail("FAVORITE_NOT_FOUND", i18n.Wire("remote.favoriteMissing"))
		}
		next = p.Favorites[i]
		p.Favorites = slices.Delete(slices.Clone(p.Favorites), i, i+1)
	default:
		return nil, errPath
	}
	if err := e.savePreferences(p); err != nil {
		return nil, err
	}
	return []api.Favorite{next}, nil
}
