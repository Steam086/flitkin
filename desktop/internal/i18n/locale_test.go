package i18n

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"

	"flitkin/internal/privatefile"
)

var verbs = regexp.MustCompile(`%[-0+#.0-9]*[a-zA-Z%]`)

func TestCatalogs(t *testing.T) {
	if len(zhCN) != len(en) {
		t.Fatalf("unequal catalog sizes, zh-CN %d, en %d", len(zhCN), len(en))
	}
	plurals := 0
	for key, text := range en {
		other, ok := zhCN[key]
		if !ok || strings.TrimSpace(other) == "" || strings.TrimSpace(text) == "" {
			t.Errorf("empty or missing translation %q", key)
		}
		if !slices.Equal(verbs.FindAllString(text, -1), verbs.FindAllString(other, -1)) {
			t.Errorf("different format arguments in %s: %q vs %q", key, text, other)
		}
		if key != "language.chinese" && strings.ContainsFunc(text, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
			t.Errorf("untranslated English message %s", key)
		}
		if key, one := strings.CutSuffix(key, ".one"); one {
			plurals++
			args := verbs.FindAllString(text, -1)
			if len(args) == 0 || args[0] != "%d" || !slices.Equal(args, verbs.FindAllString(en[key], -1)) {
				t.Errorf("invalid singular or missing plural %q", key)
			}
		}
	}
	t.Logf("%d messages per catalog, including %d singular forms", len(en), plurals)
}

func TestCatalogUsage(t *testing.T) {
	fset := token.NewFileSet()
	used := map[string]bool{}
	templateKey := regexp.MustCompile(`\.Locale\.Text "([^"]+)"`)
	use := func(key string, pos token.Pos) {
		used[key] = true
		if _, ok := en[key]; !ok {
			t.Errorf("%s: unknown message %q", fset.Position(pos), key)
		}
	}
	for _, glob := range []string{"*.go", "cmd/*/*.go", "internal/*/*.go"} {
		paths, err := filepath.Glob(filepath.Join("..", "..", glob))
		if err != nil || len(paths) == 0 {
			t.Fatalf("source glob %s: %v", glob, err)
		}
		for _, path := range paths {
			if strings.HasSuffix(path, "_test.go") || filepath.Base(filepath.Dir(path)) == "i18n" ||
				filepath.Base(path) == "update.go" {
				continue
			}
			f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.BasicLit:
					if n.Kind != token.STRING {
						break
					}
					value, _ := strconv.Unquote(n.Value)
					if strings.ContainsFunc(value, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
						t.Errorf("%s: hard-coded Chinese string", fset.Position(n.Pos()))
					}
					if _, ok := en[value]; ok {
						used[value] = true
					}
					if strings.Contains(value, ".Locale.Text") {
						for _, match := range templateKey.FindAllStringSubmatch(value, -1) {
							use(match[1], n.Pos())
						}
					}
				case *ast.CallExpr:
					selector, ok := n.Fun.(*ast.SelectorExpr)
					if !ok || len(n.Args) == 0 {
						break
					}
					pkg, ok := selector.X.(*ast.Ident)
					if filepath.Base(filepath.Dir(path)) == "gui" {
						index := -1
						if ok && pkg.Name == "ui" && len(n.Args) > 1 {
							switch selector.Sel.Name {
							case "Text", "Textf", "Button":
								index = 1
							}
						}
						switch selector.Sel.Name {
						case "Label", "Description", "Placeholder", "Tooltip":
							index = 0
						}
						if index >= 0 {
							if lit, ok := n.Args[index].(*ast.BasicLit); ok && lit.Kind == token.STRING {
								value, _ := strconv.Unquote(lit.Value)
								if strings.ContainsFunc(value, unicode.IsLetter) {
									t.Errorf("%s: UI literal bypasses catalog", fset.Position(lit.Pos()))
								}
							}
						}
					}
					if !ok || (pkg.Name != "i18n" && pkg.Name != "locale") || (selector.Sel.Name != "Text" && selector.Sel.Name != "Wire" && selector.Sel.Name != "Error") {
						break
					}
					lit, ok := n.Args[0].(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						break
					}
					key, _ := strconv.Unquote(lit.Value)
					use(key, n.Pos())
					if len(n.Args) > 1 {
						count := 0
						for _, verb := range verbs.FindAllString(en[key], -1) {
							if verb != "%%" {
								count++
							}
						}
						if count != len(n.Args)-1 {
							t.Errorf("%s: %q expects %d arguments, got %d", fset.Position(n.Pos()), key, count, len(n.Args)-1)
						}
					}
				}
				return true
			})
		}
	}
	for key := range en {
		if !used[strings.TrimSuffix(key, ".one")] {
			t.Errorf("unused translation: %q", key)
		}
	}
}

