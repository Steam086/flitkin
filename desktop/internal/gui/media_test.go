package gui

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
	"time"

	"flitkin/internal/api"
	"flitkin/internal/i18n"
	"flitkin/internal/player"
	"github.com/egoist/mygo/ui"
)

type mediaService struct {
	*playbackService
	page     api.FolderPage
	original []byte
	calls    []api.ArtworkRequest
	art      func(api.ArtworkRequest, api.FolderItem) api.Artwork
}

func (f *mediaService) Browse(ctx context.Context, pin string, q api.BrowseRequest) (api.FolderPage, error) {
	if q.Preview && f.original != nil {
		f.pin, f.last = pin, q
		return api.FolderPage{Preview: f.original}, nil
	}
	if q.Parent == "root" {
		return f.page, nil
	}
	return f.browserService.Browse(ctx, pin, q)
}

func (f *mediaService) Artwork(_ context.Context, _ string, q api.ArtworkRequest) ([]api.Artwork, error) {
	f.calls = append(f.calls, q)
	r := make([]api.Artwork, len(q.Items))
	for i, v := range q.Items {
		r[i] = f.art(q, v)
	}
	return r, nil
}

func mediaPanelTest(t *testing.T, w, h int) (*panel, *ui.Tester, *mediaService) {
	t.Helper()
	s, v := dropPanel(t)
	s.loadSettings(t.TempDir())
	s.list[0].Name, s.list[1].Name = "Studio", "Pixel"
	s.list[0].Manual = true
	d := &mediaService{playbackService: &playbackService{browserService: &browserService{folderService: &folderService{fakeService: s.d.(*fakeService)}, marker: api.RootAccessCode("")}}}
	d.page = api.FolderPage{Route: "Tailscale", Media: true}
	for i, name := range []string{"Harbour.jpg", "Mountain walk.mp4", "Sunset.png", "Night train.mkv", "Scanned notes.pdf", "Archive.zip", "Panorama.heic", "Lighthouse.webp"} {
		d.page.Items = append(d.page.Items, api.FolderItem{ID: fmt.Sprintf("FKT1sample%d", i), Name: name, Size: 3 << 20, Modified: 1723000000000})
	}
	img := image.NewRGBA(image.Rect(0, 0, 96, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 96; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(130 + y), B: 160, A: 255})
		}
	}
	var buf bytes.Buffer
	must(t, jpeg.Encode(&buf, img, nil))
	d.art = func(q api.ArtworkRequest, item api.FolderItem) api.Artwork {
		f := api.Artwork{Width: 3024, Height: 2016, JPEG: buf.Bytes()}
		if item.Video() {
			f.Width, f.Height, f.Duration = 1920, 1080, 3739000
		}
		return f
	}
	s.d = d
	s.remoteTree, s.artworkCap, s.playbackCap = true, true, true
	s.discoverPlayers = func(context.Context, string) []player.App {
		return []player.App{{ID: "mpv", Name: "mpv"}, {ID: "vlc", Name: "VLC"}}
	}
	s.launchPlayer = func(player.App, string) error { return nil }
	v.SetSize(w, h)
	s.page = pageFolders
	v.Frame()
	v.Advance(200 * time.Millisecond)
	must(t, v.Click("共享资料"))
	v.Frame()
	return s, v, d
}

