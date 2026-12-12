package app

import (
	"bytes"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"

	"track-tagger/internal/catalog"
	"track-tagger/internal/localpath"
)

const shntoolHeader = "length expanded size cdr wave problems fmt ratio filename"

// CD-quality reports count frames, while other formats can show milliseconds.
// Only the final column is editable. Preserve the measured values verbatim.
var shntoolRow = regexp.MustCompile(`(?i)^[ \t]*[0-9]+:[0-5][0-9]\.[0-9]{2,3}[ \t]+[0-9]+[ \t]+B[ \t]+[^ \t]+[ \t]+[^ \t]+[ \t]+[^ \t]+[ \t]+flac[ \t]+[0-9]+\.[0-9]+[ \t]+(.+\.flac)[ \t]*$`)
var shntoolTotal = regexp.MustCompile(`(?i)^[ \t]*[0-9]+:[0-5][0-9]\.[0-9]{2,3}[ \t]+[0-9]+[ \t]+B[ \t]+[0-9]+\.[0-9]+[ \t]+\(([0-9]+) files?\)[ \t]*$`)

func matchShntoolLine(line string) bool {
	return shntoolRow.MatchString(strings.TrimSuffix(line, "\r"))
}

func isShntoolHeader(line string) bool {
	return strings.EqualFold(strings.Join(strings.Fields(strings.TrimPrefix(line, "\uFEFF")), " "), shntoolHeader)
}

func hasShntoolReport(data []byte) bool {
	for _, line := range ffpLines(string(data), true) {
		if isShntoolHeader(line) {
			return true
		}
	}
	return false
}

// A Copy can contain the previous output name. Resolve aliases within the
// original directory because Copy mirrors the recording's layout.
func matchReportTrack(item Item, outputs []renameOutput, reportPath, reference string) (catalog.Track, error) {
	path, local := localpath.FFPReference(item.Path, reportPath, reference, true)
	if !local || !localpath.Inside(item.Path, path) || !catalog.CanTag(path) {
		return catalog.Track{}, fmt.Errorf("unsafe report filename %q", reference)
	}
	base := renamePathKey(filepath.Base(path))
	aliases := make(map[string]bool)
	for _, output := range outputs {
		if base == renamePathKey(filepath.Base(output.Prior)) || base == renamePathKey(filepath.Base(output.Target)) {
			aliases[output.Source] = true
		}
	}
	var exact, numbered []catalog.Track
	for _, track := range item.Tracks {
		if !catalog.CanTag(track.Path) || filepath.Dir(track.Path) != filepath.Dir(path) {
			continue
		}
		if aliases[track.Path] || base == renamePathKey(filepath.Base(track.Path)) ||
			outputs == nil && base == renamePathKey(item.ProposedFilename(track)) {
			exact = append(exact, track)
		}
		if track.Number > 0 && track.Disc > 0 && (catalog.MatchesFileNumber(path, track.Disc, track.Number) ||
			item.ContinuousSetNumbering && catalog.MatchesContinuousSetFileNumber(path, track.Number)) {
			numbered = append(numbered, track)
		}
	}
	if len(exact) == 1 {
		return exact[0], nil
	}
	if len(exact) == 0 && len(numbered) == 1 {
		return numbered[0], nil
	}
	return catalog.Track{}, fmt.Errorf("unmatched or ambiguous report filename %q", reference)
}

func reportTargetName(item Item, outputs []renameOutput, track catalog.Track) string {
	if outputs == nil {
		if name := item.ProposedFilename(track); name != "" {
			return name
		}
		return filepath.Base(track.Path)
	}
	for _, output := range outputs {
		if output.Source == track.Path && output.Target != "" {
			return filepath.Base(output.Target)
		}
	}
	return ""
}

