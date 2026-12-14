package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"unicode/utf8"

	"track-tagger/internal/catalog"
	"track-tagger/internal/media"
)

// Persist only audio hashes, never parsed metadata or approval decisions.
// A miss, unreadable row or failed write simply costs another preview read.
const maxAudioPreviewBytes = 64 << 10

type audioPreviewHash struct {
	Stamp  media.FileStamp
	SHA256 string
}

func (s *Store) loadAudioPreview(ctx context.Context, id string) map[string]audioPreviewHash {
	var data, checksum []byte
	if err := s.db.QueryRowContext(ctx, "SELECT hashes, checksum FROM audio_previews WHERE id=? AND length(hashes)<=? AND length(checksum)=32", id, maxAudioPreviewBytes).Scan(&data, &checksum); err != nil {
		return nil
	}
	digest := sha256.Sum256(data)
	var saved map[string]audioPreviewHash
	if !bytes.Equal(checksum, digest[:]) || json.Unmarshal(data, &saved) != nil {
		return nil
	}
	return saved
}

func (e *Engine) restoreAudioPreview(inputs map[string]media.FileStamp, saved map[string]audioPreviewHash) {
	e.previewMu.Lock()
	defer e.previewMu.Unlock()
	for path, entry := range saved {
		if stamp, ok := inputs[path]; ok && stamp == entry.Stamp && catalog.IsAudio(path) {
			if b, err := hex.DecodeString(entry.SHA256); err == nil && len(b) == sha256.Size {
				e.browseCache.SeedAudioHash(path, stamp, entry.SHA256)
			}
		}
	}
}

func (s *Store) rememberAudioPreview(ctx context.Context, inputs map[string]media.FileStamp, r catalog.Recording, saved map[string]audioPreviewHash) {
	hashes := make(map[string]audioPreviewHash)
	for _, ev := range r.Evidence {
		if !catalog.IsAudio(ev.Path) || !utf8.ValidString(ev.Path) {
			continue
		}
		stamp, ok := inputs[ev.Path]
		if !ok || stamp.Size != ev.Size || stamp.ModTime != ev.ModTime {
			return
		}
		hashes[ev.Path] = audioPreviewHash{stamp, ev.SHA256}
	}
	if len(hashes) == 0 || maps.Equal(hashes, saved) {
		return
	}
	data, err := json.Marshal(hashes)
	if err != nil || len(data) > maxAudioPreviewBytes {
		return
	}
	digest := sha256.Sum256(data)
	_, _ = s.db.ExecContext(ctx, "INSERT OR REPLACE INTO audio_previews(id, hashes, checksum) VALUES(?,?,?)", r.ID, data, digest[:])
}