func TestMediaBrowserAndGallery(t *testing.T) {
	s, v, d := mediaPanelTest(t, 1080, 680)
	v.Advance(250 * time.Millisecond)
	v.Frame()
	if len(d.calls) != 1 || !d.calls[0].Tail || d.calls[0].Parent != "root" || len(d.calls[0].Items) > 12 || !v.HasText("1:02:19") {
		t.Fatal("missing visible covers", d.calls, v.Texts())
	}
	photo, video := d.page.Items[0], d.page.Items[1]
	must(t, v.Click(i18n.Text("media.show", photo.Name)))
	if s.viewer == nil || s.viewer.current.bitmap == nil || d.calls[len(d.calls)-1].Size != api.Preview {
		t.Fatal("missing gallery", v.Texts())
	}
	v.Advance(200 * time.Millisecond)
	must(t, v.Click(i18n.Text("media.zoom")))
	if !s.viewer.zoom || d.calls[len(d.calls)-1].Size != api.Detail {
		t.Fatal("no detail", v.Texts())
	}
	v.Key(0, ui.KeyRight)
	if s.viewer == nil || s.viewer.index != 1 || s.viewer.zoom || !v.HasText(video.Name) {
		t.Fatal("wrong media after right arrow", v.Texts())
	}
	v.Key(0, ui.KeyEscape)
	if s.viewer != nil || len(s.browser.stack) != 2 {
		t.Fatal("escape navigated away")
	}
	v.Advance(250 * time.Millisecond)
	must(t, v.Click(i18n.Text("media.grid")))
	if !s.prefs.MediaGrid {
		t.Fatal("grid unavailable")
	}
	must(t, v.Click(i18n.Text("action.playName", video.Name)))
	if len(d.started) != 1 || s.playback == nil || s.playback.Name != video.Name || d.batch.Kind != "" {
		t.Fatal("wrong play action", v.Texts())
	}
	must(t, v.Click(i18n.Text("playback.stop")))
	if s.playback != nil || len(d.stopped) != 1 || d.stopped[0] != "active" {
		t.Fatal("failed to stop", v.Texts())
	}
	must(t, v.Click(i18n.Text("action.selectName", photo.Name)))
	must(t, v.Click(i18n.Text("action.selectName", video.Name)))
	must(t, v.Click(i18n.Text("browser.downloadCount", 2)))
	if d.batch.Kind != api.Download || len(d.batch.Items) != 2 {
		t.Fatal("grid selection lost")
	}
}

func TestVideoCoverUsesPreferredPlayerWithoutPreview(t *testing.T) {
	for _, grid := range []bool{false, true} {
		s, v, d := mediaPanelTest(t, 1080, 680)
		s.prefs.MediaGrid, s.prefs.HideArtwork = grid, grid
		s.prefs.ReducedMotion = true
		s.prefs.Player = builtInPlayer
		mockVideo(s)
		v.Advance(250 * time.Millisecond)
		item := d.page.Items[1]
		label := i18n.Text("media.playCover", item.Name)
		must(t, v.Click(label))
		if len(d.started) != 1 || d.started[0] != item || s.viewer == nil || s.viewer.movie == nil || d.batch.Kind != "" {
			t.Fatalf("grid=%t: video cover did not start the selected video", grid)
		}
		for _, q := range d.calls {
			if q.Size != api.Thumbnail {
				t.Fatalf("grid=%t: fetched a preview before playback", grid)
			}
		}
		v.Key(0, ui.KeyEscape)
		if s.viewer != nil || len(d.stopped) != 1 || s.browser == nil {
			t.Fatal("closing playback did not return to the folder")
		}
	}
}

func TestVideoNamePlaysOnlyOutsideSelection(t *testing.T) {
	for _, grid := range []bool{false, true} {
		s, v, d := mediaPanelTest(t, 1080, 680)
		s.prefs.MediaGrid = grid
		s.prefs.ReducedMotion = true
		s.prefs.Player = "vlc"
		var launched string
		s.launchPlayer = func(app player.App, _ string) error { launched = app.ID; return nil }
		v.Advance(250 * time.Millisecond)
		item := d.page.Items[1]
		tapName := func() {
			t.Helper()
			r, ok := v.Find(item.Name)
			if !ok {
				t.Fatal("video name missing")
			}
			v.ClickAt(r.X+r.W/2, r.Y+r.H/2)
		}
		selectItem := i18n.Text("action.selectName", item.Name)
		must(t, v.Click(selectItem))
		tapName()
		if s.viewer != nil || s.picker != nil || len(d.started) != 0 || !s.browser.chosen[item.ID] {
			t.Fatal("playback interfered with selection")
		}
		must(t, v.Click(selectItem))
		tapName()
		if len(d.started) != 1 || d.started[0] != item || launched != "vlc" || s.viewer != nil {
			t.Fatalf("grid=%t: did not open the preferred player", grid)
		}
	}
}

