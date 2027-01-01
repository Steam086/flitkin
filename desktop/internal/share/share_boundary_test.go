package share

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"flitkin/internal/i18n"
)

func TestRangeBudgetPreservesFullDownload(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "file.txt")
	content := strings.Repeat("ab", maxFileFragments+1)
	must(t, os.WriteFile(path, []byte(content), 0600))
	s, err := startShare(t.Context(), localTestNet, testSharePaths(t, []string{path}), shareOptions{})
	must(t, err)
	t.Cleanup(func() { s.stop("test") })
	h, _ := requestShare(t, "POST", s.link(), "", http.StatusSeeOther)
	url := "http://" + s.host + h.Get("Location")
	s.mu.Lock()
	for i := int64(0); i < maxFileFragments-1; i++ {
		s.status.sent += s.downloads[0].record(2*i+1, 2*i+2)
	}
	s.fragments = s.downloads[0].fragments()
	s.mu.Unlock()
	requestShare(t, "GET", url, "-1", http.StatusPartialContent)
	h, _ = requestShare(t, "GET", url, "1-1", http.StatusRequestedRangeNotSatisfiable)
	if h.Get("Content-Range") != fmt.Sprintf("bytes */%d", len(content)) || s.snapshot().sent != maxFileFragments {
		t.Fatal("range rejection changed progress")
	}
	_, got := requestShare(t, "GET", url, "", http.StatusOK)
	waitClosed(t, s)
	s.mu.Lock()
	defer s.mu.Unlock()
	if got != content || s.status.sent != int64(len(content)) || s.fragments != 0 || s.downloads[0].spans != nil {
		t.Fatal("full retry did not release range metadata or counted bytes twice")
	}
}

func TestSessionBudgetRejectsFurtherRangesAndReleasesFailedReservations(t *testing.T) {
	s := testShare(t, false, "file.txt")
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Range", "bytes=1-1")
	s.mu.Lock()
	s.fragments = maxShareFragments
	s.mu.Unlock()
	w := httptest.NewRecorder()
	s.file(w, req, 0, i18n.English)
	if w.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Fatal("global fragment budget ignored")
	}
	s.mu.Lock()
	s.fragments--
	s.mu.Unlock()
	req.Header.Set("Range", "bytes=100-")
	w = httptest.NewRecorder()
	s.file(w, req, 0, i18n.Chinese)
	s.mu.Lock()
	defer s.mu.Unlock()
	if w.Code != http.StatusRequestedRangeNotSatisfiable || s.fragments != maxShareFragments-1 || s.downloads[0].busy {
		t.Fatal("invalid range left a reservation behind")
	}
}
