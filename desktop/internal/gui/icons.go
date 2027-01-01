package gui

import (
	_ "embed"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"flitkin/internal/api"
)

func lineIcon(shapes string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linejoin="round" stroke-linecap="round">` + shapes + `</svg>`))
}

var (
	playIcon       = lineIcon(`<path d="M6 4.8a1 1 0 0 1 1.5-.9L20 11.1a1 1 0 0 1 0 1.8L7.5 20.1a1 1 0 0 1-1.5-.9z" fill="currentColor"/>`)
	pauseIcon      = lineIcon(`<path d="M8 5v14M16 5v14" stroke-width="4"/>`)
	speakerIcon    = lineIcon(`<path d="M3 9h5l5-5v16l-5-5H3zM16 8q4 4 0 8m3-11q6 7 0 14"/>`)
	muteIcon       = lineIcon(`<path d="M3 9h5l5-5v16l-5-5H3zM17 9l5 6m0-6-5 6"/>`)
	fullIcon       = lineIcon(`<path d="M3 9V4h6m6 0h6v5M3 15v5h6m6 0h6v-5"/>`)
	exitFullIcon   = lineIcon(`<path d="M3 9h6V4m6 0v5h6M3 15h6v5m6 0v-5h6"/>`)
	stopIcon       = lineIcon(`<rect x="5" y="5" width="14" height="14" rx="2" fill="currentColor"/>`)
	mediaGridIcon  = lineIcon(`<rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/><rect x="14" y="14" width="7" height="7" rx="1.5"/>`)
	mediaListIcon  = lineIcon(`<path d="M3 5h2m4 0h12M3 12h2m4 0h12M3 19h2m4 0h12"/>`)
	upIcon         = lineIcon(`<path d="M12 20V4m-7 7 7-7 7 7"/>`)
	backIcon       = lineIcon(`<path d="M20 12H4m7-7-7 7 7 7"/>`)
	zoomIcon       = lineIcon(`<circle cx="10" cy="10" r="6.5"/><path d="m15 15 6 6M7 10h6m-3-3v6"/>`)
	searchIcon     = lineIcon(`<circle cx="10" cy="10" r="6.5"/><path d="m15 15 6 6"/>`)
	nearbyIcon     = lineIcon(`<circle cx="12" cy="12" r="1.5" fill="currentColor"/><path d="M8.5 8.5a5 5 0 0 0 0 7m7-7a5 5 0 0 1 0 7M5.5 5.5a9.2 9.2 0 0 0 0 13m13-13a9.2 9.2 0 0 1 0 13"/>`)
	favoriteIcon   = lineIcon(`<path d="M5 4a1 1 0 0 1 1-1h12a1 1 0 0 1 1 1v17l-7-5-7 5z"/>`)
	trustedIcon    = lineIcon(`<path d="M12 2 4 5v6c0 5 3.5 8.5 8 11 4.5-2.5 8-6 8-11V5zM8.5 11.5l2.5 2.5 4.5-5"/>`)
	temporaryIcon  = lineIcon(`<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3.5 2"/>`)
	switchIcon     = lineIcon(`<path d="M3 8h17l-4-4M21 16H4l4 4"/>`)
	sendIcon       = lineIcon(`<path d="M5 19 19 5M6 5h13v13"/>`)
	receiveIcon    = lineIcon(`<path d="M19 5 5 19M5 6v13h13"/>`)
	checklistIcon  = lineIcon(`<path d="m2 6 2 2 4-4M11 6h10M2 13l2 2 4-4m3 2h10M11 20h10"/>`)
	forwardIcon    = lineIcon(`<path d="m9 6 6 6-6 6"/>`)
	chevronIcon    = lineIcon(`<path d="m6 9 6 6 6-6"/>`)
	warningIcon    = lineIcon(`<path d="M10.5 4a1.7 1.7 0 0 1 3 0l8.2 14a1.7 1.7 0 0 1-1.5 2.5H3.8A1.7 1.7 0 0 1 2.3 18zM12 9v5m0 3v.25"/>`)
	fileIcon       = lineIcon(`<path d="M14 2H5v20h14V7zM14 2v6h5M9 13h6m-6 4h4"/>`)
	brandIcon      = lineIcon(`<path stroke-width="2" d="M3 17.25V15a9 9 0 0 1 18 0v2.25M6.7 13v4.25M17.3 13v4.25M10.25 17.25h3.5"/>`)
	devicesIcon    = lineIcon(`<path d="M10 16H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2v1M8 16v4m-3 0h6"/><rect x="14" y="9" width="8" height="13" rx="1.5"/><path d="M17.5 19.5h1"/>`)
	phoneIcon      = lineIcon(`<rect x="5.5" y="2" width="13" height="20" rx="2.5"/><path d="M11 19h2"/>`)
	computerIcon   = lineIcon(`<rect x="2" y="4" width="20" height="14" rx="2"/><path d="M12 18v3m-4 0h8"/>`)
	historyIcon    = lineIcon(`<path d="M3 4v5h5M3.5 9a9 9 0 1 1 .5 7m8-9v5l3 2"/>`)
	qrIcon         = lineIcon(`<path d="M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h3v3h-3v4m7-7v3m-4 4h4v-1"/>`)
	settingsIcon   = lineIcon(`<path d="M3 7h4m5 0h9M3 17h9m5 0h4"/><circle cx="9.5" cy="7" r="2.5"/><circle cx="14.5" cy="17" r="2.5"/>`)
	infoIcon       = lineIcon(`<circle cx="12" cy="12" r="9"/><path d="M12 11v5m0-9v.4"/>`)
	pasteIcon      = lineIcon(`<rect x="8" y="2" width="8" height="5" rx="2"/><path d="M8 4H6a2 2 0 0 0-2 2v13a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V6a2 2 0 0 0-2-2h-2M12 10v7m-3-3 3 3 3-3"/>`)
	writeIcon      = lineIcon(`<rect x="8" y="2" width="8" height="5" rx="2"/><path d="M8 4H6a2 2 0 0 0-2 2v3m12-5h2a2 2 0 0 1 2 2v13a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2v-1M2 13.5h12m-4-4 4 4-4 4"/>`)
	trashIcon      = lineIcon(`<path d="M3 6h18m-13 0V3h8v3m-11 0 1 14h12l1-14m-9 4v6m4-6v6"/>`)
	routeIcon      = lineIcon(`<path d="M3 7h3m6 0h9M3 17h9m6 0h3"/><circle cx="9" cy="7" r="3"/><circle cx="15" cy="17" r="3"/>`)
	refreshIcon    = lineIcon(`<path d="M21 4v6h-6M3 20v-6h6M4 9a8.5 8.5 0 0 1 14-3l3 4M20 15a8.5 8.5 0 0 1-14 3l-3-4"/>`)
	retryIcon      = lineIcon(`<path d="M3 4v6h6m-6-1a9 9 0 1 1 1 8"/>`)
	downloadIcon   = lineIcon(`<path d="M12 3v13m-5-5 5 5 5-5M3 15v4a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-4"/>`)
	uploadIcon     = lineIcon(`<path stroke-width=".9375" d="M12 16V3m-5 5 5-5 5 5M3 15v4a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-4"/>`)
	plusIcon       = lineIcon(`<path d="M12 4v16M4 12h16" stroke-width="2.2"/>`)
	folderIcon     = lineIcon(`<path d="M3 7a2 2 0 0 1 2-2h5l2 2h7a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7Zm0 3h18"/>`)
	copyIcon       = lineIcon(`<rect x="8" y="8" width="13" height="13" rx="2"/><path d="M15 5V4a1 1 0 0 0-1-1H5a2 2 0 0 0-2 2v9a1 1 0 0 0 1 1h1"/>`)
	checkIcon      = lineIcon(`<path d="m5 12 5 5 9-10"/>`)
	eyeIcon        = lineIcon(`<path d="M2 12s3.6-7 10-7 10 7 10 7-3.6 7-10 7S2 12 2 12Z"/><circle cx="12" cy="12" r="3"/>`)
	folderPlusIcon = lineIcon(`<path d="M3 7a2 2 0 0 1 2-2h5l2 2h7a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V7ZM12 10.5v6m-3-3h6"/>`)
	inboxIcon      = lineIcon(`<path d="M3 13h5l1.5 3h5L16 13h5M5.5 5h13L21 13v6a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1v-6z"/>`)
	pulseIcon      = lineIcon(`<path d="M2 12h5l3-8 4 16 3-8h5"/>`)
	globeIcon      = lineIcon(`<circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3a13 13 0 0 1 0 18M12 3a13 13 0 0 0 0 18"/>`)

	// Regenerate the PNG with swift mac/Icon.swift /tmp/FlitKin.icns internal/gui.
	//go:embed flitkin-desktop.png
	windowIcon []byte

	//go:embed folder.svg
	folderArt []byte
	//go:embed folder_dark.svg
	folderDarkArt          []byte
	folderIllustration     = ui.MustParseSVG(folderArt)
	folderDarkIllustration = ui.MustParseSVG(folderDarkArt)
)