func TestGridFolderAndMediaPalettes(t *testing.T) {
	s, v, d := mediaPanelTest(t, 1080, 680)
	s.prefs.MediaGrid, s.prefs.HideArtwork = true, true
	s.folderColors.peers[s.browser.peer.Pin] = "amber"
	folder := api.FolderItem{ID: "dir", Name: "Trips", Size: -1}
	video := api.FolderItem{ID: "clip", Name: "Walk.mts", Size: 1234}
	s.browser.page.Items = []api.FolderItem{folder, d.page.Items[0], video}
	v.Move(1, 1)
	for _, theme := range []*ui.Theme{lightTheme, darkTheme} {
		v.SetDark(theme.Dark)
		v.Advance(250 * time.Millisecond)
		img := v.Image()
		for label, palette := range map[string]string{
			folder.Name: "amber",
			i18n.Text("media.show", d.page.Items[0].Name): "teal",
			i18n.Text("media.playCover", video.Name):      "plum",
		} {
			node, ok := v.Access(label)
			if !ok {
				t.Fatal("missing cover", label, v.Texts())
			}
			r := node.Bounds
			corner := img.RGBAAt(int(r.X)+18, int(r.Y)+gridCoverHeight-18)
			if ui.RGB(corner.R, corner.G, corner.B) != theme.Surface {
				t.Errorf("%s dark=%v: placeholder has a separate background", label, theme.Dark)
			}
			r.H = gridCoverHeight
			if !containsColor(v, r, folderPaletteByID(palette).icon(theme.Dark)) {
				t.Errorf("%s dark=%v: missing %s icon", label, theme.Dark, palette)
			}
		}
	}
}

func TestFileTypeIconsMatchSharedFolder(t *testing.T) {
	for name, want := range map[string]*ui.SVG{
		"notes.MD": textFileIcon, "draft.docx": docFileIcon, "data.CSV": sheetFileIcon,
		"budget.xlsx": sheetFileIcon, "talk.pptx": slidesFileIcon, "manual.pdf": pdfFileIcon,
		"photo.JPG": imageFileIcon, "clip.mts": videoFileIcon, "song.flac": audioFileIcon,
		"source.tar.gz": zipFileIcon, "main.go": codeFileIcon, "app.apk": appFileIcon,
		"untitled": unknownFileIcon,
	} {
		shared, _ := listFileType(api.FolderItem{Name: name, Size: 123})
		if want == nil || shared != want || fileTypeIcon(name) != want {
			t.Errorf("wrong file type icon for %s", name)
		}
	}
}

func TestFolderListColumns(t *testing.T) {
	old := i18n.Language()
	defer i18n.SetLanguage(old)
	for _, lang := range []i18n.Locale{i18n.Chinese, i18n.English} {
		i18n.SetLanguage(lang)
		s, v, _ := mediaPanelTest(t, windowWidth, windowHeight)
		s.prefs.HideArtwork, s.prefs.ReducedMotion = true, true
		dir := api.FolderItem{ID: "folder", Name: "Design", Size: -1}
		doc := api.FolderItem{ID: "notes", Name: "A long file name with multiple dots and a version number.v2.MD", Size: 24000}
		photo := api.FolderItem{ID: "photo", Name: "Lake.JPG", Size: 3000000}
		s.browser.page.Items = []api.FolderItem{dir, doc, photo}
		v.Move(0, 0)
		v.SetDark(lang == i18n.English)
		v.Advance(250 * time.Millisecond)
		find := func(label string) ui.Rect { return folderBounds(t, v, label) }
		name, kind, size := find(i18n.Text("browser.name")), find(i18n.Text("browser.type")), find(i18n.Text("browser.size"))
		file, image := find(doc.Name), find(photo.Name)
		md, jpg := find(i18n.Text("browser.markdown")), find(i18n.Text("browser.image", "JPEG"))
		small, large := find("24 KB"), find("3 MB")
		if name.Y >= file.Y || file.X != image.X || file.X+file.W > md.X || kind.X != md.X || md.X != jpg.X ||
			md.X+md.W > small.X || size.X+size.W != small.X+small.W || small.X+small.W != large.X+large.W {
			t.Fatal("misaligned list", name, kind, size, file, image, md, jpg, small, large)
		}
		favorite := func(item api.FolderItem) ui.Rect { return find(i18n.Text("action.favoriteName", item.Name)) }
		if favorite(doc).X != favorite(photo).X || small.X+small.W > favorite(doc).X {
			t.Fatal("file actions shifted", small, favorite(doc), favorite(photo))
		}
		cover := find(i18n.Text("media.show", photo.Name))
		palette := folderPaletteByID("teal")
		dark := lang == i18n.English
		if !containsColor(v, cover, palette.icon(dark)) || containsColor(v, cover, palette.container(dark)) {
			t.Fatal("expected a teal image outline without a colored tile")
		}
		must(t, v.Click(i18n.Text("action.selectName", doc.Name)))
		if find(doc.Name).X != file.X || find("3 MB").X != large.X || find(i18n.Text("browser.markdown")).X != md.X {
			t.Fatal("selection moved the columns")
		}
		must(t, v.Click(i18n.Text("action.selectName", doc.Name)))
		v.SetSize(420, 680)
		v.Frame()
		info := find(i18n.Text("browser.markdown") + " · 24 KB")
		if _, ok := v.Find(i18n.Text("browser.type")); ok || info.Y <= find(doc.Name).Y || info.X+info.W > favorite(doc).X {
			t.Fatal("narrow list lost the file details", info, v.Texts())
		}
		parent := s.browser.currentPath()
		must(t, v.Click(dir.Name))
		if s.browser.currentPath() != parent+"/"+dir.Name {
			t.Fatal("folder row did not navigate")
		}
	}
}

