package console

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func get(t *testing.T, path string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/console/"+path, nil)
	for i := 0; i < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	http.StripPrefix("/console/", Handler()).ServeHTTP(w, r)
	return w
}

func TestFilesAreServed(t *testing.T) {
	entries, err := static.ReadDir("static")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		w := get(t, e.Name())
		h := w.Result().Header
		if w.Code != http.StatusOK || w.Body.Len() == 0 || h.Get("Content-Type") == "" {
			t.Errorf("%s: status %d, %d bytes, type %q", e.Name(), w.Code, w.Body.Len(), h.Get("Content-Type"))
		}
		if h.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(h.Get("Content-Security-Policy"), "default-src 'none'") {
			t.Errorf("%s: headers %v", e.Name(), h)
		}
		if w := get(t, e.Name(), "If-None-Match", h.Get("Etag")); w.Code != http.StatusNotModified {
			t.Errorf("%s: unchanged, but status %d", e.Name(), w.Code)
		}
	}
	if page := get(t, ""); page.Code != http.StatusOK || !strings.HasPrefix(page.Body.String(), "<!doctype html>") {
		t.Errorf("the page: status %d, %.40q", page.Code, page.Body)
	}
	for _, path := range []string{"none.js", "../console.go", "static/app.js", "/"} {
		if w := get(t, path); w.Code != http.StatusNotFound {
			t.Errorf("%q: status %d", path, w.Code)
		}
	}
}

// What the policy forbids would fail silently in a browser: code and styles in
// the page itself, HTML made from strings, and anything from another host.
func TestFilesObeyThePolicy(t *testing.T) {
	forbidden := regexp.MustCompile(`innerHTML|outerHTML|insertAdjacentHTML|document\.write|\beval\(|new Function|<style|<script>|\son[a-z]+="|\sstyle="|https?://`)
	allowed := map[string]bool{"http://www.w3.org/2000/svg": true, "https://api.example.com": true} // a name and a placeholder
	links := regexp.MustCompile(`(?:src|href)="([^"#]+)"|from '\./([^']+)'|url\("([^"]+)"\)`)
	entries, err := static.ReadDir("static")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".woff2") || strings.HasSuffix(e.Name(), ".txt") {
			continue
		}
		text := get(t, e.Name()).Body.String()
		for u := range allowed {
			text = strings.ReplaceAll(text, u, "")
		}
		for _, found := range forbidden.FindAllString(text, -1) {
			t.Errorf("%s contains %q", e.Name(), found)
		}
		for _, m := range links.FindAllStringSubmatch(text, -1) {
			if name := m[1] + m[2] + m[3]; get(t, name).Code != http.StatusOK {
				t.Errorf("%s refers to %q, which does not exist", e.Name(), name)
			}
		}
	}
}
