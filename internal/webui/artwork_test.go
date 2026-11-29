package webui

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestArtworkPreviewGuards(t *testing.T) {
	const query = "/artwork?recording=a&fingerprint=b&candidate=0"
	for _, tc := range []struct {
		name, method, address string
		cfg                   Config
		status                int
	}{
		{"host", http.MethodGet, "http://evil.example" + query, Config{}, http.StatusForbidden},
		{"authentication", http.MethodHead, "http://localhost" + query, Config{Remote: true, Token: "1234567890123456"}, http.StatusUnauthorized},
		{"post", http.MethodPost, "http://localhost" + query, Config{Writable: true}, http.StatusMethodNotAllowed},
		{"raw path", http.MethodGet, "http://localhost/artwork?path=/etc/passwd", Config{}, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &fakeBackend{}
			handler, err := New(tc.cfg, b)
			if err != nil {
				t.Fatal(err)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(tc.method, tc.address, nil))
			if response.Code != tc.status {
				t.Fatalf("status %d, want %d", response.Code, tc.status)
			}
			if b.applied != 0 || b.saved != 0 || b.undone != 0 {
				t.Fatal("artwork preview mutated backend")
			}
		})
	}
}