func TestFolderListColumnsFitWithoutFavorites(t *testing.T) {
	s, v, d := mediaPanelTest(t, 544, windowHeight)
	header := i18n.Text("browser.size")
	if _, ok := v.Find(header); ok {
		t.Fatal("columns crowd the file name when favorites are available")
	}
	s.remoteTree = false
	v.Frame()
	size := folderBounds(t, v, header)
	play := folderBounds(t, v, i18n.Text("action.playName", d.page.Items[1].Name))
	if size.X+size.W > play.X {
		t.Fatal("size overlaps the play button", size, play)
	}
}

func TestMediaResponsiveLayout(t *testing.T) {
	old := i18n.Language()
	defer i18n.SetLanguage(old)
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		for _, width := range []int{420, 660, 920, 1080} {
			t.Run(fmt.Sprintf("%s/%d", lang, width), func(t *testing.T) {
				s, v, d := mediaPanelTest(t, width, 560)
				s.prefs.ReducedMotion = true
				v.SetDark(lang == i18n.English)
				v.SetTitleBar(ui.TitleBar{Left: 78, Height: 38, Bottom: 38})
				v.Advance(250 * time.Millisecond)
				long, short := "点击图片预览 · 点击视频直接播放", "预览图片 · 播放视频"
				if lang == i18n.English {
					long, short = "Click a photo to preview or a video to play", "Preview photos · Play videos"
				}
				hint, ok := v.Find(long)
				if !ok {
					hint, ok = v.Find(short)
				}
				if !ok || hint.X < 0 || hint.X+hint.W > float32(width)+.5 || hint.H <= 0 || hint.Y+hint.H > 560 {
					t.Fatal("missing or clipped gesture hint", hint, v.Texts())
				}
				s.playbackCap = false
				v.Frame()
				if !v.HasText(i18n.Text("media.photoHint")) || v.HasText(long) || v.HasText(short) {
					t.Fatal("advertised playback without a compatible daemon", v.Texts())
				}
				s.playbackCap = true
				v.Frame()
				bounds := func(name string) ui.Rect {
					t.Helper()
					a, ok := v.Access(name)
					b := a.Bounds
					if !ok || b.X < 0 || b.Y < 0 || b.X+b.W > float32(width)+.5 || b.Y+b.H > 560 || b.W < 22 || b.H < 22 {
						t.Errorf("clipped %q %+v", name, b)
					}
					return b
				}
				item := d.page.Items[1]
				check := func() {
					t.Helper()
					file, _ := v.Find(item.Name)
					play := bounds(i18n.Text("action.playName", item.Name))
					download := bounds(i18n.Text("action.downloadName", item.Name))
					if file.W < 45 || play.X+play.W > download.X+.5 {
						t.Error("media row has no space", file, play, download)
					}
				}
				bounds(i18n.Text("favorite.folder"))
				bounds(i18n.Text("download.folder"))
				check()
				must(t, v.Click(i18n.Text("media.grid")))
				check()
				must(t, v.Click(i18n.Text("media.show", d.page.Items[0].Name)))
				v.Key(0, ui.KeyRight)
				v.Advance(200 * time.Millisecond)
				if s.viewer == nil {
					t.Fatal("gallery did not open")
				}
				r := bounds(i18n.Text("action.playName", item.Name))
				if dx := r.X + r.W/2 - float32(width)/2; dx < -2 || dx > 2 || r.Y < 145 || r.Y > 305 {
					t.Error("play button is not centered", r)
				}
				bounds(i18n.Text("media.next"))
				bounds(i18n.Text("media.previous"))
				bounds(i18n.Text("action.download"))
			})
		}
	}
}

