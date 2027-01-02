package gui

import (
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	fileops "flitkin/internal/files"
)

var localTestNet = &net.IPNet{IP: net.IPv4(127, 0, 0, 1), Mask: net.CIDRMask(8, 32)}

func testShareFiles(t *testing.T, names ...string) []shareFile {
	t.Helper()
	root := t.TempDir()
	paths := []string{}
	for _, name := range names {
		p := filepath.Join(root, name)
		data := "abcdefghij"
		if name == "empty" {
			data = ""
		}
		must(t, os.WriteFile(p, []byte(data), 0600))
		paths = append(paths, p)
	}
	return testSharePaths(t, paths)
}

func testSharePaths(t *testing.T, paths []string) []shareFile {
	t.Helper()
	plan, err := fileops.ScanSelection(t.Context(), paths, true, false, ignoreProgress)
	must(t, err)
	return shareList(plan.Loose)
}

var downloadClient = &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func requestShare(t *testing.T, method, url, interval string, code int) (http.Header, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	must(t, err)
	req.Header.Set("Accept-Language", "zh-CN")
	if interval != "" {
		req.Header.Set("Range", "bytes="+interval)
	}
	resp, err := downloadClient.Do(req)
	must(t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	must(t, err)
	if resp.StatusCode != code {
		t.Fatalf("%s: got %d, want %d", method, resp.StatusCode, code)
	}
	return resp.Header, string(data)
}

func TestShareControls(t *testing.T) {
	t.Run("compact", func(t *testing.T) { testShareControls(t, 420, 560) })
	t.Run("wide", func(t *testing.T) { testShareControls(t, 1080, 680) })
}

func testShareControls(t *testing.T, w, h int) {
	s := newPanel(t.Context(), testBackend(t))
	v := ui.NewTester(s.view, w, h)
	must(t, v.Click("临时分享"))
	if _, ok := v.AccessByRole(ui.RoleButton, "选择文件"); !ok || !v.HasText("选择文件夹") || !v.HasText("HTTP 明文传输") {
		t.Fatal(v.Texts())
	}
	s.addresses = []*net.IPNet{localTestNet}
	s.beginShare(testShareFiles(t, "test.pdf"))
	v.Frame()
	old := s.share
	must(t, v.Click("刷新"))
	waitClosed(t, old)
	sh := s.share
	if sh.link() == old.link() || !sh.confirm {
		t.Fatal("share refresh")
	}
	for i, label := range []string{"拒绝", "允许下载"} {
		v.Frame()
		must(t, v.Click("放大二维码"))
		if s.share != sh || !v.HasText("放大后的一次性下载二维码") {
			t.Fatal("zoom replaced the active share", v.Texts())
		}
		result := make(chan bool, 1)
		go func() {
			resp, err := downloadClient.Post(sh.link(), "", nil)
			if err != nil {
				result <- false
				return
			}
			resp.Body.Close()
			result <- resp.StatusCode == 303
		}()
		until := time.Now().Add(time.Second)
		for sh.snapshot().Pending == "" && time.Now().Before(until) {
			time.Sleep(time.Millisecond)
		}
		v.Frame()
		if sh.zoomed || v.HasText(sh.link()) || v.HasText("复制链接") || v.HasText("缩小二维码") || !v.HasText("设备请求领取文件") {
			t.Fatal("zoom blocked approval", v.Texts())
		}
		requestShare(t, "POST", sh.link(), "", 409)
		must(t, v.Click(label))
		if <-result != (i == 1) {
			t.Fatal(label)
		}
	}
	v.Frame()
	must(t, v.Click("停止"))
	waitClosed(t, sh)
	if _, ok := v.AccessByRole(ui.RoleButton, "选择文件"); s.share != nil || !ok {
		t.Fatal(v.Texts())
	}
}

func TestShareLinkDownload(t *testing.T) {
	s := newPanel(t.Context(), testBackend(t))
	s.page = pageShare
	v := ui.NewTester(s.view, 420, 560)
	must(t, v.Click("领取时在这台电脑上确认"))
	s.setShareAddresses([]*net.IPNet{localTestNet})
	s.beginShare(testShareFiles(t, "test.pdf"))
	if s.share == nil {
		t.Fatal(s.shareError)
	}
	defer s.share.stop()
	v.Frame()
	s.writeText = func(string) error { return os.ErrPermission }
	must(t, v.Click("复制链接"))
	v.Frame()
	var copied string
	s.writeText = func(text string) error { copied = text; return nil }
	must(t, v.Click("复制失败，重试"))
	v.Frame()
	if copied != s.share.link() || !v.HasText(copied) || !v.HasText("已复制") {
		t.Fatal("copy did not match the displayed invitation")
	}
	u, err := url.Parse(copied)
	must(t, err)
	_, preview := requestShare(t, "GET", copied, "", 200)
	if u.Scheme != "http" || !strings.Contains(preview, "test.pdf") || !strings.Contains(preview, "临时分享") {
		t.Fatal("missing HTTP download preview")
	}
	h, _ := requestShare(t, "POST", copied, "", 303)
	v.Frame()
	if v.HasText(copied) || v.HasText("复制链接") || v.HasText("已复制") {
		t.Fatal("claimed link still visible")
	}
	requestShare(t, "GET", copied, "", 410)
	download, err := u.Parse(h.Get("Location"))
	must(t, err)
	_, content := requestShare(t, "GET", download.String(), "", 200)
	if content != "abcdefghij" {
		t.Fatal("download did not match the shared file")
	}
}

func TestCampusSelection(t *testing.T) {
	local := &net.IPNet{IP: net.ParseIP("2001:db8:d:1234::1"), Mask: net.CIDRMask(64, 128)}
	s := panel{ctx: t.Context(), page: pageShare}
	view := ui.NewTester(s.view, 420, 560)
	must(t, view.Click("校园网 IPv6"))
	s.setShareAddresses([]*net.IPNet{localTestNet, local})
	if !s.campus || len(s.addresses) != 1 || s.addresses[0] != local {
		t.Fatal("campus mode must select IPv6")
	}
	ask, ok := view.AccessByRole(ui.RoleSwitch, "领取时在这台电脑上确认")
	if !ok || !ask.Checked || !ask.Disabled || !view.HasText("开启校园网 IPv6 时强制启用") {
		t.Fatalf("campus mode must lock confirmation on: %+v %v", ask, view.Texts())
	}
	must(t, view.Click("校园网 IPv6"))
	ask, ok = view.AccessByRole(ui.RoleSwitch, "领取时在这台电脑上确认")
	if !ok || ask.Checked || ask.Disabled {
		t.Fatalf("disabling campus mode lost prior confirmation preference: %+v", ask)
	}
}

func shareListening(t *testing.T, sh *webShare) bool {
	t.Helper()
	u, err := url.Parse(sh.link())
	must(t, err)
	c, err := net.DialTimeout("tcp", u.Host, time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func waitClosed(t *testing.T, sh *webShare) {
	t.Helper()
	if shareListening(t, sh) {
		t.Fatal("still listening")
	}
}

func TestShareWideLayoutAndResize(t *testing.T) {
	s := panel{ctx: t.Context(), d: testBackend(t), page: pageShare}
	v := ui.NewTester(s.view, 1080, 680)
	ask, ok := v.AccessByRole(ui.RoleSwitch, "领取时在这台电脑上确认")
	campus, hasCampus := v.AccessByRole(ui.RoleSwitch, "校园网 IPv6")
	if title, visible := v.Find("无需配对，通过局域网临时分享文件"); !visible || title.Y+title.H > headerHeight || ask.Bounds.Y <= headerHeight {
		t.Fatal("share header and options should align cleanly", ask.Bounds, title)
	}
	target, found := v.Find("拖入文件或文件夹")
	if !ok || !hasCampus || !found || ask.Bounds.X < sidebarWidth ||
		ask.Bounds.Y != campus.Bounds.Y || ask.Bounds.X+ask.Bounds.W >= campus.Bounds.X ||
		ask.Bounds.Y+ask.Bounds.H >= target.Y ||
		!v.DragFiles(target.X, target.Y) || !v.HasText("松开以生成二维码和链接") {
		t.Fatal("missing drop feedback or misplaced options", ask.Bounds, campus.Bounds, target, v.Texts())
	}
	v.DragFilesOut()
	must(t, v.Click("领取时在这台电脑上确认"))
	s.addresses = []*net.IPNet{localTestNet}
	s.beginShare(testShareFiles(t, "示例文件.pdf", "备份.zip"))
	if s.share == nil {
		t.Fatal(s.shareError)
	}
	defer func() {
		if s.share != nil {
			s.share.stop()
		}
	}()
	v.Frame()
	sh := s.share
	for _, size := range [][2]int{{920, 560}, {420, 560}, {1080, 680}} {
		w, h := size[0], size[1]
		v.SetSize(w, h)
		qr, ok := v.Find("一次性下载二维码")
		stop, found := v.Find("停止")
		refresh, available := v.Find("刷新")
		if !ok || !found || !available || qr.W != qr.H || qr.W <= 0 || qr.Y < 0 || qr.Y+qr.H > stop.Y || stop.Y != refresh.Y || refresh.X+refresh.W != float32(w)-gutter || s.share != sh || !sh.confirm {
			t.Fatal("invalid QR geometry or changed share", qr, stop, refresh)
		}
		if w >= splitAt {
			if count, visible := v.Find("2 个文件"); !visible || count.Y >= headerHeight || !v.HasText("仅限一次") {
				t.Fatal("missing file summary or single-use hint", count, v.Texts())
			}
			file, ok := v.Find("示例文件.pdf")
			if !ok || file.X+file.W >= qr.X || !v.HasText("备份.zip") || !v.HasText("HTTP 明文传输") {
				t.Fatal(v.Texts())
			}
			nav, ok := v.Find("传输记录")
			if !ok {
				t.Fatal("missing sidebar")
			}
			v.ClickAt(nav.X+nav.W/2, nav.Y+nav.H/2)
			if s.page != pageShare || s.share != sh {
				t.Fatal("navigation bypassed active share")
			}
		}
	}
	must(t, v.Click("刷新"))
	waitClosed(t, sh)
	if s.share == nil || s.share == sh || !s.share.confirm || len(s.share.files) != 2 {
		t.Fatal("refresh lost share settings")
	}
	must(t, v.Click("停止"))
	must(t, v.Click("传输记录"))
	if s.share != nil || s.page != pageHistory {
		t.Fatal("navigation did not unlock")
	}
}
