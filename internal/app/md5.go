package app

import (
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"track-tagger/internal/catalog"
	"track-tagger/internal/media"
)

var gnuMD5 = regexp.MustCompile(`(?i)^([0-9a-f]{32})[ \t][ *]?(.+)$`)
var bsdMD5 = regexp.MustCompile(`(?i)^MD5 \((.+)\) = ([0-9a-f]{32})$`)

type manifestDecision struct {
	Path   string
	Remove bool
	Reason string
}

type trackChecksum struct {
	md5     string
	changes bool
	renames bool
}

// classifyMD5 accepts only complete, valid whole-file manifests. Paths in
// manifests are matched against discovered FLACs and never opened directly.
func classifyMD5(path, expectedHash string, lookup func(string) (trackChecksum, error)) (manifestDecision, error) {
	d := manifestDecision{Path: path}
	if err := media.CheckLocal(path); err != nil {
		return d, err
	}
	file, err := os.Open(path)
	if err != nil {
		return d, err
	}
	defer file.Close()
	const limit = 4 << 20
	b, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return d, err
	}
	if len(b) > limit {
		d.Reason = "Preserve oversized manifest."
		return d, nil
	}
	if hashBytes(b) != expectedHash {
		return d, fmt.Errorf("manifest changed during validation")
	}
	changed, other := 0, 0
	renamed := false
	seen := map[string]bool{}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, ";") || strings.HasPrefix(trimmed, "#") {
			continue
		}
		nameStart, nameEnd, sumStart, sumEnd, parsed := md5EntrySpans(line)
		if !parsed {
			other++
			continue
		}
		source, valid := md5LocalPath(path, line[nameStart:nameEnd])
		key := renamePathKey(source)
		if !valid || seen[key] {
			other++
			continue
		}
		seen[key] = true
		sum := line[sumStart:sumEnd]
		c, err := lookup(source)
		if err != nil {
			return d, err
		}
		if (c.changes || c.renames) && strings.EqualFold(sum, c.md5) {
			changed++
			renamed = renamed || c.renames
		} else {
			other++
		}
	}
	switch {
	case changed > 0 && other == 0:
		d.Remove = true
		d.Reason = "Tagging changes the whole-file checksums of all listed FLACs."
		if renamed {
			d.Reason = "Tagging or renaming makes every listed FLAC entry obsolete."
		}
	case changed > 0:
		d.Reason = "Preserve mixed manifest containing affected and unaffected or unrecognized entries."
	default:
		d.Reason = "Preserve manifest. No matching checksum will become stale."
	}
	return d, nil
}

// approvedMD5 computes a whole-file checksum under the expected SHA-256 evidence.
func approvedMD5(path, expectedHash string) (string, error) {
	if err := media.CheckLocal(path); err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sum := md5.New()
	hash := sha256.New()
	if _, err = io.Copy(io.MultiWriter(sum, hash), f); err != nil {
		return "", err
	}
	if hex.EncodeToString(hash.Sum(nil)) != expectedHash {
		return "", fmt.Errorf("file changed during MD5 validation: %s", path)
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

func assessMD5(item Item) ([]manifestDecision, error) {
	tracks := make(map[string]catalog.Track, len(item.Tracks))
	for _, t := range item.Tracks {
		if !t.Skip {
			tracks[t.Path] = t
		}
	}
	cache := map[string]trackChecksum{}
	sourceHashes := make(map[string]string, len(item.Evidence))
	for _, ev := range item.Evidence {
		sourceHashes[ev.Path] = ev.SHA256
	}
	lookup := func(path string) (trackChecksum, error) {
		t, ok := tracks[path]
		if !ok {
			return trackChecksum{}, nil
		}
		if c, ok := cache[path]; ok {
			return c, nil
		}
		info, err := media.InspectMetadata(path)
		if err != nil {
			return trackChecksum{}, err
		}
		changed, err := media.MetadataWillChange(info, t.Tags, item.Artwork, item.Reviewed)
		if err != nil {
			return trackChecksum{}, err
		}
		c := trackChecksum{changes: changed, renames: item.ProposedFilename(t) != ""}
		if c.changes || c.renames {
			c.md5, err = approvedMD5(path, sourceHashes[path])
			if err != nil {
				return c, err
			}
		}
		cache[path] = c
		return c, nil
	}
	var results []manifestDecision
	for _, ev := range item.Evidence {
		if !strings.EqualFold(filepath.Ext(ev.Path), ".md5") {
			continue
		}
		d, err := classifyMD5(ev.Path, ev.SHA256, lookup)
		if err != nil {
			return nil, fmt.Errorf("check %s: %w", ev.Path, err)
		}
		results = append(results, d)
	}
	return results, nil
}

// planMD5 selects manifests against pre-tag evidence. A later source edit is
// rejected by the same full-recording validation used for audio replacements.
func planMD5(item Item) ([]string, error) {
	if !item.CleanupMD5 {
		return nil, nil
	}
	if !item.Reviewed {
		return nil, fmt.Errorf("MD5 cleanup requires an approved review")
	}
	decisions, err := assessMD5(item)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, d := range decisions {
		if d.Remove {
			paths = append(paths, d.Path)
		}
	}
	return paths, nil
}

func cleanupLine(root, path string) string {
	name, err := filepath.Rel(root, path)
	if err != nil {
		name = filepath.Base(path)
	}
	return "Removed " + filepath.ToSlash(name) + " after tagging changed the file checksums."
}

func renameCleanupLine(root, path string) string {
	name, err := filepath.Rel(root, path)
	if err != nil {
		name = filepath.Base(path)
	}
	return "Removed " + filepath.ToSlash(name) + " after tagging or renaming invalidated its entries."
}

func (e *Engine) removeMD5(job string, item *Item, paths []string, skipped map[string]string) error {
	for _, src := range paths {
		dest, err := e.destination(src)
		if err != nil {
			return err
		}
		var expected string
		for _, ev := range item.Evidence {
			if ev.Path == src {
				expected = ev.SHA256
				break
			}
		}
		if err = e.commitCompanion(job, item, src, dest, expected, nil, true); err != nil {
			return err
		}
		delete(skipped, dest)
		// Make partial work visible in History even if a later note or file fails.
		if _, err = e.store.db.Exec("UPDATE jobs SET summary=summary || ' ' || ? WHERE id=?", cleanupLine(item.Path, src), job); err != nil {
			return err
		}
	}
	return nil
}
