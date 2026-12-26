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
// Keep each measurement with its own file when syncing an embedded report.
var shntoolRow = regexp.MustCompile(`(?i)^[ \t]*[0-9]+:[0-5][0-9]\.[0-9]{2,3}[ \t]+[0-9]+[ \t]+B[ \t]+[!-~]+[ \t]+[!-~]+[ \t]+[!-~]+[ \t]+flac[ \t]+[0-9]+\.[0-9]+[ \t]+(.+\.flac)[ \t]*$`)
var shntoolTotal = regexp.MustCompile(`(?i)^[ \t]*[0-9]+:[0-5][0-9]\.[0-9]{2,3}[ \t]+[0-9]+[ \t]+B[ \t]+[0-9]+\.[0-9]+[ \t]+\(([0-9]+) files?\)[ \t]*$`)

func matchShntoolLine(line string) bool {
	return shntoolRow.MatchString(strings.TrimSuffix(line, "\r"))
}

func isShntoolHeader(line string) bool {
	return strings.EqualFold(strings.Join(strings.Fields(strings.TrimPrefix(line, "\uFEFF")), " "), shntoolHeader)
}

func startsShntoolTable(line string) bool {
	return matchShntoolLine(line) || isShntoolHeader(line)
}

func duplicateShntoolTables(path string) error {
	return fmt.Errorf("multiple shntool tables in %s. Check for a duplicate paste and restore the original FLAC fingerprint list if needed", filepath.Base(path))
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
		if item.CombinedShows {
			if catalog.MatchesShowFileNumber(path, track.Show, track.ShowSet, track.Number) {
				numbered = append(numbered, track)
			}
		} else if track.Number > 0 && track.Disc > 0 && (catalog.MatchesFileNumber(path, track.Disc, track.Number) ||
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

type shntoolMeasurements struct {
	byTrack map[string]string
	total   string
}

func rewriteShntoolReport(data []byte, path string, item Item, outputs []renameOutput) ([]byte, error) {
	updated, _, err := renderShntoolReport(data, path, item, outputs, nil)
	return updated, err
}

// A standalone report can supply measured columns for an embedded table.
// Keys are source tracks, so row order and relative names may differ.
func renderShntoolReport(data []byte, path string, item Item, outputs []renameOutput, source *shntoolMeasurements) ([]byte, *shntoolMeasurements, error) {
	if !hasShntoolReport(data) {
		return nil, nil, nil
	}
	legacy := !utf8.Valid(data)
	table := &shntoolMeasurements{byTrack: make(map[string]string)}
	var result bytes.Buffer
	cursor := 0
	inTable, found := false, false
	for offset, line := range ffpLines(string(data), true) {
		if isShntoolHeader(line) {
			if found {
				return nil, nil, duplicateShntoolTables(path)
			}
			found, inTable = true, true
			continue
		}
		if !inTable {
			if matchShntoolLine(line) || shntoolTotal.MatchString(line) {
				return nil, nil, fmt.Errorf("unexpected row outside the shntool table in %s", filepath.Base(path))
			}
			continue
		}
		if total := shntoolTotal.FindStringSubmatch(line); total != nil {
			count, err := strconv.Atoi(total[1])
			if err != nil || count != len(table.byTrack) {
				return nil, nil, fmt.Errorf("shntool total lists %s files but found %d rows", total[1], len(table.byTrack))
			}
			table.total = line
			if source != nil {
				if source.total == "" {
					return nil, nil, fmt.Errorf("standalone shntool report is missing the total shown in %s", filepath.Base(path))
				}
				result.Write(data[cursor:offset])
				result.WriteString(source.total)
				cursor = offset + len(line)
			}
			inTable = false
			continue
		}
		if strings.TrimSpace(line) == "" {
			inTable = len(table.byTrack) == 0
			continue
		}
		parts := shntoolRow.FindStringSubmatchIndex(line)
		if parts == nil {
			return nil, nil, fmt.Errorf("unrecognized shntool row in %s after %d files", filepath.Base(path), len(table.byTrack))
		}
		raw := line[parts[2]:parts[3]]
		reference, err := decodeFFPReference(raw, legacy)
		if err != nil {
			return nil, nil, err
		}
		track, err := matchReportTrack(item, outputs, path, reference)
		if err != nil {
			return nil, nil, err
		}
		if _, exists := table.byTrack[track.Path]; exists {
			return nil, nil, fmt.Errorf("duplicate shntool row for %s", reference)
		}
		columns := line[:parts[2]]
		table.byTrack[track.Path] = columns
		if source != nil {
			columns = source.byTrack[track.Path]
			if columns == "" {
				return nil, nil, fmt.Errorf("no standalone shntool measurements for %s", reference)
			}
		}
		name := reportTargetName(item, outputs, track)
		if name == "" || strings.ContainsAny(name, "\x00\r\n/\\") {
			return nil, nil, fmt.Errorf("missing or invalid output for %s", reference)
		}
		if legacy {
			name, err = charmap.Windows1252.NewEncoder().String(name)
			if err != nil {
				return nil, nil, fmt.Errorf("shntool filename cannot be represented in Windows-1252")
			}
		}
		result.Write(data[cursor:offset])
		result.WriteString(columns)
		result.WriteString(raw[:strings.LastIndexAny(raw, "/\\")+1])
		result.WriteString(name)
		cursor = offset + parts[3]
		if result.Len() > maxCompanionBytes {
			return nil, nil, errManifestTooLarge
		}
	}
	if len(table.byTrack) == 0 || len(table.byTrack) != len(item.Tracks) {
		return nil, nil, fmt.Errorf("shntool report has %d files for %d tracks", len(table.byTrack), len(item.Tracks))
	}
	result.Write(data[cursor:])
	if result.Len() > maxCompanionBytes {
		return nil, nil, errManifestTooLarge
	}
	return result.Bytes(), table, nil
}

// syncEmbeddedReports receives notes whose embedded fingerprints have already
// been verified and renamed. Retain the notes' row order, separators and prose.
func syncEmbeddedReports(data []byte, path string, item Item, outputs []renameOutput, shntool, ffp []byte, ffpPath, shntoolPath string) ([]byte, error) {
	var source *shntoolMeasurements
	var err error
	if len(shntool) > 0 && hasShntoolReport(data) {
		_, source, err = renderShntoolReport(shntool, shntoolPath, item, outputs, nil)
		if err != nil {
			return nil, err
		}
		if source == nil {
			return nil, fmt.Errorf("unrecognized shntool report in %s", filepath.Base(shntoolPath))
		}
	}
	updated, _, err := renderShntoolReport(data, path, item, outputs, source)
	if err != nil {
		return nil, err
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
		if embedded && startsShntoolTable(line) {
			inSection = false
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