func folderArtFor(dark bool) *ui.SVG {
	if dark {
		return folderDarkIllustration
	}
	return folderIllustration
}

func icon(c *ui.Context, shape *ui.SVG, size float32, fg ui.Color) {
	ui.Icon(c, shape).Size(size, size).Shrink(0).TextColor(fg).AccessHidden(true)
}

func medallion(c *ui.Context, shape *ui.SVG, size float32, fg ui.Color) {
	t := c.Theme()
	ui.Box(c).Size(size, size).Shrink(0).Center().Radius(size*.34).
		Background(tint(t, fg)).Border(1, fg.Alpha(.16)).Children(func() { icon(c, shape, size*.52, fg) })
}

func deviceMedallion(c *ui.Context, shape *ui.SVG, size float32, pal folderPalette) {
	t := c.Theme()
	fg, bg := pal.icon(t.Dark), pal.container(t.Dark)
	ui.Box(c).Size(size, size).Shrink(0).Center().Radius(size*.34).
		Background(bg).Border(1, fg.Alpha(.18)).Children(func() { icon(c, shape, size*.52, fg) })
}

var (
	workstationIcon = lineIcon(`<path d="M2.5 5H14Q15 5 15 6V15Q15 16 14 16H2.5Q1.5 16 1.5 15V6Q1.5 5 2.5 5ZM8.25 16V20M5 20H11.5M18 4H22.5V20H18ZM20.25 7V7.2"/>`)
	linuxIcon       = lineIcon(`<path fill="currentColor" fill-rule="evenodd" stroke="none" d="M12 1.5C8.4 1.5 7.2 4.3 7.1 7.6C7 11 3 13.1 3.2 17.3L1.8 20Q1.4 21 2.7 21.2L7.6 22.4Q9.2 22.6 9.7 21.3Q12 22 14.3 21.3Q14.8 22.6 16.4 22.4L21.3 21.2Q22.6 21 22.2 20L20.8 17.3C21 13.1 17 11 16.9 7.6C16.8 4.3 15.6 1.5 12 1.5ZM9.8 8.1C8.6 6.1 10.5 4.4 11.3 6.4L11.5 7.3ZM14.2 8.1C15.4 6.1 13.5 4.4 12.7 6.4L12.5 7.3ZM9.4 9.3L12 8L14.6 9.3L12 10.8ZM9.3 10.9Q12 13.2 14.7 10.9Q17.2 14 17.4 17Q15.6 16.4 14.1 19.3Q12 20.2 9.9 19.3Q8.4 16.4 6.6 17Q6.8 14 9.3 10.9Z"/>`)
	macIcon         = lineIcon(`<path d="M4 3H20Q22 3 22 5V15.5Q22 17.5 20 17.5H4Q2 17.5 2 15.5V5Q2 3 4 3ZM2 14H22M12 17.5V21M8 21H16"/>`)
	androidIcon     = lineIcon(`<path fill="currentColor" fill-rule="evenodd" stroke="none" d="M1.2 18.5Q1.5 12 6.9 9.1L4.8 5.5Q4.4 4.8 5.1 4.4Q5.8 4 6.2 4.7L8.4 8.4Q12 7.2 15.6 8.4L17.8 4.7Q18.2 4 18.9 4.4Q19.6 4.8 19.2 5.5L17.1 9.1Q22.5 12 22.8 18.5ZM7.3 12.7A1.2 1.2 0 1 0 7.3 15.1A1.2 1.2 0 1 0 7.3 12.7ZM16.7 12.7A1.2 1.2 0 1 0 16.7 15.1A1.2 1.2 0 1 0 16.7 12.7Z"/>`)
	windowsIcon     = lineIcon(`<path d="M3 4H6Q7 4 7 5V19Q7 20 6 20H3Q2 20 2 19V5Q2 4 3 4ZM4.5 7V7.3M12 6H20.5Q22 6 22 7.5V15Q22 16.5 20.5 16.5H12Q10.5 16.5 10.5 15V7.5Q10.5 6 12 6ZM16.25 16.5V20M13 20H19.5"/>`)
	serverIcon      = lineIcon(`<path d="M4 3H20Q22 3 22 5V8Q22 10 20 10H4Q2 10 2 8V5Q2 3 4 3ZM6 6.5H6.2M15 6.5H18M4 14H20Q22 14 22 16V19Q22 21 20 21H4Q2 21 2 19V16Q2 14 4 14ZM6 17.5H6.2M15 17.5H18"/>`)
	miniPCIcon      = lineIcon(`<path d="M2.3 12L5.5 6Q6 5 7.5 5H16.5Q18 5 18.5 6L21.7 12M4.5 11H19.5Q22 11 22 13.5V16.5Q22 19 19.5 19H4.5Q2 19 2 16.5V13.5Q2 11 4.5 11ZM6 15H9M18 15H18.2"/>`)
)