func TestLocales(t *testing.T) {
	for tag, want := range map[string]Locale{
		"zh": Chinese, "zh_CN.UTF-8": Chinese, "ZH-Hans": Chinese, "zh-Hans-SG": Chinese, "zh-SG": Chinese,
		"en_US": English, "zh-Hant": English, "zh-TW": English, "en": English, "fr": English, "": English,
	} {
		if got := Match(tag); got != want {
			t.Errorf("Match(%q) = %q, want %q", tag, got, want)
		}
	}
	for tag, want := range map[string]struct {
		locale Locale
		ok     bool
	}{
		"en": {English, true}, "en_US.UTF-8": {English, true}, "EN-gb": {English, true},
		"zh": {Chinese, true}, "zh-CN": {Chinese, true}, "zh_CN.UTF-8@euro": {Chinese, true},
		"zh-SG": {Chinese, true}, "zh-Hans": {Chinese, true}, "zh-Hans-HK": {Chinese, true},
		"zh-TW": {"", false}, "zh-Hant": {"", false}, "fr": {"", false}, "english": {"", false}, "": {"", false},
	} {
		got, ok := ParseLocale(tag)
		if got != want.locale || ok != want.ok {
			t.Errorf("ParseLocale(%q) = (%q, %v), want (%q, %v)", tag, got, ok, want.locale, want.ok)
		}
	}
	for list, want := range map[string]struct {
		locale Locale
		ok     bool
	}{
		"":            {"", false},
		":::":         {"", false},
		"zh_CN:en":    {Chinese, true},
		"en_US:zh_CN": {English, true},
		"fr:zh_CN:en": {Chinese, true},
		"fr:de":       {English, true},
		"C:zh_CN":     {English, true},
		"POSIX:zh_CN": {English, true},
		"zh-Hant:zh":  {Chinese, true},
		"zh-Hans-SG":  {Chinese, true},
	} {
		got, ok := MatchList(list)
		if got != want.locale || ok != want.ok {
			t.Errorf("MatchList(%q) = (%q, %v), want (%q, %v)", list, got, ok, want.locale, want.ok)
		}
	}
	for header, want := range map[string]Locale{
		"zh-CN, en;q=0.7": Chinese, "fr, zh-Hans;q=0.8, en;q=0.3": Chinese,
		"zh-CN;q=0.4, en-US": English, "fr-FR": English, "en-GB, zh-CN": English, "zh;q=0": English, "": English,
	} {
		if got := ForBrowser(header); got != want {
			t.Errorf("ForBrowser(%q) = %q, want %q", header, got, want)
		}
	}
}