func TestMediaArtworkVisibilityAndRetirement(t *testing.T) {
	s, v, d := mediaPanelTest(t, 1080, 680)
	s.prefs.ReducedMotion = true
	for i := 8; i < 128; i++ {
		d.page.Items = append(d.page.Items, api.FolderItem{ID: fmt.Sprintf("FKT1sample%d", i), Name: fmt.Sprintf("Still %d.jpg", i), Size: 11000})
	}
	s.readRemote(s.browser)
	v.Move(1, 1)
	v.Frame()
	var pending []func()
	s.taskRunner = func(work func(func(func()))) {
		work(func(apply func()) { pending = append(pending, apply) })
	}
	v.Advance(50 * time.Millisecond)
	if len(pending) > 0 {
		t.Fatal("requests fired before scrolling settled")
	}
	before := cloneRGBA(v.Image())
	item := d.page.Items[0]
	sibling, ok := v.Find(item.Name)
	if !ok {
		t.Fatal("no filename")
	}
	header := folderBounds(t, v, i18n.Text("browser.size"))
	video := d.page.Items[1]
	actions := folderBounds(t, v, i18n.Text("action.playName", video.Name))
	columns := ui.Rect{X: header.X, Y: actions.Y, W: actions.X + actions.W - header.X, H: actions.H}
	v.Advance(120 * time.Millisecond)
	if len(pending) != 1 || len(d.calls) != 1 {
		t.Fatal("thumbnail debounce", len(pending), len(d.calls))
	}
	first := d.calls[0].Items
	if len(first) == 0 || len(first) > 12 || first[0] != item {
		t.Fatal(first)
	}
	for _, it := range first {
		if b, ok := v.Find(it.Name); !ok || b.Y > 680 {
			t.Fatal("fetched outside viewport", it.Name, b)
		}
	}
	v.Advance(16 * time.Millisecond)
	assertRectPixelsEqual(t, "loading sibling", before, v.Image(), sibling)
	assertRectPixelsEqual(t, "pending video size and actions", before, v.Image(), columns)
	pending[0]()
	v.Frame()
	if s.browser.art.frames[item].bitmap == nil || !v.HasText("1:02:19") {
		t.Fatal("cover or video duration did not arrive")
	}
	assertRectPixelsEqual(t, "loaded sibling", before, v.Image(), sibling)
	assertRectPixelsEqual(t, "loaded video size and actions", before, v.Image(), columns)
	v.Scroll(682, 331, 0, 1000)
	v.Frame()
	v.Advance(250 * time.Millisecond)
	if after := folderBounds(t, v, i18n.Text("browser.size")); after != header {
		t.Fatal("scroll moved the list header", header, after)
	}
	if len(d.calls) < 2 || len(pending) < 2 {
		t.Fatal("scroll did not load more", len(d.calls))
	}
	last := d.calls[len(d.calls)-1].Items[0]
	old := s.browser
	s.selectFolderPeer(device{})
	pending[len(pending)-1]()
	if old.art.frames[last].bitmap != nil {
		t.Fatal("retired page accepted a late image")
	}
}

