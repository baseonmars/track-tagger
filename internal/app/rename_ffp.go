package app

import (
	"encoding/hex"
	"fmt"
	"iter"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"

	"track-tagger/internal/catalog"
	"track-tagger/internal/media"
)

var ffpLine = regexp.MustCompile(`(?i)^[ \t]*(.+?\.flac)(?:[ \t]*:[ \t]*|[ \t]+)([0-9a-f]{32})[ \t]*$`)

func planRenameFFP(item Item, manifest catalog.Evidence, outputs []renameOutput) ([]byte, error) {
	return renderRenameFFP(item, manifest, outputs, false)
}

// renderRenameFFP uses the embedded PCM checksum, which survives metadata edits.
func renderRenameFFP(item Item, manifest catalog.Evidence, outputs []renameOutput, strict bool) ([]byte, error) {
	return readRenameFFP(item, manifest, outputs, strict, nil)
}

func readRenameFFP(item Item, manifest catalog.Evidence, outputs []renameOutput, strict bool, fingerprints map[string][16]byte) ([]byte, error) {
	data, err := readFFPEvidence(item, manifest)
	if err != nil {
		return nil, err
	}
	return rewriteFFPLines(item, manifest.Path, data, outputs, nil, strict, false, fingerprints)
}

func readFFPEvidence(item Item, manifest catalog.Evidence) ([]byte, error) {
	if err := safePath(item.Path, manifest.Path); err != nil {
		return nil, err
	}
	data, _, err := readCompanion(manifest.Path)
	if err != nil {
		return nil, err
	}
	if hashBytes(data) != manifest.SHA256 {
		return nil, fmt.Errorf("manifest changed during validation")
	}
	return data, nil
}

func embeddedFFPCompanion(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".txt", ".nfo":
		return true
	}
	return false
}

func readEmbeddedFFP(item Item, ev catalog.Evidence) ([]byte, error) {
	if err := safePath(item.Path, ev.Path); err != nil {
		return nil, err
	}
	data, _, err := readCompanion(ev.Path)
	if err != nil {
		return nil, err
	}
	if hashBytes(data) != ev.SHA256 {
		return nil, fmt.Errorf("notes changed during validation")
	}
	return data, nil
}

func renderRenameEmbeddedFFP(item Item, ev catalog.Evidence, outputs []renameOutput, strict bool) ([]byte, error) {
	data, err := readEmbeddedFFP(item, ev)
	if err != nil {
		return nil, err
	}
	return rewriteFFPLines(item, ev.Path, data, outputs, nil, strict, true, nil)
}

func rewriteFFPLines(item Item, manifestPath string, data []byte, outputs []renameOutput, aliases map[string]string, strict, embedded bool, fingerprints map[string][16]byte) ([]byte, error) {
	return rewriteFFPLinesWithPolicy(item, manifestPath, data, outputs, aliases, strict, embedded, false, fingerprints)
}

