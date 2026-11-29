package webui

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
)

type ArtworkBackend interface {
	ReadArtwork(context.Context, string, string, int) ([]byte, string, error)
}

func artworkURL(recording Recording, path string) string {
	if recording.ID == "" || recording.Fingerprint == "" || path == "" {
		return ""
	}
	index := slices.Index(recording.Artwork, path)
	if index < 0 {
		return ""
	}
	query := url.Values{
		"recording":   {recording.ID},
		"fingerprint": {recording.Fingerprint},
		"candidate":   {strconv.Itoa(index)},
	}
	return "/artwork?" + query.Encode()
}

func (s *server) artwork(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	backend, ok := s.backend.(ArtworkBackend)
	query := r.URL.Query()
	recording, fingerprint := query.Get("recording"), query.Get("fingerprint")
	index, err := strconv.Atoi(query.Get("candidate"))
	if !ok || recording == "" || fingerprint == "" || err != nil || index < 0 {
		http.NotFound(w, r)
		return
	}
	data, contentType, err := backend.ReadArtwork(r.Context(), recording, fingerprint, index)
	if err != nil || len(data) == 0 || (contentType != "image/png" && contentType != "image/jpeg") {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}