func TestLimitedProviderOnlyLoadsSelectedPreview(t *testing.T) {
	s, v, d := mediaPanelTest(t, 1080, 680)
	v.Advance(250 * time.Millisecond)
	s.prefs.ReducedMotion = true
	s.browser.page.LimitedProvider = true
	var pending []func()
	s.taskRunner = func(work func(func(func()))) {
		work(func(apply func()) { pending = append(pending, apply) })
	}
	s.previewMedia(s.mediaOrigin(s.browser), d.page.Items[0])
	v.Frame()
	v.Advance(16 * time.Millisecond)
	if len(pending) != 1 {
		t.Fatal("missing explicit preview")
	}
	pending[0]()
	v.Frame()
	before := cloneRGBA(v.Image())
	v.Advance(time.Second)
	if len(pending) != 1 {
		t.Fatal("prefetched from limited provider")
	}
	assertRectPixelsEqual(t, "idle preview", before, v.Image(), ui.Rect{X: 250, Y: 135, W: 120, H: 170})
	v.Key(0, ui.KeyRight)
	v.Advance(16 * time.Millisecond)
	if len(pending) != 2 {
		t.Fatal("missing selected neighbor")
	}
}

func TestMediaGalleryOrderingAndCancellation(t *testing.T) {
	s, v, d := mediaPanelTest(t, 1080, 680)
	v.Advance(250 * time.Millisecond)
	s.prefs.ReducedMotion = true
	var pending []func()
	s.taskRunner = func(work func(func(func()))) {
		work(func(apply func()) { pending = append(pending, apply) })
	}
	initial := s.browser.art.frames[d.page.Items[0]].bitmap
	s.previewMedia(s.mediaOrigin(s.browser), d.page.Items[0])
	v.Frame()
	v.Advance(16 * time.Millisecond)
	if s.viewer.current.bitmap != initial || len(pending) != 1 || !s.viewer.loading {
		t.Fatal("no placeholder")
	}
	v.Key(0, ui.KeyRight)
	v.Advance(16 * time.Millisecond)
	if len(pending) != 2 || s.viewer.index != 1 || !s.viewer.loading {
		t.Fatal("did not schedule next media")
	}
	pending[1]()
	v.Frame()
	next := s.viewer.current
	before := cloneRGBA(v.Image())
	pending[0]()
	v.Frame()
	v.Advance(16 * time.Millisecond)
	if s.viewer.current != next || s.viewer.loading || next.duration == 0 {
		t.Fatal("late preview replaced selected media")
	}
	assertRectPixelsEqual(t, "late data", before, v.Image(), ui.Rect{X: 250, Y: 135, W: 120, H: 170})
	v.Advance(500 * time.Millisecond)
	if len(pending) != 3 || d.calls[len(d.calls)-1].Size != api.Preview || len(d.calls[len(d.calls)-1].Items) != 2 {
		t.Fatal("unbounded or absent prefetch")
	}
	s.closeViewer()
	pending[2]()
	v.Frame()
	if s.viewer != nil || d.batch.Kind != "" {
		t.Fatal("stale cover restored viewer")
	}
}

func TestMediaNoBackgroundAccess(t *testing.T) {
	for _, mode := range []string{"hidden", "drop", "offline", "old", "selected"} {
		s, v, d := mediaPanelTest(t, 1080, 680)
		switch mode {
		case "hidden":
			s.prefs.HideArtwork = true
		case "drop":
			s.browser.access = api.DropOnly
		case "offline":
			s.states[s.browser.peer.Pin] = presence{offline: true}
		case "old":
			s.artworkCap = false
		case "selected":
			s.browser.chosen[d.page.Items[0].ID] = true
		}
		v.Frame()
		v.Advance(time.Second)
		if mode == "selected" {
			if _, ok := v.Access(i18n.Text("action.playName", d.page.Items[1].Name)); ok {
				t.Fatal("play action visible in selection mode")
			}
			continue
		}
		if len(d.calls) > 0 || d.last.Preview || d.batch.Kind != "" {
			t.Fatal(mode, d.calls)
		}
		if mode == "hidden" || mode == "old" {
			s.choosePlayer(s.mediaOrigin(s.browser), d.page.Items[1], false)
			if len(d.started) != 1 {
				t.Fatal(mode, "no playback without artwork")
			}
		}
	}
}