func rewriteFFPLinesWithPolicy(item Item, manifestPath string, data []byte, outputs []renameOutput, aliases map[string]string, strict, embedded, managed bool, fingerprints map[string][16]byte) ([]byte, error) {
	legacyEncoding := !utf8.Valid(data)
	if legacyEncoding && !embedded {
		return nil, fmt.Errorf("unsupported filename encoding")
	}
	targets := make(map[string]string, len(outputs))
	sourceHashes := make(map[string]string, len(item.Evidence))
	for _, output := range outputs {
		targets[output.Source] = filepath.Base(output.Target)
	}
	for _, ev := range item.Evidence {
		sourceHashes[ev.Path] = ev.SHA256
	}
	tracks := make(map[string]catalog.Track, len(item.Tracks))
	trackPaths := make(map[string]int, len(item.Tracks))
	for _, track := range item.Tracks {
		if catalog.CanTag(track.Path) && (!managed || !track.Skip) {
			reference := track.Path
			if alias := aliases[track.Path]; alias != "" {
				reference = alias
			}
			tracks[reference] = track
			trackPaths[renamePathKey(reference)]++
		}
	}

	type replacement struct {
		start, end int
		name       string
	}
	var replacements []replacement
	text := string(data)
	size := len(text)
	seen := make(map[string]bool, len(tracks))
	i := 0
	inFingerprintSection, sectionHasEntries := false, false
	for start, line := range ffpLines(text, embedded) {
		i++
		content := line
		if i == 1 {
			content = strings.TrimPrefix(content, "\uFEFF")
		}
		prefix := len(line) - len(content)
		content = strings.TrimSuffix(content, "\r")
		trimmed := strings.TrimSpace(content)
		if embedded {
			heading := strings.TrimSuffix(strings.ToLower(trimmed), ":")
			if heading == "flac fingerprints" {
				inFingerprintSection, sectionHasEntries = true, false
				continue
			}
			if (trimmed == "" && sectionHasEntries) || (strings.HasSuffix(trimmed, ":") && !strings.Contains(heading, ".flac")) {
				inFingerprintSection = false
			}
		}
		if !embedded && strings.ContainsAny(content, "\x00\r") {
			return nil, fmt.Errorf("invalid content on line %d", i)
		}
		comment := strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";")
		if trimmed == "" || (comment && !embedded) {
			continue
		}
		parts := ffpLine.FindStringSubmatchIndex(content)
		if parts == nil {
			if comment || embedded && !embeddedFingerprint.MatchString(content) && !(inFingerprintSection && strings.Contains(strings.ToLower(content), ".flac")) {
				continue
			}
			return nil, fmt.Errorf("unrecognized fingerprint on line %d", i)
		}
		rawReference := content[parts[2]:parts[3]]
		reference, err := decodeFFPReference(rawReference, legacyEncoding)
		if err != nil {
			return nil, fmt.Errorf("unsupported filename encoding on line %d: %w", i, err)
		}
		path, local := ffpReferencePath(item.Path, manifestPath, reference, managed)
		track, exists := tracks[path]
		if comment && !exists {
			continue
		}
		sectionHasEntries = inFingerprintSection
		if !local {
			return nil, fmt.Errorf("unsafe filename on line %d", i)
		}
		key := renamePathKey(path)
		literal := filepath.Join(filepath.Dir(manifestPath), filepath.FromSlash(reference))
		if _, alternative := tracks[literal]; literal != path && alternative {
			return nil, fmt.Errorf("ambiguous path separator on line %d: %s", i, reference)
		}
		if !exists || seen[key] || trackPaths[key] != 1 {
			return nil, fmt.Errorf("unmatched or duplicate FLAC filename on line %d: %s", i, reference)
		}
		if parts[2] > 0 {
			indented := filepath.Join(filepath.Dir(manifestPath), filepath.FromSlash(strings.ReplaceAll(content[:parts[2]]+reference, "\\", "/")))
			if _, exists := tracks[indented]; exists {
				return nil, fmt.Errorf("ambiguous leading whitespace on line %d: %s", i, reference)
			}
		}
		seen[key] = true
		priorBase := filepath.Base(path)
		path = track.Path
		if err := safePath(item.Path, path); err != nil {
			return nil, err
		}
		inspect := media.InspectMetadata
		if strict {
			inspect = media.Inspect
		}
		info, err := inspect(path)
		if err != nil {
			return nil, fmt.Errorf("read PCM checksum for %s: %w", reference, err)
		}
		if strict && info.FileHash != sourceHashes[path] {
			return nil, fmt.Errorf("FLAC changed while checking fingerprint for %s", reference)
		}
		// InspectMetadata validates the FLAC header and first STREAMINFO block.
		sum := hex.EncodeToString(info.Metadata[26:42])
		old := content[parts[4]:parts[5]]
		absent := strings.Trim(sum, "0") == ""
		if (!managed && absent) || (!absent && !strings.EqualFold(sum, old)) || strings.Trim(old, "0") == "" {
			return nil, fmt.Errorf("PCM checksum is unavailable or does not match %s", reference)
		}
		if managed {
			if err := info.CheckPCMVerificationHeader(); err != nil {
				return nil, ffpVerificationHeaderError{fmt.Errorf("verify FLAC audio for %s: %w", reference, err)}
			}
		}
		digest, err := hex.DecodeString(old)
		if err != nil {
			return nil, fmt.Errorf("invalid PCM checksum for %s: %w", reference, err)
		}
		if managed && absent && strict {
			// A populated header lets preview classify ordinary manifests
			// without decoding. With no header checksum, compare the decoded
			// PCM with the independent manifest before calling it current.
			proof := pcmProof{fileSHA256: sourceHashes[path], pcmMD5: [16]byte(digest)}
			if err := item.pcmProofs.verify(path, proof); err != nil {
				return nil, fmt.Errorf("verify PCM checksum for %s: %w", reference, err)
			}
		}
		if fingerprints != nil {
			fingerprints[path] = [16]byte(digest)
		}
		basename, mapped := targets[path]
		if !mapped {
			if outputs != nil {
				return nil, fmt.Errorf("missing rename output for %s", reference)
			}
			basename = item.ProposedFilename(track)
		}
		if basename == "" || basename == priorBase {
			continue
		}
		if legacyEncoding {
			basename, err = charmap.Windows1252.NewEncoder().String(basename)
			if err != nil {
				return nil, fmt.Errorf("updated filename cannot be represented in Windows-1252 on line %d", i)
			}
		}
		base := parts[2] + strings.LastIndexAny(rawReference, "/\\") + 1
		size += len(basename) - (parts[3] - base)
		replacements = append(replacements, replacement{start + prefix + base, start + prefix + parts[3], basename})
	}
	if len(seen) == 0 && !managed {
		if embedded {
			return nil, nil
		}
		return nil, fmt.Errorf("no FLAC fingerprints found")
	}
	if size > maxCompanionBytes {
		return nil, errManifestTooLarge
	}
	if len(replacements) == 0 {
		return data, nil
	}
	result := make([]byte, 0, size)
	prev := 0
	for _, change := range replacements {
		result = append(result, data[prev:change.start]...)
		result = append(result, change.name...)
		prev = change.end
	}
	return append(result, data[prev:]...), nil
}

