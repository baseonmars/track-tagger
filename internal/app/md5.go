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
	Path       string
	Remove     bool
	Stale      bool
	Reason     string
	References []manifestReference
}

type manifestReference struct {
	path, sum string
	stale     bool
}

type trackChecksum struct {
	md5     string
	changes bool
	renames bool
}

// classifyMD5 evaluates complete whole-file manifests. Paths in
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
	renamed, stale := false, false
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
		if c.md5 == "" {
			other++
			continue
		}
		affected := c.changes || c.renames
		mismatch := !strings.EqualFold(sum, c.md5)
		if affected {
			changed++
			renamed = renamed || c.renames
		}
		d.References = append(d.References, manifestReference{path: source, sum: sum, stale: mismatch})
		stale = stale || mismatch
		if !affected && !mismatch {
			other++
		}
	}
	switch {
	case changed > 0 && other == 0:
		d.Remove = true
		d.Stale = stale
		d.Reason = "Tagging changes the whole-file checksums of all listed FLACs."
		if stale {
			d.Reason = "The manifest already contains a mismatched checksum. Every listed FLAC entry is already stale or will become obsolete."
		} else if renamed {
			d.Reason = "Tagging or renaming makes every listed FLAC entry obsolete."
		}
	case changed > 0:
		d.Reason = "Preserve mixed manifest containing affected and unaffected or unrecognized entries."
	default:
		d.Reason = "Preserve manifest. No listed FLAC will change."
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
	aliases := make(map[string]int, len(item.Evidence))
	for _, ev := range item.Evidence {
		sourceHashes[ev.Path] = ev.SHA256
		aliases[renamePathKey(ev.Path)]++
	}
	lookup := func(path string) (trackChecksum, error) {
		t, ok := tracks[path]
		if !ok || aliases[renamePathKey(path)] != 1 || !strings.EqualFold(filepath.Ext(path), ".flac") {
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
		c.md5, err = approvedMD5(path, sourceHashes[path])
		if err != nil {
			return c, err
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
func (e *Engine) planMD5(item Item) ([]manifestDecision, error) {
	if !item.CleanupMD5 {
		return nil, nil
	}
	if !item.Reviewed {
		return nil, fmt.Errorf("MD5 cleanup requires an approved review")
	}
	decisions, err := e.assessMD5(item)
	if err != nil {
		return nil, err
	}
	var removals []manifestDecision
	for _, d := range decisions {
		if d.Remove {
			removals = append(removals, d)
		}
	}
	return removals, nil
}

func (e *Engine) assessMD5(item Item) ([]manifestDecision, error) {
	decisions, err := assessMD5(item)
	if err != nil || e.Mode != Copy || e.store == nil {
		return decisions, err
	}
	for i := range decisions {
		d := &decisions[i]
		if !d.Remove || !d.Stale {
			continue
		}
		matches, err := e.staleMD5MatchesCopy(*d)
		if err != nil {
			return nil, err
		}
		if matches {
			d.Remove = false
			d.Reason = "Preserve manifest. A checksum that differs from the source still matches a destination FLAC."
		}
	}
	return decisions, nil
}

// The source proposal alone cannot prove that a previously tagged copy with a
// matching digest will change. Keep the destination manifest in that case.
func (e *Engine) staleMD5MatchesCopy(d manifestDecision) (bool, error) {
	target, err := e.destination(d.Path)
	if err != nil {
		return false, err
	}
	if hash, err := e.targetAllowed(target); err != nil || hash == "" {
		return false, err
	}
	for _, ref := range d.References {
		if !ref.stale {
			continue
		}
		target, err := e.destination(ref.path)
		if err != nil {
			return false, err
		}
		hash, err := e.targetAllowed(target)
		if err != nil {
			return false, err
		}
		if hash == "" {
			continue
		}
		sum, err := approvedMD5(target, hash)
		if err != nil {
			return false, err
		}
		if strings.EqualFold(sum, ref.sum) {
			return true, nil
		}
	}
	return false, nil
}

func md5RemovalPaths(removals []manifestDecision) []string {
	paths := make([]string, 0, len(removals))
	for _, removal := range removals {
		paths = append(paths, removal.Path)
	}
	return paths
}

func (d manifestDecision) cleanupLine(root string, renameBatch bool) string {
	name, err := filepath.Rel(root, d.Path)
	if err != nil {
		name = filepath.Base(d.Path)
	}
	reason := "after tagging changed the file checksums."
	if d.Stale {
		reason = "because it already contained a mismatched file checksum."
	} else if renameBatch {
		reason = "after tagging or renaming invalidated its entries."
	}
	return "Removed " + filepath.ToSlash(name) + " " + reason
}

func (e *Engine) removeMD5(job string, item *Item, removals []manifestDecision, skipped map[string]string) error {
	undoInputs := make(map[string]string)
	for _, removal := range removals {
		for _, ref := range removal.References {
			target, err := e.destination(ref.path)
			if err != nil {
				return err
			}
			if hash := skipped[target]; hash != "" {
				undoInputs[target] = hash
			}
		}
	}
	if err := saveManifestUndoInputs(e.store.db, job, undoInputs); err != nil {
		return err
	}
	for _, removal := range removals {
		src := removal.Path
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
		if _, err = e.store.db.Exec("UPDATE jobs SET summary=summary || ' ' || ? WHERE id=?", removal.cleanupLine(item.Path, false), job); err != nil {
			return err
		}
	}
	return nil
}