var (
	closeRouteIcon = lineIcon(`<path d="m6 6 12 12M18 6 6 18"/>`)
	laptopIcon     = lineIcon(`<rect x="4" y="4" width="16" height="13" rx="2"/><path d="M4 17 2 20h20l-2-3"/>`)
	terminalIcon   = lineIcon(`<path d="m4 6 6 6-6 6m9 0h7"/>`)
	networkIcon    = lineIcon(`<rect x="9" y="3" width="6" height="6" rx="1"/><rect x="2" y="15" width="6" height="6" rx="1"/><rect x="16" y="15" width="6" height="6" rx="1"/><path d="M12 9v3M5 15v-3h14v3"/>`)
)

const listPage = `<path d="M4 5A2 2 0 0 1 6 3H14.5L20 8.5V19A2 2 0 0 1 18 21H6A2 2 0 0 1 4 19Z"/><path d="M14.5 3V7A1.5 1.5 0 0 0 16 8.5H20"/>`
const listSquare = `<rect x="3" y="3" width="18" height="18" rx="2.5"/>`

var (
	folderListIcon  = lineIcon(`<path d="M3 6.5A2 2 0 0 1 5 4.5H8.7Q9.5 4.5 10 5.125L11 6.375Q11.5 7 12.3 7H19A2 2 0 0 1 21 9V17.5A2 2 0 0 1 19 19.5H5A2 2 0 0 1 3 17.5Z"/>`)
	appFileIcon     = lineIcon(`<rect x="3" y="3" width="7" height="7" rx="2"/><rect x="14" y="3" width="7" height="7" rx="2"/><rect x="3" y="14" width="7" height="7" rx="2"/><rect x="14" y="14" width="7" height="7" rx="2"/>`)
	unknownFileIcon = lineIcon(listPage)
	docFileIcon     = lineIcon(listPage + `<path d="M8 12.5V11.5H16V12.5M12 11.5V17.5M10.5 17.5H13.5"/>`)
	sheetFileIcon   = lineIcon(listSquare + `<path d="M3 9H21M3 15H21M9 9V21"/>`)
	slidesFileIcon  = lineIcon(`<rect x="3" y="4" width="18" height="13" rx="2"/><path d="M12 17V21M8 21H16M8 13V11M12 13V8M16 13V10"/>`)
	textFileIcon    = lineIcon(listPage + `<path d="M8 11.5h8M8 14.5h8M8 17.5h4.5"/>`)
	imageFileIcon   = lineIcon(listSquare + `<circle cx="8.5" cy="8.5" r="1.5"/><path d="M6 21L14.4 12.6Q15.5 11.5 16.6 12.6L21 17"/>`)
	videoFileIcon   = lineIcon(listSquare + `<path d="M10 8.5L16 12L10 15.5Z"/>`)
	pdfFileIcon     = lineIcon(listPage + `<path stroke-width="1.25" d="M6.5 17.5v-5H8a1.4 1.4 0 0 1 0 2.8H6.5m4.6-2.8v5h.6a2.5 2.5 0 0 0 0-5zM16 17.5v-5h2M16 15h1.6"/>`)
	codeFileIcon    = lineIcon(listPage + `<path d="m9.5 12-2.5 2.5L9.5 17m5-5 2.5 2.5-2.5 2.5"/>`)
	audioFileIcon   = lineIcon(listSquare + `<path d="M12 15V8l4-1"/><ellipse cx="10" cy="15" rx="2" ry="1.75"/>`)
	zipFileIcon     = lineIcon(listSquare + `<path d="M12 3v10m-2-6h4m-4 3h4"/><rect x="10" y="13" width="4" height="4" rx="1"/>`)
)