func TestPreference(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FLITKIN_LANG", "")
	t.Setenv("LC_ALL", "")
	t.Setenv("LANGUAGE", "")
	t.Setenv("LC_MESSAGES", "zh_CN.UTF-8")
	t.Setenv("LANG", "en")
	if Load(dir) != Chinese {
		t.Fatal("first launch ignored LC_MESSAGES")
	}
	for _, locale := range []Locale{English, Chinese} {
		if err := locale.Save(dir); err != nil || Load(dir) != locale {
			t.Fatalf("reading %s preference: %v", locale, err)
		}
	}
	items, err := os.ReadDir(dir)
	if err != nil || len(items) != 1 {
		t.Fatal("temporary file left behind")
	}
	if privatefile.CheckPath(filepath.Join(dir, filename)) != nil {
		t.Fatal("preference not private")
	}
	t.Setenv("LC_ALL", "fr")
	if err := os.WriteFile(filepath.Join(dir, filename), []byte("broken"), 0600); err != nil || Load(dir) != English {
		t.Fatal("could not fall back to English")
	}
	if err := os.WriteFile(filepath.Join(dir, filename), []byte("zh-CN"+strings.Repeat(" ", 32)), 0600); err != nil || Load(dir) != English {
		t.Fatal("oversized locale file replaced the fallback")
	}
	if !errors.Is(Locale("unsupported").Save(dir), os.ErrInvalid) || !errors.Is(English.Save(""), os.ErrInvalid) {
		t.Fatal("invalid choice or directory accepted")
	}
}

func TestLoadCLIPrecedence(t *testing.T) {
	dir := t.TempDir()
	clearEnv := func() {
		for _, k := range []string{"FLITKIN_LANG", "LC_ALL", "LANGUAGE", "LC_MESSAGES", "LANG"} {
			t.Setenv(k, "")
		}
	}
	if err := Chinese.Save(dir); err != nil {
		t.Fatal(err)
	}
	clearEnv()
	if got := LoadCLI(dir); got != Chinese {
		t.Fatalf("LoadCLI without env = %q, want %q", got, Chinese)
	}
	t.Setenv("LANG", "en_US.UTF-8")
	if got := LoadCLI(dir); got != English {
		t.Fatalf("LANG did not override saved display-language: got %q", got)
	}
	t.Setenv("LC_MESSAGES", "zh_CN.UTF-8")
	if got := LoadCLI(dir); got != Chinese {
		t.Fatalf("LC_MESSAGES did not override LANG: got %q", got)
	}
	t.Setenv("LANGUAGE", "en:zh_CN")
	if got := LoadCLI(dir); got != English {
		t.Fatalf("LANGUAGE did not override LC_MESSAGES: got %q", got)
	}
	t.Setenv("LANGUAGE", "fr:zh_CN")
	if got := LoadCLI(dir); got != Chinese {
		t.Fatalf("LANGUAGE fallback list failed: got %q", got)
	}
	t.Setenv("LC_ALL", "en_US.UTF-8")
	if got := LoadCLI(dir); got != English {
		t.Fatalf("LC_ALL did not override LANGUAGE: got %q", got)
	}
	t.Setenv("FLITKIN_LANG", "zh-CN")
	if got := LoadCLI(dir); got != Chinese {
		t.Fatalf("FLITKIN_LANG did not override LC_ALL: got %q", got)
	}
	clearEnv()
	if err := English.Save(dir); err != nil {
		t.Fatal(err)
	}
	if got := LoadCLI(dir); got != English {
		t.Fatalf("LoadCLI saved English = %q, want %q", got, English)
	}
	t.Setenv("LANGUAGE", "zh_CN")
	if got := LoadCLI(dir); got != Chinese {
		t.Fatalf("LANGUAGE=zh_CN did not override saved English: got %q", got)
	}
}

