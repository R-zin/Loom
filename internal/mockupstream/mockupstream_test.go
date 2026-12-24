package mockupstream

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"
)

func TestLimitsEachKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := New(Options{Keys: []string{"a", "b"}, Limit: 2, Window: 10 * time.Second})
		h := s.Handler()
		get := func(key string, status int, retryAfter string) {
			t.Helper()
			r := httptest.NewRequestWithContext(t.Context(), "GET", "/v1/items/1", nil)
			r.Header.Set("Authorization", "Bearer "+key)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != status || w.Header().Get("Retry-After") != retryAfter {
				t.Fatalf("%s: got %d, Retry-After %q", key, w.Code, w.Header().Get("Retry-After"))
			}
		}
		get("nobody", http.StatusUnauthorized, "")
		get("a", 200, "")
		get("a", 200, "")
		time.Sleep(2500 * time.Millisecond)
		get("a", 429, "8") // rounded up
		get("b", 200, "")
		get("a", 429, "8")
		time.Sleep(8 * time.Second)
		get("a", 200, "")
		if got, want := s.Stats()["a"], (KeyStats{OK: 3, Limited: 2, Violations: 1}); got != want {
			t.Errorf("stats = %+v, want %+v", got, want)
		}
	})
}
