package share

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"flitkin/internal/i18n"
)

func TestMain(m *testing.M) {
	i18n.SetLanguage(i18n.Chinese)
	os.Exit(m.Run())
}

func TestBrowserLanguageIsPerRequest(t *testing.T) {
	before := i18n.Language()
	s := testShare(t, false, "局域网 & 1.txt")
	for _, test := range []struct{ header, language, title, count string }{
		{"zh-CN,en;q=0.8", "zh-CN", "下载文件", "1 个文件"},
		{"en", "en", "Download file", "1 file"},
		{"de,fr", "en", "Download file", "1 file"},
		{"", "en", "Download file", "1 file"},
	} {
		r := httptest.NewRequest("GET", s.link(), nil)
		r.Header.Set("Accept-Language", test.header)
		r.RemoteAddr = "127.0.0.1:1234"
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		body := w.Body.String()
		if w.Code != 200 || w.Header().Get("Content-Language") != test.language ||
			!strings.Contains(body, `<html lang="`+test.language+`">`) ||
			!strings.Contains(body, test.title) || !strings.Contains(body, test.count) ||
			!strings.Contains(body, "局域网 &amp; 1.txt") || strings.Contains(body, "ZgotmplZ") {
			t.Errorf("bad share preview for %q: status %d, language %q", test.header, w.Code, w.Header().Get("Content-Language"))
		}
		if i18n.Language() != before {
			t.Fatal("browser language changed the application language")
		}
	}
}
