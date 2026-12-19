package app

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"track-tagger/internal/catalog"
	"track-tagger/internal/media"
)

func (e *Engine) automaticTagMD5(item Item, removals []string) (map[string]*renameMD5, error) {
	if !item.AutomaticChecksums {
		return nil, nil
	}
	var paths []string
	for _, path := range md5ManifestPaths(item) {
		if !slices.Contains(removals, path) {
			paths = append(paths, path)
		}
	}
	if len(paths) == 0 {
		return nil, nil
	}
	if len(removals) == 0 {
		changed, err := e.tagMD5InputsChange(item)
		if err != nil || !changed {
			return nil, err
		}
	}
	plans := make(map[string]*renameMD5, len(paths))
	for _, path := range paths {
		plan, err := planRenameMD5(item, path)
		if err != nil {
			return nil, fmt.Errorf("cannot update checksum manifest %s: %w", filepath.Base(path), err)
		}
		plans[path] = plan
	}
	return plans, nil
}

func (e *Engine) tagMD5InputsChange(item Item) (bool, error) {
	if plan := item.FFP; plan != nil && plan.Action != "" && (plan.Original != "" || len(plan.Remove) != 0) {
		return true, nil
	}
	if item.NotesSignatureEnabled && item.AddNotesSignature {
		note := e.planNotesEdit(item, notesTarget(item), notesSignature)
		if note.replacement != nil {
			return true, nil
		}
	}
	for _, t := range item.Tracks {
		if t.Skip {
			continue
		}
		info, err := media.InspectMetadata(t.Path)
		if err != nil {
			return false, err
		}
		changed, err := media.MetadataWillChange(info, t.Tags, item.Artwork, item.Reviewed, item.tagRemovals(t)...)
		if changed || err != nil {
			return changed, err
		}
	}
	if item.RenameFiles && !renameWouldChange(item) {
		updates, err := e.planReportUpdates(item, nil, false)
		if err != nil || len(updates) > 0 {
			return len(updates) > 0, err
		}
	}
	if e.Mode == Copy {
		return e.copyHasPriorChecksumInputs(item)
	}
	return false, nil
}

// An existing destination can contain different bytes even if the source tags
// already match. Validate the manifest before using the existing copy.
func (e *Engine) copyHasPriorChecksumInputs(item Item) (bool, error) {
	for _, ev := range item.Evidence {
		target, err := e.destination(ev.Path)
		if err != nil {
			return false, err
		}
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			return err == nil, err
		}
		if e.store != nil && catalog.CanTag(ev.Path) {
			prior, err := e.store.copyTarget(e.completionKey(item.ID), ev.Path, target)
			if prior != "" || err != nil {
				return prior != "", err
			}
		}
	}
	return false, nil
}

// A report repair can change a retained MD5 even when every audio name is current.
func planReportMD5(item Item, path string, reports map[string][]byte) (*renameMD5, error) {
	manifest, err := planRenameMD5(item, path)
	if err != nil {
		return nil, err
	}
	for _, entry := range manifest.entries {
		if reports[entry.source] == nil {
			continue
		}
		if !item.AutomaticChecksums && !(item.Reviewed && item.CleanupMD5) {
			return nil, fmt.Errorf("select Clean up whole-file MD5 manifests to update %s with the report changes", filepath.Base(path))
		}
		return manifest, nil
	}
	return nil, nil
}

type renameMD5 struct {
	path    string
	data    string
	entries []renameMD5Entry
}

type renameMD5Entry struct {
	source, sourceHash string
	sourceDigest       string
	nameStart, nameEnd int
	sumStart, sumEnd   int
}

// planRenameMD5 validates the whole manifest against current source evidence.
// Only paths present in that evidence may be opened.
func planRenameMD5(item Item, path string) (*renameMD5, error) {
	if err := safePath(item.Path, path); err != nil {
		return nil, err
	}
	sources := make(map[string]string, len(item.Evidence))
	aliases := make(map[string]int, len(item.Evidence))
	for _, ev := range item.Evidence {
		sources[ev.Path] = ev.SHA256
		aliases[renamePathKey(ev.Path)]++
	}
	data, _, err := readCompanion(path)
	if err != nil {
		return nil, err
	}
	if sources[path] == "" || hashBytes(data) != sources[path] {
		return nil, fmt.Errorf("manifest changed during validation: %s", path)
	}
	m := &renameMD5{path: path, data: string(data)}
	seen := make(map[string]bool)
	var fingerprints map[string][16]byte
	offset := 0
	for i, raw := range strings.Split(m.data, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		n := offset
		offset += len(raw) + 1
		if trimmed := strings.TrimSpace(line); trimmed == "" || strings.HasPrefix(trimmed, ";") || strings.HasPrefix(trimmed, "#") {
			continue
		}
		nameStart, nameEnd, sumStart, sumEnd, parsed := md5EntrySpans(line)
		if !parsed {
			return nil, fmt.Errorf("%s line %d has an unrecognized MD5 entry", filepath.Base(path), i+1)
		}
		name := line[nameStart:nameEnd]
		source, valid := md5LocalPath(path, name)
		key := renamePathKey(source)
		if !valid || sources[source] == "" || aliases[key] != 1 || seen[key] || strings.EqualFold(filepath.Ext(source), ".md5") {
			return nil, fmt.Errorf("%s line %d has an unsupported, unresolved, or duplicate path %q", filepath.Base(path), i+1, name)
		}
		if item.FFP != nil && item.FFP.Remove[source] != "" {
			return nil, fmt.Errorf("%s line %d references %s, which the fingerprint rebuild would remove", filepath.Base(path), i+1, name)
		}
		seen[key] = true
		if err := safePath(item.Path, source); err != nil {
			return nil, err
		}
		sum, err := approvedMD5(source, sources[source])
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(sum, line[sumStart:sumEnd]) {
			if !item.AutomaticChecksums {
				return nil, fmt.Errorf("%s line %d has an incorrect checksum for %s", filepath.Base(path), i+1, name)
			}
			if err := verifyStaleFLAC(item, source, sources[source], &fingerprints); err != nil {
				return nil, fmt.Errorf("%s line %d has an incorrect checksum for %s: %w", filepath.Base(path), i+1, name, err)
			}
		}
		m.entries = append(m.entries, renameMD5Entry{
			source: source, sourceHash: sources[source], sourceDigest: sum,
			nameStart: n + nameStart, nameEnd: n + nameEnd,
			sumStart: n + sumStart, sumEnd: n + sumEnd,
		})
	}
	if len(m.entries) == 0 && item.AutomaticChecksums {
		return nil, fmt.Errorf("%s has no MD5 entries", filepath.Base(path))
	}
	return m, nil
}