func rewriteShntoolReport(data []byte, path string, item Item, outputs []renameOutput) ([]byte, error) {
	if !hasShntoolReport(data) {
		return nil, nil
	}
	legacy := !utf8.Valid(data)
	seen := make(map[string]bool)
	var result bytes.Buffer
	cursor := 0
	inTable, found := false, false
	for offset, line := range ffpLines(string(data), true) {
		if isShntoolHeader(line) {
			if found {
				return nil, fmt.Errorf("multiple shntool tables in %s", filepath.Base(path))
			}
			found, inTable = true, true
			continue
		}
		if !inTable {
			continue
		}
		if total := shntoolTotal.FindStringSubmatch(line); total != nil {
			count, err := strconv.Atoi(total[1])
			if err != nil || count != len(seen) {
				return nil, fmt.Errorf("shntool total lists %s files but found %d rows", total[1], len(seen))
			}
			inTable = false
			continue
		}
		if strings.TrimSpace(line) == "" {
			inTable = len(seen) == 0
			continue
		}
		parts := shntoolRow.FindStringSubmatchIndex(line)
		if parts == nil {
			return nil, fmt.Errorf("unrecognized shntool row in %s after %d files", filepath.Base(path), len(seen))
		}
		raw := line[parts[2]:parts[3]]
		reference, err := decodeFFPReference(raw, legacy)
		if err != nil {
			return nil, err
		}
		track, err := matchReportTrack(item, outputs, path, reference)
		if err != nil {
			return nil, err
		}
		if seen[track.Path] {
			return nil, fmt.Errorf("duplicate shntool row for %s", reference)
		}
		seen[track.Path] = true
		name := reportTargetName(item, outputs, track)
		if name == "" || strings.ContainsAny(name, "\x00\r\n/\\") {
			return nil, fmt.Errorf("missing or invalid output for %s", reference)
		}
		if legacy {
			name, err = charmap.Windows1252.NewEncoder().String(name)
			if err != nil {
				return nil, fmt.Errorf("shntool filename cannot be represented in Windows-1252")
			}
		}
		start := offset + parts[2] + strings.LastIndexAny(raw, "/\\") + 1
		result.Write(data[cursor:start])
		result.WriteString(name)
		cursor = offset + parts[3]
		if result.Len() > maxCompanionBytes {
			return nil, errManifestTooLarge
		}
	}
	if len(seen) == 0 || len(seen) != len(item.Tracks) {
		return nil, fmt.Errorf("shntool report has %d files for %d tracks", len(seen), len(item.Tracks))
	}
	result.Write(data[cursor:])
	if result.Len() > maxCompanionBytes {
		return nil, errManifestTooLarge
	}
	return result.Bytes(), nil
}

// syncEmbeddedReports receives notes whose embedded fingerprints have already
// been verified and renamed. Cross-check standalone records by track, keeping
// each document's original layout and measured values.
func syncEmbeddedReports(data []byte, path string, item Item, outputs []renameOutput, shntool, ffp []byte, ffpPath, shntoolPath string) ([]byte, error) {
	updated, err := rewriteShntoolReport(data, path, item, outputs)
	if err != nil {
		return nil, err
	}
	if updated != nil && len(shntool) > 0 {
		standalone, err := rewriteShntoolReport(shntool, shntoolPath, item, outputs)
		if err != nil {
			return nil, err
		}
		if standalone == nil {
			return nil, fmt.Errorf("unrecognized shntool report in %s", filepath.Base(shntoolPath))
		}
	}
	if len(ffp) > 0 && hasEmbeddedFingerprint(data) {
		embedded, err := reportFingerprints(data, path, item, outputs, true)
		if err != nil {
			return nil, err
		}
		if len(embedded) > 0 {
			if updated == nil {
				updated = data
			}
			standalone, err := reportFingerprints(ffp, ffpPath, item, outputs, false)
			if err != nil {
				return nil, err
			}
			if !maps.Equal(embedded, standalone) {
				return nil, fmt.Errorf("embedded FLAC fingerprints in %s do not match %s", filepath.Base(path), filepath.Base(ffpPath))
			}
		}
	}
	return updated, nil
}

func reportFingerprints(data []byte, path string, item Item, outputs []renameOutput, embedded bool) (map[string]string, error) {
	result := make(map[string]string)
	legacy := !utf8.Valid(data)
	inSection := !embedded
	for _, line := range ffpLines(string(data), true) {
		line = strings.TrimPrefix(line, "\uFEFF")
		trimmed := strings.TrimSpace(line)
		if embedded && strings.EqualFold(strings.TrimSuffix(trimmed, ":"), "flac fingerprints") {
			inSection = true
			continue
		}
		if !inSection || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			continue
		}
		if trimmed == "" {
			if embedded && len(result) > 0 {
				inSection = false
			}
			continue
		}
		match := ffpLine.FindStringSubmatch(line)
		if match == nil {
			if embedded && !strings.Contains(strings.ToLower(line), ".flac") {
				inSection = false
				continue
			}
			return nil, fmt.Errorf("unrecognized fingerprint in %s", filepath.Base(path))
		}
		reference, err := decodeFFPReference(match[1], legacy)
		if err != nil {
			return nil, err
		}
		track, err := matchReportTrack(item, outputs, path, reference)
		if err != nil {
			return nil, err
		}
		if _, exists := result[track.Path]; exists {
			return nil, fmt.Errorf("duplicate fingerprint in %s for %s", filepath.Base(path), reference)
		}
		result[track.Path] = strings.ToLower(match[2])
	}
	return result, nil
}
