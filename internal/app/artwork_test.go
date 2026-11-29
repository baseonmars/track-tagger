package app

import (
	"bytes"
	"html"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestWebArtworkPreview(t *testing.T) {
	e, _ := engineFixture(t, DryRun)
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	art := filepath.Join(e.Source, "cover.png")
	invalid := filepath.Join(e.Source, "fake.png")
	for path, data := range map[string][]byte{art: buffer.Bytes(), invalid: []byte("<html>not an image</html>")} {
		if err := os.WriteFile(path, data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	s := realWeb(t, e, false)
	_, page := s.recordingPage()
	option := regexp.MustCompile(`<option value="[^"]+[/\\]cover\.png" data-preview-url="([^"]+)"`).FindStringSubmatch(page)
	if len(option) != 2 {
		t.Fatal("cover option has no preview URL")
	}
	endpoint := html.UnescapeString(option[1])
	u, err := url.Parse(endpoint)
	if err != nil || u.Path != "/artwork" || strings.Contains(endpoint, "cover.png") || strings.Contains(endpoint, "source") {
		t.Fatalf("expected opaque preview URL, got %q", endpoint)
	}
	if !strings.Contains(page, `<img src="`+option[1]+`"`) {
		t.Fatal("selected cover lacks an initial preview")
	}

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		request, err := http.NewRequest(method, s.server.URL+endpoint, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := s.client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK || resp.ContentLength != int64(buffer.Len()) {
			t.Fatalf("%s: status=%d length=%d err=%v", method, resp.StatusCode, resp.ContentLength, err)
		}
		if resp.Header.Get("Content-Type") != "image/png" || resp.Header.Get("X-Content-Type-Options") != "nosniff" || resp.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: unexpected headers %v", method, resp.Header)
		}
		if (method == http.MethodGet && !bytes.Equal(body, buffer.Bytes())) || (method == http.MethodHead && len(body) != 0) {
			t.Fatalf("%s: unexpected response body", method)
		}
	}

	for key, value := range map[string]string{"candidate": "-1", "recording": "other", "fingerprint": "stale"} {
		query := u.Query()
		query.Set(key, value)
		s.request(http.MethodGet, "/artwork?"+query.Encode(), nil, http.StatusNotFound)
	}
	query := u.Query()
	query.Set("candidate", "1") // The fake image is the second candidate.
	s.request(http.MethodGet, "/artwork?"+query.Encode(), nil, http.StatusNotFound)

	// Equal-sized changes with the original timestamp must invalidate the URL.
	st, err := os.Stat(art)
	if err != nil {
		t.Fatal(err)
	}
	modified := bytes.Clone(buffer.Bytes())
	modified[len(modified)-1] ^= 1
	if err := os.WriteFile(art, modified, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(art, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	s.request(http.MethodGet, endpoint, nil, http.StatusNotFound)

	// Identical outside bytes still must not be served through a symlink.
	outside := filepath.Join(t.TempDir(), "outside.png")
	if err := os.WriteFile(outside, buffer.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(art); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, art); err != nil {
		t.Logf("symlink unavailable: %v", err)
		return
	}
	s.request(http.MethodGet, endpoint, nil, http.StatusNotFound)
}