func gridIcon(paths string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg viewBox="0 0 24 24" fill="currentColor">` + paths + `</svg>`))
}

var (
	folderGridIcon = gridIcon(`
        <path d="M2 10V6.5Q2 4 4.5 4H9Q10 4 10.7 4.7L12 6H19.5Q22 6 22 8.5V10H21V9Q21 8 20 8H4Q3 8 3 9V10Z"/>
        <path fill-opacity=".6" d="M1.5 11Q1.4 9.5 3 9.5H21Q22.6 9.5 22.5 11L21.7 18Q21.5 20.5 19 20.5H5Q2.5 20.5 2.3 18Z"/>`)
	videoGridIcon = gridIcon(`
        <path fill-opacity=".23" d="M2.5 9H21.5V17Q21.5 20 18.5 20H5.5Q2.5 20 2.5 17Z"/>
        <path d="M2.5 8V7Q2.5 4 5.5 4H7.5L5 8ZM7.2 8L9.7 4H12.7L10.2 8ZM12.4 8L14.9 4H17.9L15.4 8ZM17.6 8L19.9 4.3Q21.5 4.9 21.5 7V8Z"/>
        <path d="M10 12.2Q10 11.2 10.9 11.7L15 14Q15.9 14.5 15 15L10.9 17.3Q10 17.8 10 16.8Z"/>`)
	photoGridIcon = gridIcon(`
        <path fill-opacity=".17" d="M2.5 7Q2.5 4 5.5 4H18.5Q21.5 4 21.5 7V17Q21.5 20 18.5 20H5.5Q2.5 20 2.5 17Z"/>
        <path d="M9.5 9A2 2 0 1 1 5.5 9A2 2 0 1 1 9.5 9Z"/>
        <path fill-opacity=".48" d="M2.5 17L7.5 12.8Q8.5 12 9.5 12.8L18 20H5.5Q2.5 20 2.5 17Z"/>
        <path fill-opacity=".76" d="M6 20L15 10.2Q16 9.1 17 10.2L21.5 15V17Q21.5 20 18.5 20Z"/>`)
)

func fileTypeIcon(name string) *ui.SVG {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".txt", ".text", ".md", ".markdown", ".log":
		return textFileIcon
	case ".doc", ".docx", ".rtf", ".odt":
		return docFileIcon
	case ".xls", ".xlsx", ".csv", ".tsv", ".ods":
		return sheetFileIcon
	case ".ppt", ".pptx", ".odp":
		return slidesFileIcon
	case ".apk", ".dmg", ".pkg", ".exe", ".msi":
		return appFileIcon
	case ".pdf":
		return pdfFileIcon
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".heic", ".heif", ".svg", ".bmp", ".avif":
		return imageFileIcon
	case ".mp3", ".m4a", ".wav", ".flac", ".aac", ".ogg", ".opus":
		return audioFileIcon
	case ".zip", ".tar", ".gz", ".tgz", ".7z", ".rar", ".xz", ".bz2":
		return zipFileIcon
	case ".go", ".ts", ".tsx", ".js", ".jsx", ".py", ".rs", ".kt", ".swift", ".java", ".c", ".cpp", ".h", ".json", ".yaml", ".yml", ".toml", ".sh", ".sql", ".html", ".css":
		return codeFileIcon
	}
	if api.VideoType(name) != "" {
		return videoFileIcon
	}
	return unknownFileIcon
}

func fileIconPalette(shape *ui.SVG) folderPalette {
	palette := "slate"
	switch shape {
	case imageFileIcon, sheetFileIcon:
		palette = "teal"
	case videoFileIcon:
		palette = "plum"
	case audioFileIcon:
		palette = "rose"
	case zipFileIcon, slidesFileIcon:
		palette = "amber"
	case codeFileIcon:
		palette = "indigo"
	case unknownFileIcon:
		palette = "graphite"
	case pdfFileIcon:
		palette = "clay"
	}
	return folderPaletteByID(palette)
}

func fileGlyph(c *ui.Context, name string) {
	shape := fileTypeIcon(name)
	icon(c, shape, listIconSize, fileIconPalette(shape).icon(c.Theme().Dark))
}

func fileBadge(c *ui.Context, name string) {
	ui.Box(c).Size(compactHeight, compactHeight).Shrink(0).Center().Children(func() { fileGlyph(c, name) })
}
