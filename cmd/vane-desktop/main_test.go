package main

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"vane/frontend"
)

func TestDesktopAssetHandlerInjectsBaseTokenAndFallsBackToSPA(t *testing.T) {
	if _, err := fs.Stat(frontend.DistFS(), "index.html"); err != nil {
		t.Skip("frontend dist not built")
	}
	h := desktopAssetHandler("127.0.0.1:45678", "tok-abc-123")
	for _, path := range []string{"/", "/index.html", "/some/client/route"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: status=%d", path, rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, `window.__VANE_API_BASE__="http://127.0.0.1:45678"`) {
			t.Errorf("GET %s: API base not injected", path)
		}
		if !strings.Contains(body, `window.__VANE_TOKEN__="tok-abc-123"`) {
			t.Errorf("GET %s: API token not injected", path)
		}
		if !strings.Contains(body, `id="root"`) {
			t.Errorf("GET %s: index.html content missing", path)
		}
	}
}
