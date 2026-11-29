package app

import (
	"encoding/hex"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"track-tagger/internal/catalog"
	"track-tagger/internal/media"
)

var ffpLine = regexp.MustCompile(`(?i)^[ \t]*(.+?\.flac)(?:[ \t]*:[ \t]*|[ \t]+)([0-9a-f]{32})[ \t]*$`)

func planRenameFFP(item Item, manifest catalog.Evidence, outputs []renameOutput) ([]byte, error) {
	return renderRenameFFP(item, manifest, outputs, false)
}

// renderRenameFFP uses the embedded PCM checksum, which survives metadata edits.
func renderRenameFFP(item Item, manifest catalog.Evidence, outputs []renameOutput, strict bool) ([]byte, error) {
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
	if !utf8.Valid(data) {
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
		if catalog.CanTag(track.Path) {
			tracks[track.Path] = track
			trackPaths[renamePathKey(track.Path)]++
		}
	}

	lines := strings.Split(string(data), "\n")
	seen := make(map[string]bool, len(lines))
	for i, line := range lines {
		content := line
		if i == 0 {
			content = strings.TrimPrefix(content, "\uFEFF")
		}
		prefix := len(line) - len(content)
		content = strings.TrimSuffix(content, "\r")
		trimmed := strings.TrimSpace(content)
		if strings.ContainsAny(content, "\x00\r") {
			return nil, fmt.Errorf("invalid content on line %d", i+1)
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			continue
		}
		parts := ffpLine.FindStringSubmatchIndex(content)
		if parts == nil {
			return nil, fmt.Errorf("unrecognized fingerprint on line %d", i+1)
		}
		reference := content[parts[2]:parts[3]]
		relative := filepath.FromSlash(strings.ReplaceAll(reference, "\\", "/"))
		if !filepath.IsLocal(relative) || strings.ContainsAny(relative, ":\x00") ||
			strings.Contains("/"+filepath.ToSlash(relative)+"/", "/../") {
			return nil, fmt.Errorf("unsafe filename on line %d", i+1)
		}
		path := filepath.Join(filepath.Dir(manifest.Path), relative)
		track, exists := tracks[path]
		key := renamePathKey(path)
		literal := filepath.Join(filepath.Dir(manifest.Path), filepath.FromSlash(reference))
		if _, alternative := tracks[literal]; literal != path && alternative {
			return nil, fmt.Errorf("ambiguous path separator on line %d: %s", i+1, reference)
		}
		if !exists || seen[key] || trackPaths[key] != 1 {
			return nil, fmt.Errorf("unmatched or duplicate FLAC filename on line %d: %s", i+1, reference)
		}
		if parts[2] > 0 {
			indented := filepath.Join(filepath.Dir(manifest.Path), filepath.FromSlash(strings.ReplaceAll(content[:parts[3]], "\\", "/")))
			if _, exists := tracks[indented]; exists {
				return nil, fmt.Errorf("ambiguous leading whitespace on line %d: %s", i+1, reference)
			}
		}
		seen[key] = true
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
		if strings.Trim(sum, "0") == "" || !strings.EqualFold(sum, content[parts[4]:parts[5]]) {
			return nil, fmt.Errorf("PCM checksum is unavailable or does not match %s", reference)
		}
		basename, mapped := targets[path]
		if !mapped {
			if outputs != nil {
				return nil, fmt.Errorf("missing rename output for %s", reference)
			}
			basename = item.ProposedFilename(track)
		}
		if basename == "" || basename == filepath.Base(path) {
			continue
		}
		base := parts[2] + strings.LastIndexAny(reference, "/\\") + 1
		lines[i] = line[:prefix+base] + basename + line[prefix+parts[3]:]
	}
	if len(seen) == 0 {
		return nil, fmt.Errorf("no FLAC fingerprints found")
	}
	return []byte(strings.Join(lines, "\n")), nil
}
