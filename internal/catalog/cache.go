package catalog

import (
	"context"
	"fmt"
	"os"
	"track-tagger/internal/media"
)

// BrowseCache avoids reading unchanged payloads repeatedly while browsing. It is
// not an integrity check: Scan and ValidateEvidence always read current bytes.
// Callers serialize access. Entries for removed paths are pruned after each scan.
type BrowseCache struct {
	entries map[string]cachedEvidence
	stamped map[string]stampedEvidence
}
type stampedEvidence struct {
	stamp    media.FileStamp
	evidence Evidence
}
type cachedEvidence struct {
	info     os.FileInfo
	evidence Evidence
}

func (c *BrowseCache) Fingerprint(path string) (Evidence, error) {
	return c.FingerprintContext(context.Background(), path)
}
func (c *BrowseCache) FingerprintContext(ctx context.Context, path string) (Evidence, error) {
	if err := ctx.Err(); err != nil {
		return Evidence{}, err
	}
	if err := media.CheckLocal(path); err != nil {
		return Evidence{}, err
	}
	st, err := os.Stat(path)
	if err != nil {
		return Evidence{}, err
	}
	if old, ok := c.entries[path]; ok && os.SameFile(old.info, st) && old.info.Size() == st.Size() && old.info.ModTime().Equal(st.ModTime()) {
		return old.evidence, nil
	}
	ev, err := FingerprintContext(ctx, path)
	if err != nil {
		return Evidence{}, err
	}
	after, err := os.Stat(path)
	if err != nil {
		return Evidence{}, err
	}
	if os.SameFile(st, after) && after.Size() == ev.Size && after.ModTime().UnixNano() == ev.ModTime {
		if c.entries == nil {
			c.entries = map[string]cachedEvidence{}
		}
		c.entries[path] = cachedEvidence{after, ev}
	}
	return ev, nil
}

// SeedAudioHash restores a preview hint. FingerprintStampedContext rechecks
// the current file identity before returning even an exact stamp match.
func (c *BrowseCache) SeedAudioHash(path string, stamp media.FileStamp, digest string) {
	if c.stamped == nil {
		c.stamped = make(map[string]stampedEvidence)
	}
	if _, ok := c.stamped[path]; !ok {
		c.stamped[path] = stampedEvidence{stamp, Evidence{Path: path, Size: stamp.Size, ModTime: stamp.ModTime, SHA256: digest}}
	}
}

// FingerprintStamped uses the same filesystem identity as a persisted
// completed preview, including change time when the filesystem exposes it.
func (c *BrowseCache) FingerprintStamped(path string) (Evidence, error) {
	stamp, err := media.PreviewFileStamp(path)
	if err != nil {
		return c.Fingerprint(path)
	}
	return c.FingerprintStampedContext(context.Background(), path, stamp)
}

func (c *BrowseCache) FingerprintStampedContext(ctx context.Context, path string, stamp media.FileStamp) (Evidence, error) {
	if err := ctx.Err(); err != nil {
		return Evidence{}, err
	}
	// The caller may have collected this stamp before hashing earlier tracks.
	// Recheck it even when cached evidence matches the inventory.
	old, ok := c.stamped[path]
	ev := old.evidence
	if !ok || old.stamp != stamp {
		var err error
		ev, err = FingerprintContext(ctx, path)
		if err != nil {
			return Evidence{}, err
		}
	}
	after, err := media.PreviewFileStamp(path)
	if err != nil {
		return Evidence{}, err
	}
	if after != stamp || ev.Size != stamp.Size || ev.ModTime != stamp.ModTime {
		return Evidence{}, fmt.Errorf("%w: %s", ErrFileChanged, path)
	}
	if c.stamped == nil {
		c.stamped = make(map[string]stampedEvidence)
	}
	c.stamped[path] = stampedEvidence{stamp, ev}
	return ev, nil
}

func ScanCached(source string, cache *BrowseCache) ([]Recording, error) {
	return AssumeUS.ScanCached(source, cache)
}

func (policy DatePolicy) ScanCached(source string, cache *BrowseCache) ([]Recording, error) {
	recordings, err := policy.scan(source, cache.Fingerprint)
	if err != nil {
		return nil, err
	}
	cache.Retain(recordings)
	return recordings, nil
}

// Retain drops removed inputs after reconciliation, keeping failed recordings'
// entries until they can be inspected successfully.
func (c *BrowseCache) Retain(recordings []Recording) {
	live := map[string]bool{}
	var failed []string
	for _, r := range recordings {
		if r.Status == "failed" {
			failed = append(failed, r.Path)
		}
		for _, ev := range r.Evidence {
			live[ev.Path] = true
		}
	}
	isLive := func(path string) bool {
		if live[path] {
			return true
		}
		for _, dir := range failed {
			if within(dir, path) {
				return true
			}
		}
		return false
	}
	for path := range c.entries {
		if !isLive(path) {
			delete(c.entries, path)
		}
	}
	for path := range c.stamped {
		if !isLive(path) {
			delete(c.stamped, path)
		}
	}
}