func TestMediaDetailRetainsSmallerFrameOnError(t *testing.T) {
	s, v, d := mediaPanelTest(t, 1080, 680)
	v.Advance(time.Second)
	s.previewMedia(s.mediaOrigin(s.browser), d.page.Items[0])
	bmp := s.viewer.current.bitmap
	d.art = func(api.ArtworkRequest, api.FolderItem) api.Artwork { return api.Artwork{} }
	s.zoomMedia(s.viewer)
	if s.viewer.message != "media.full" || s.viewer.current.bitmap != bmp || d.last.Preview || d.batch.Kind != "" {
		t.Fatal("detail failure replaced the preview or requested originals")
	}
}

func TestMediaListGridScrollAnchor(t *testing.T) {
	s, v, d := mediaPanelTest(t, 1080, 680)
	s.prefs.ReducedMotion = true
	for i := 8; i < 128; i++ {
		d.page.Items = append(d.page.Items, api.FolderItem{ID: fmt.Sprintf("FKT1still%d", i), Name: fmt.Sprintf("Still %d.jpg", i), Size: 123000})
	}
	s.readRemote(s.browser)
	v.Frame()
	v.Advance(time.Second)
	v.Scroll(640, 300, 0, 2950)
	v.Frame()
	v.Advance(time.Second)
	if len(d.calls) < 2 {
		t.Fatal("no cover requests after scroll")
	}
	anchor := d.calls[len(d.calls)-1].Items[0]
	if anchor == d.page.Items[0] {
		t.Fatal("unexpected first row")
	}
	check := func() {
		t.Helper()
		v.Frame()
		v.Advance(time.Second)
		r, ok := v.Find(anchor.Name)
		if !ok || r.Y < 120 || r.Y > 645 {
			t.Fatalf("lost scroll position at %s: %+v", anchor.Name, r)
		}
	}
	must(t, v.Click(i18n.Text("media.grid")))
	check()
	must(t, v.Click(i18n.Text("media.show", anchor.Name)))
	v.Key(0, ui.KeyEscape)
	check()
	v.SetSize(920, 680)
	check()
	must(t, v.Click(i18n.Text("media.list")))
	check()
	s.browser.highlight = d.page.Items[126].Name
	s.browser.reveal = true
	v.Frame()
	v.Advance(time.Second)
	if r, ok := v.Find(s.browser.highlight); !ok || r.Y < 120 || r.Y > 645 {
		t.Fatal("cannot reveal a distant result", r)
	}
}

func TestMediaLegacyZoomAndPan(t *testing.T) {
	s, v, d := mediaPanelTest(t, 1080, 680)
	s.prefs.ReducedMotion = true
	s.artworkCap = false
	d.page.Media = false
	item := d.page.Items[0]
	d.original = d.art(api.ArtworkRequest{}, item).JPEG
	item.ID, item.Size = "legacy", int64(len(d.original))
	d.page.Items = []api.FolderItem{item}
	s.readRemote(s.browser)
	v.Frame()
	v.Advance(time.Second)
	if len(d.calls) > 0 || d.last.Preview {
		t.Fatal("read originals without any user action")
	}
	must(t, v.Click(i18n.Text("media.show", item.Name)))
	v.Frame()
	v.Advance(time.Second)
	if s.viewer == nil || s.viewer.current.bitmap == nil || !d.last.Preview || d.last.File == nil || *d.last.File != item || d.batch.Kind != "" {
		t.Fatal("legacy preview unavailable")
	}
	before := v.Image().RGBAAt(390, 311)
	v.Key(0, ui.KeySpace)
	v.Frame()
	if s.viewer == nil {
		t.Fatal("space closed the gallery")
	}
	after := v.Image().RGBAAt(390, 311)
	if !s.viewer.zoom || after.B < 120 || after.R <= before.R {
		t.Fatal("zoom shrank the image or failed to center it", before, after)
	}
	v.Press(390, 311)
	v.Move(200, 311)
	v.Release(200, 311)
	v.Frame()
	if afterDrag := v.Image().RGBAAt(390, 311); !s.viewer.zoom || afterDrag.R <= after.R {
		t.Fatal("drag did not pan the image", after, afterDrag)
	}
	v.ClickAt(525, 311)
	if s.viewer.zoom {
		t.Fatal("click did not restore fit")
	}
	d.original = d.original[:len(d.original)-1]
	s.previewMedia(s.mediaOrigin(s.browser), item)
	if s.viewer.current.bitmap != nil || s.viewer.message != "media.noImage" || d.batch.Kind != "" {
		t.Fatal("accepted a changed original")
	}
}

