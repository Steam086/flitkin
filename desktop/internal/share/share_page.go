package share

import (
	"html/template"
	"net/http"

	fileops "flitkin/internal/files"
	"flitkin/internal/i18n"
)

func (s *webShare) page(w http.ResponseWriter, locale i18n.Locale, claimed bool, peer string) {
	type item struct {
		Name, Size string
		Done       bool
	}
	data := struct {
		Locale           i18n.Locale
		Files            []item
		Claimed, Confirm bool
		Total, Peer      string
	}{Locale: locale, Claimed: claimed, Confirm: s.confirm, Peer: peer}
	if claimed || !s.confirm {
		s.mu.Lock()
		for i, f := range s.files {
			data.Files = append(data.Files, item{f.Name, f.Size, s.downloads[i].done})
		}
		data.Total = fileops.FileSize(s.status.total)
		s.mu.Unlock()
	}
	w.Header().Set("Content-Language", string(locale))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = sharePage.Execute(w, data)
}

var sharePage = template.Must(template.New("share").Parse(`<!doctype html>
<html lang="{{.Locale}}"><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Locale.Text "web.title"}}</title>
<style>
:root{color-scheme:light dark;--bg:#f1f5f7;--card:#fff;--text:#152a38;--muted:#536774;--line:#dce5e9;--accent:#006b61}
@media(prefers-color-scheme:dark){:root{--bg:#10181e;--card:#1c2932;--text:#eef5fa;--muted:#afc2ce;--line:#354752;--accent:#70ddc8}}
*{box-sizing:border-box}body{background:var(--bg);color:var(--text);font:16px/1.55 system-ui,sans-serif;margin:0;padding:clamp(28px,9vh,90px) 18px}
main{max-width:480px;margin:auto}strong,a{color:var(--accent)}strong{letter-spacing:.08em}
h1{font-size:26px;margin:20px 0 0}p,small,span{color:var(--muted);font-size:14px}p{margin:6px 0 20px}
section{border-radius:16px;background:var(--card);padding:0 18px;margin-bottom:20px}
article{padding:16px 0;display:flex;gap:16px;align-items:center}article+article{border-top:1px solid var(--line)}
div{flex:1;overflow-wrap:anywhere}small{display:block}a{font-weight:600;padding:10px 0}
button{width:100%;border:0;border-radius:12px;padding:14px;background:#00786b;color:white;font:bold 17px system-ui;cursor:pointer}
footer{font-size:13px;color:var(--muted);margin-top:24px}
</style><main><strong>FlitKin</strong>
<h1>{{if .Claimed}}{{.Locale.Text "web.choose"}}{{else}}{{.Locale.Text "web.files"}}{{end}}</h1>
{{if .Files}}<p>{{.Locale.Text "share.count" (len .Files)}} · {{.Total}}</p>
<section>{{range $i,$f:=.Files}}<article><div><bdi>{{$f.Name}}</bdi><small>{{$f.Size}}</small></div>
{{if $.Claimed}}{{if $f.Done}}<span>{{$.Locale.Text "history.sent"}}</span>{{else}}<a download href="./{{$i}}">{{$.Locale.Text "action.download"}}</a>{{end}}{{end}}
</article>{{end}}</section>{{else}}<p>{{.Locale.Text "web.hidden"}}</p>{{end}}
{{if .Claimed}}<p>{{.Locale.Text "web.keepOpen"}}</p>
{{else}}{{if .Confirm}}<p style="overflow-wrap:anywhere">{{.Locale.Text "web.check"}}<br><bdi>{{.Peer}}</bdi></p>{{end}}<form method="post"><button>{{if .Confirm}}{{.Locale.Text "web.request"}}{{else if eq (len .Files) 1}}{{.Locale.Text "web.download"}}{{else}}{{.Locale.Text "web.claim"}}{{end}}</button></form>
<p>{{if .Confirm}}{{.Locale.Text "web.approve"}}{{end}}{{.Locale.Text "web.once"}}</p>{{end}}
<footer>{{.Locale.Text "web.warning"}}</footer>
</main></html>`))