// checkRenamedPaths checks the rewritten references before output digests exist.
func (m *renameMD5) checkRenamedPaths(item Item) error {
	tracks := make(map[string]catalog.Track, len(item.Tracks))
	for _, t := range item.Tracks {
		tracks[t.Path] = t
	}
	outputs := []renameOutput{{Source: m.path, Target: m.path}}
	for _, entry := range m.entries {
		if track, ok := tracks[entry.source]; ok {
			outputs = append(outputs, renameOutput{Source: entry.source, Target: item.renameDestination(entry.source, track), Before: entry.sourceHash})
		}
	}
	_, err := m.replacement(outputs)
	return err
}

func md5EntrySpans(line string) (nameStart, nameEnd, sumStart, sumEnd int, ok bool) {
	if m := gnuMD5.FindStringSubmatchIndex(line); m != nil {
		return m[4], m[5], m[2], m[3], true
	}
	if m := bsdMD5.FindStringSubmatchIndex(line); m != nil {
		return m[2], m[3], m[4], m[5], true
	}
	return 0, 0, 0, 0, false
}

func md5LocalPath(manifest, name string) (string, bool) {
	// Backslashes and colons have distinct meanings on supported platforms.
	if strings.ContainsAny(name, "\\:\x00\r\n") || strings.Contains("/"+name+"/", "/../") {
		return "", false
	}
	local := filepath.FromSlash(name)
	if !filepath.IsLocal(local) {
		return "", false
	}
	return filepath.Join(filepath.Dir(manifest), local), true
}

func (m *renameMD5) replacement(outputs []renameOutput) ([]byte, error) {
	bySource := make(map[string]renameOutput, len(outputs))
	for _, o := range outputs {
		bySource[o.Source] = o
	}
	manifest := bySource[m.path]
	if manifest.Target == "" {
		return nil, fmt.Errorf("missing staged output for %s", m.path)
	}
	var result strings.Builder
	prev := 0
	seen := make(map[string]bool, len(m.entries))
	for _, entry := range m.entries {
		name := m.data[entry.nameStart:entry.nameEnd]
		sum := m.data[entry.sumStart:entry.sumEnd]
		o, staged := bySource[entry.source]
		path, want := entry.source, entry.sourceHash
		if staged {
			if o.Remove {
				return nil, fmt.Errorf("%s references a removed file: %s", m.path, entry.source)
			}
			path, want = o.Stage, o.After
			if path == "" {
				path, want = o.Prior, o.Before
			}
			if current, _ := md5LocalPath(manifest.Target, name); current != o.Target {
				prefix := name[:strings.LastIndexByte(name, '/')+1]
				name = prefix + filepath.Base(o.Target)
			}
		} else if manifest.Target != m.path {
			return nil, fmt.Errorf("%s references a file absent from the staged copy: %s", m.path, entry.source)
		}
		next, valid := md5LocalPath(manifest.Target, name)
		if want == "" || !valid || seen[renamePathKey(next)] || (staged && next != o.Target) {
			return nil, fmt.Errorf("%s cannot represent the output for %s unambiguously", m.path, entry.source)
		}
		seen[renamePathKey(next)] = true
		digest := entry.sourceDigest
		if want != entry.sourceHash {
			var err error
			digest, err = approvedMD5(path, want)
			if err != nil {
				return nil, err
			}
		}
		if !strings.EqualFold(digest, sum) {
			if sum == strings.ToUpper(sum) {
				digest = strings.ToUpper(digest)
			}
			sum = digest
		}
		end := max(entry.nameEnd, entry.sumEnd)
		size := end - prev + len(name) - (entry.nameEnd - entry.nameStart)
		if result.Len()+size > maxCompanionBytes {
			return nil, errManifestTooLarge
		}
		if entry.sumStart < entry.nameStart {
			result.WriteString(m.data[prev:entry.sumStart])
			result.WriteString(sum)
			result.WriteString(m.data[entry.sumEnd:entry.nameStart])
			result.WriteString(name)
			prev = entry.nameEnd
		} else {
			result.WriteString(m.data[prev:entry.nameStart])
			result.WriteString(name)
			result.WriteString(m.data[entry.nameEnd:entry.sumStart])
			result.WriteString(sum)
			prev = entry.sumEnd
		}
	}
	if result.Len()+len(m.data)-prev > maxCompanionBytes {
		return nil, errManifestTooLarge
	}
	result.WriteString(m.data[prev:])
	return []byte(result.String()), nil
}