func TestMediaViewPreferenceRollback(t *testing.T) {
	s, v, _ := mediaPanelTest(t, 1080, 680)
	s.prefs.ReducedMotion = true
	s.saveUIPrefs()
	s.artworkCap = false
	v.Move(1, 1)
	v.Advance(time.Second)
	peer, ok := v.Find("Studio")
	if !ok {
		t.Fatal("missing peer label")
	}
	first := cloneRGBA(v.Image())
	var tasks []func(func(func()))
	s.taskRunner = func(work func(func(func()))) { tasks = append(tasks, work) }
	s.prefs.path = ""
	for i, grid := range []bool{true, false, true} {
		key := "media.list"
		if grid {
			key = "media.grid"
		}
		must(t, v.Click(i18n.Text(key)))
		v.Move(1, 1)
		v.Advance(24 * time.Millisecond)
		if s.prefs.MediaGrid != grid || len(tasks) != 1 {
			t.Fatal("view change was not optimistic and coalesced", i, len(tasks))
		}
		assertRectPixelsEqual(t, "unrelated peer during view switch", first, v.Image(), peer)
	}
	var complete func()
	tasks[0](func(f func()) { complete = f })
	if complete == nil || !s.prefs.MediaGrid {
		t.Fatal("premature rollback")
	}
	complete()
	v.Frame()
	v.Advance(24 * time.Millisecond)
	if s.prefs.MediaGrid || !s.prefs.unsaved {
		t.Fatal("did not restore the saved list view")
	}
	assertRectPixelsEqual(t, "unrelated peer after rollback", first, v.Image(), peer)
}

func TestMediaPlayerAndThumbnailPreferences(t *testing.T) {
	original := i18n.Language()
	defer i18n.SetLanguage(original)
	for _, lang := range []i18n.Locale{i18n.English, i18n.Chinese} {
		i18n.SetLanguage(lang)
		for _, width := range []int{420, 1080} {
			t.Run(fmt.Sprintf("%s/%d", lang, width), func(t *testing.T) {
				s, v, d := mediaPanelTest(t, width, 560)
				v.SetTitleBar(ui.TitleBar{Left: 78, Height: 38, Bottom: 38})
				dir := t.TempDir()
				s.loadSettings(dir)
				s.prefs.ReducedMotion = true
				s.appearance.open, s.settingsPage = true, settingsLists
				v.Frame()
				v.Advance(time.Second)
				must(t, v.Click(i18n.Text("media.thumbnails")))
				if width == 420 {
					v.Scroll(205, 360, 0, 300)
					v.Advance(200 * time.Millisecond)
				}
				button, ok := v.Access(i18n.Text("player.choose"))
				if !ok || button.Offscreen || button.Bounds.W < 28 || button.Bounds.Y+button.Bounds.H > 500 {
					t.Fatal("player control is clipped", button.Bounds)
				}
				must(t, v.Click(i18n.Text("player.choose")))
				v.Frame()
				must(t, v.Click(i18n.Text("player.builtin")))
				v.Frame()
				saved := loadUIPrefs(dir)
				if !saved.HideArtwork || saved.Player != builtInPlayer || s.picker != nil || !s.appearance.open {
					t.Fatal("player setting lost or settings closed", saved)
				}
				s.appearance.open = false
				v.Frame()
				v.Advance(time.Second)
				if len(s.browser.art.frames) > 0 {
					t.Fatal("automatic artwork survived disabling previews")
				}
				mockVideo(s)
				must(t, v.Click(i18n.Text("action.playName", d.page.Items[1].Name)))
				if s.viewer == nil || s.viewer.movie == nil || len(d.started) != 1 {
					t.Fatal("did not use preferred player")
				}
				s.closeViewer()
			})
		}
	}
}