func TestClipboardAndDeviceLabels(t *testing.T) {
	if English.Text("sync.sent") != "Copy request delivered. Confirm on the other device." || Chinese.Text("sync.sent") != "复制请求已送达，请在对方设备确认" {
		t.Error("a request receipt does not confirm a notification or a clipboard write")
	}
	defer SetLanguage(Language())
	SetLanguage(Chinese)
	if Text("clipboard.text") != "文本" || Text("clipboard.images") != "图片" || Display(Wire("clipboard.large")) != "文本超过 1 MiB，请选择「发送为 TXT」" {
		t.Fatal("wrong clipboard labels")
	}
	SetLanguage(English)
	if Display(Wire("clipboard.large")) != "Text exceeds 1 MiB. Choose “Send as TXT”." || Text("folder.trusted") != "Trusted devices" || Display(Wire("trust.trusted")) != "Trusted device" || Display(Wire("kind.image")) != "image" || Display(Wire("kind.text")) != "text" {
		t.Fatal("UI labels changed wire vocabulary")
	}
}

func TestDisplay(t *testing.T) {
	defer SetLanguage(Language())
	SetLanguage(English)
	cause := Error("name.unsupported", '?')
	wrapped := Error("archive.item", 2, cause)
	if !errors.Is(wrapped, cause) {
		t.Fatal("message lost its cause")
	}
	for src, want := range map[string]string{
		Wire("route.lan"): "LAN", Wire("route.both"): "LAN, Tailscale",
		Wire("status.retryIn", "2s"):                 "Offline · Retrying in 2s",
		Wire("archive.duplicate", Wire("route.lan")): "Duplicate path in archive: fk:route.lan",
		Wire("name.control", '\x00'):                 English.Text("name.control", '\x00'),
		Wire("format.percentage", 25):                "25%",
		Wire("name.limit", 222, 220):                 English.Text("name.limit", 222, 220),
		"传输记录 %s / <file>":                           "传输记录 %s / <file>",
		"fk:unknown":                                 "fk:unknown", "fk:status.retryIn:[": "fk:status.retryIn:[",
		wrapped.Error(): "Item 2: " + English.Text("name.unsupported", '?'),
	} {
		if got := Display(src); got != want {
			t.Errorf("Display(%q) = %q, want %q", src, got, want)
		}
	}
	if got := Text("share.count", 1); got != "1 file" {
		t.Errorf("singular %q", got)
	}
	for _, n := range []int{0, 2, 42} {
		if got := Text("share.count", n); got != fmt.Sprintf("%d files", n) {
			t.Errorf("plural %q", got)
		}
	}
	when := time.Date(2025, 8, 19, 12, 34, 0, 0, time.UTC)
	if when.Format(Text("date.full")) != "Aug 19, 2025" {
		t.Fatal("English date")
	}
	SetLanguage(Chinese)
	if got := Display(wrapped.Error()); got != "第 2 项："+Chinese.Text("name.unsupported", '?') {
		t.Error("nested error did not switch to Chinese")
	}
	if when.Format(Text("date.full")) != "2025 年 8 月 19 日" {
		t.Fatal("Chinese date")
	}
}

func TestWireDoesNotUseDisplayCopy(t *testing.T) {
	defer SetLanguage(Language())
	for _, lang := range []Locale{English, Chinese} {
		SetLanguage(lang)
		if got := Wire("route.lan"); got != "fk:route.lan" || Display(got) != Text("route.lan") {
			t.Errorf("%s route: %q", lang, got)
		}
		if Display("局域网") != "局域网" || Display("route.lan") != "route.lan" {
			t.Error("plain data was reinterpreted as a message")
		}
	}
}

func TestPhoneHelpIncludesRemoteFolderRequirements(t *testing.T) {
	for _, key := range []string{"route.phoneHelp", "guiTail.phoneHint", "cliTail.mobile", "cli.pairHelp"} {
		for _, phrase := range []string{"remote receiving", "folder", "Tailscale"} {
			if !strings.Contains(en[key], phrase) {
				t.Errorf("%s missing %s", key, phrase)
			}
		}
		for _, phrase := range []string{"远程收件", "文件夹", "Tailscale"} {
			if !strings.Contains(zhCN[key], phrase) {
				t.Errorf("%s missing %s", key, phrase)
			}
		}
	}
}