// A managed FFP in a set folder can name another set within the recording.
func ffpReferencePath(recording, manifest, reference string, managed bool) (string, bool) {
	name := strings.ReplaceAll(reference, "\\", "/")
	relative := filepath.FromSlash(name)
	path := filepath.Join(filepath.Dir(manifest), relative)
	local := filepath.IsLocal(relative) && !strings.Contains("/"+name+"/", "/../")
	if managed && !local {
		tail := name
		for strings.HasPrefix(tail, "../") {
			tail = strings.TrimPrefix(tail, "../")
		}
		local = tail != name && filepath.IsLocal(filepath.FromSlash(tail)) &&
			!strings.Contains("/"+tail+"/", "/../") && inside(recording, path)
	}
	return path, local && !strings.ContainsAny(reference, ":\x00\r\n")
}

// embeddedFFPOutput uses the owned copy when it still derives from this
// source, so changing filenames preserves additions already made to the notes.
func (e *Engine) embeddedFFPOutput(item Item, ev catalog.Evidence, outputs []renameOutput, strict bool) (replacement []byte, beforeHash string, err error) {
	if e.Mode != Copy || e.store == nil || outputs == nil {
		replacement, err = renderRenameEmbeddedFFP(item, ev, outputs, strict)
		return replacement, ev.SHA256, err
	}
	target, err := e.destination(ev.Path)
	if err != nil {
		return nil, "", err
	}
	hash, err := e.targetAllowed(target)
	if err != nil {
		return nil, "", err
	}
	if hash == "" || hash == ev.SHA256 {
		replacement, err = renderRenameEmbeddedFFP(item, ev, outputs, strict)
		return replacement, ev.SHA256, err
	}
	original, err := readEmbeddedFFP(item, ev)
	if err != nil {
		return nil, "", err
	}
	prior, _, err := readCompanion(target)
	if err != nil {
		return nil, "", err
	}
	if hashBytes(prior) != hash {
		return nil, "", fmt.Errorf("destination notes changed during validation")
	}
	current, err := e.store.companionOutput(target, ev.SHA256, hash)
	if err != nil {
		return nil, "", err
	}
	if current {
		aliases := make(map[string]string, len(outputs))
		for _, output := range outputs {
			if output.Prior != "" {
				aliases[output.Source] = filepath.Join(filepath.Dir(output.Source), filepath.Base(output.Prior))
			}
		}
		replacement, err = rewriteFFPLines(item, ev.Path, prior, outputs, aliases, strict, true, nil)
		return replacement, hash, err
	}
	replacement, err = rewriteFFPLines(item, ev.Path, original, outputs, nil, strict, true, nil)
	if err == nil && replacement == nil && hasEmbeddedFingerprint(prior) {
		// A new source revision removed the fingerprints. Updating the owned
		// copy still requires approval to retire its previous references.
		replacement = original
	}
	return replacement, hash, err
}

func ffpLines(text string, embedded bool) iter.Seq2[int, string] {
	return func(yield func(int, string) bool) {
		if !embedded {
			start := 0
			for line := range strings.SplitSeq(text, "\n") {
				if !yield(start, line) {
					return
				}
				start += len(line) + 1
			}
			return
		}
		for start := 0; start < len(text); {
			end := strings.IndexAny(text[start:], "\r\n")
			if end == -1 {
				yield(start, text[start:])
				return
			}
			end += start
			if !yield(start, text[start:end]) {
				return
			}
			start = end + 1
			if text[end] == '\r' && start < len(text) && text[start] == '\n' {
				start++
			}
		}
	}
}

func hasEmbeddedFingerprint(data []byte) bool {
	for _, line := range ffpLines(string(data), true) {
		if embeddedFingerprint.MatchString(line) {
			return true
		}
	}
	return false
}

func decodeFFPReference(reference string, legacyEncoding bool) (string, error) {
	if legacyEncoding {
		return charmap.Windows1252.NewDecoder().String(reference)
	}
	return reference, nil
}
