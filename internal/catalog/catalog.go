// Package catalog discovers recordings and builds conservative, evidence-backed plans.
package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"track-tagger/internal/localpath"
	"track-tagger/internal/media"
)

// ReservedFilePrefix identifies application staging files, including orphaned
// stages left by an interrupted process. It does not reserve directory names.
const ReservedFilePrefix = ".track-tagger-"

// ErrFileChanged means a fingerprint could not be tied to a stable input.
var ErrFileChanged = errors.New("file changed while reading")

type Evidence struct {
	Path    string `json:"path"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
	ModTime int64  `json:"mod_time"`
}
type Track struct {
	Artist       string            `json:"artist,omitempty"`
	Path         string            `json:"path"`
	RelativePath string            `json:"relative_path"`
	Title        string            `json:"title"`
	Disc         int               `json:"disc"`
	Number       int               `json:"number"`
	Show         string            `json:"show,omitempty"`
	ShowSet      int               `json:"show_set,omitempty"`
	Skip         bool              `json:"skip,omitempty"`
	DiscTotal    int               `json:"disc_total"`
	TrackTotal   int               `json:"track_total"`
	Tags         map[string]string `json:"tags"`
}
type Recording struct {
	Fingerprint            string     `json:"fingerprint"`
	ID                     string     `json:"id"`
	Path                   string     `json:"path"`
	RelativePath           string     `json:"relative_path"`
	Status                 string     `json:"status"`
	PlaybackOnly           bool       `json:"playback_only"`
	Artist                 string     `json:"artist"`
	Album                  string     `json:"album"`
	Date                   string     `json:"date"`
	DateUnknown            bool       `json:"date_unknown,omitempty"`
	ContinuousSetNumbering bool       `json:"continuous_set_numbering,omitempty"`
	CombinedShows          bool       `json:"combined_shows,omitempty"`
	OmitDiscTags           bool       `json:"omit_disc_tags,omitempty"`
	ShowDiscNumbers        bool       `json:"show_disc_numbers,omitempty"`
	FilenameDateEvidence   string     `json:"filename_date_evidence,omitempty"`
	RenameFiles            bool       `json:"rename_files,omitempty"`
	Venue                  string     `json:"venue"`
	City                   string     `json:"city"`
	Tracks                 []Track    `json:"tracks"`
	ArtworkCandidates      []string   `json:"artwork_candidates"`
	Artwork                string     `json:"artwork"`
	Notes                  []string   `json:"notes"`
	TechnicalReports       []string   `json:"technical_reports,omitempty"`
	Evidence               []Evidence `json:"evidence"`
	ReviewReasons          []string   `json:"review_reasons"`

	ManifestIssues []ManifestIssue `json:"manifest_issues,omitempty"`
}

var discDir = regexp.MustCompile(`(?i)^(?:disc|disk|cd|set)[ _-]*(\d+)$`)
var compactSetFile = regexp.MustCompile(`(?i)^set[ _-]*([1-9])([0-9]{2})$`)
var fileDT = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:d|disc|cd|s|set)[ _-]*(\d+)[ _.-]*t?(\d+)(?:[^0-9]|$)`)
var fileNumericDT = regexp.MustCompile(`^(\d{1,2})[-_.](\d{2,3})(?:[^0-9]|$)`)
var fileT = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])t(\d+)(?:[^0-9]|$)`)
var datedFileIdentifier = regexp.MustCompile(`(?is)^((?:.*?[^0-9])?)(\d{4}-\d{2}-\d{2}|\d{3}[\dx]-(?:xx|0[1-9]|1[0-2])-xx)(?:[sd](\d+))?t(\d+)(.*)$`)
var weekdayPrefix = regexp.MustCompile(`(?i)^(?:Monday|Tuesday|Wednesday|Thursday|Friday|Saturday|Sunday),?\s+`)
var weekdaySuffix = regexp.MustCompile(`(?i)^(?:,?\s*(?:Monday|Tuesday|Wednesday|Thursday|Friday|Saturday|Sunday)|\s*\((?:Monday|Tuesday|Wednesday|Thursday|Friday|Saturday|Sunday)\))$`)
var otherPerformer = regexp.MustCompile(`(?i)\b(?:opening|support)\s+set\b`)
var leadingT = regexp.MustCompile(`^(\d+)[ ._-]`)
var singleDiscTrackToken = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:d1)?t[0-9]+(?:[^0-9]|$)`)
var suffixedT = regexp.MustCompile(`^[a-zA-Z]+[-_](\d{2,3})$`)
var artistTrackSuffix = regexp.MustCompile(`(?i)^(\p{L}+)t(\d{2,3})$`)
var noteT = regexp.MustCompile(`^\s*(\d{1,3})\s*[.):_-]\s*(.+)$`)
var noteSpaceT = regexp.MustCompile(`^\s*(\d{1,3})[ \t]+(\S.*)$`)
var reportDuration = regexp.MustCompile(`^\d+:\d{2}(?:[.:]\d+)?\s`)
var noteDT = regexp.MustCompile(`(?i)^\s*(?:d|s)(\d+)t(\d+)\s*[ .):_-]*\s*(.+)$`)
var isoDate = regexp.MustCompile(`\b(\d{4})[-/.](\d{1,2})[-/.](\d{1,2})\b`)
var numericDate = regexp.MustCompile(`\b(\d{1,2})[/-](\d{1,2})[/-](\d{4})\b`)

const shortMonth = `Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec`
const monthName = `(?:January|February|March|April|June|July|August|September|October|November|December|(?:` + shortMonth + `)\.?)`

var namedDate = regexp.MustCompile(`(?i)\b(?:\d{1,2}(?:st|nd|rd|th)?\s+` + monthName + `\s+\d{4}|` + monthName + `\s+\d{1,2}(?:st|nd|rd|th)?,?\s+\d{4})\b`)
var ordinalDay = regexp.MustCompile(`(?i)(\d{1,2})(?:st|nd|rd|th)([,\s])`)
var labelledTransfer = regexp.MustCompile(`^(?:original|first|second|third|final)\s+transfer\s*(?::|$)`)

// IsAudio reports whether a path has a supported playback extension. The browser
// determines whether the actual codec in the file can be decoded.
func IsAudio(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".flac", ".wav", ".mp3", ".ogg", ".oga", ".opus":
		return true
	default:
		return false
	}
}

// CanTag reports whether a path uses the only currently writable format, FLAC.
func CanTag(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".flac")
}

func Scan(source string) ([]Recording, error) { return AssumeUS.Scan(source) }

func (policy DatePolicy) Scan(source string) ([]Recording, error) {
	return policy.scan(source, Fingerprint)
}

// Discovery describes a recording without opening its file contents.
type Discovery struct {
	ID, Path, RelativePath string
	Files                  []string
}

func Discover(source string) ([]Discovery, error) {
	root, err := filepath.Abs(source)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("source must be a directory")
	}
	groups := map[string][]string{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasPrefix(d.Name(), ReservedFilePrefix) {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if IsAudio(path) {
			dir := filepath.Dir(path)
			if discDir.MatchString(filepath.Base(dir)) && dir != root {
				dir = filepath.Dir(dir)
			}
			groups[dir] = append(groups[dir], path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	dirs := make([]string, 0, len(groups))
	for dir := range groups {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)
	var out []Discovery
	for _, dir := range dirs {
		rel, _ := filepath.Rel(root, dir)
		id := sha256.Sum256([]byte(dir))
		out = append(out, Discovery{ID: hex.EncodeToString(id[:12]), Path: dir, RelativePath: rel, Files: groups[dir]})
	}
	return out, nil
}

func (policy DatePolicy) scan(source string, fingerprint func(string) (Evidence, error)) ([]Recording, error) {
	discovered, err := Discover(source)
	if err != nil {
		return nil, err
	}
	var out []Recording
	for _, d := range discovered {
		r, err := policy.Validate(source, d, fingerprint)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// Validate reads the contents of one discovered recording. Callers must not use
// cached fingerprints for review approval or media changes.
func Validate(source string, d Discovery, fingerprint func(string) (Evidence, error)) (Recording, error) {
	return AssumeUS.Validate(source, d, fingerprint)
}

func (policy DatePolicy) Validate(source string, d Discovery, fingerprint func(string) (Evidence, error)) (Recording, error) {
	return policy.ValidateWithInventory(source, d, fingerprint, nil)
}

// ValidateWithInventory observes the file inventory before parsing any contents.
// The observer may collect stamps for preview caching.
func (policy DatePolicy) ValidateWithInventory(source string, d Discovery, fingerprint func(string) (Evidence, error), observe func([]string, bool)) (Recording, error) {
	return policy.scanRecording(source, d.Path, fingerprint, false, observe)
}

// ValidateRenameInputs also fingerprints a recording while its audio files are
// in journaled temporary paths and therefore absent from discovery.
func (policy DatePolicy) ValidateRenameInputs(source, dir string, fingerprint func(string) (Evidence, error)) (Recording, error) {
	return policy.scanRecording(source, dir, fingerprint, true, nil)
}

// ScanRecording freshly discovers and validates one recording, retaining paths
// relative to the original collection. Independent nested recordings are skipped.
func ScanRecording(source, dir string) (Recording, error) {
	return AssumeUS.scanRecording(source, dir, Fingerprint, false, nil)
}
func (policy DatePolicy) scanRecording(source, dir string, fingerprint func(string) (Evidence, error), allowEmpty bool, observe func([]string, bool)) (Recording, error) {
	root, err := filepath.Abs(source)
	if err != nil {
		return Recording{}, err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return Recording{}, err
	}
	if !within(root, dir) {
		return Recording{}, fmt.Errorf("recording is outside source")
	}
	paths, symlinks, err := RecordingFiles(dir)
	if err != nil {
		return Recording{}, err
	}
	var files []string
	for _, path := range paths {
		if IsAudio(path) {
			owner := filepath.Dir(path)
			if owner != root && discDir.MatchString(filepath.Base(owner)) {
				owner = filepath.Dir(owner)
			}
			if owner == dir {
				files = append(files, path)
			}
		}
	}
	if len(files) == 0 && !allowEmpty {
		return Recording{}, fmt.Errorf("recording disappeared")
	}
	if observe != nil {
		observe(paths, symlinks)
	}
	return policy.build(root, dir, files, paths, symlinks, fingerprint)
}
func reason(r *Recording, s string) {
	for _, v := range r.ReviewReasons {
		if v == s {
			return
		}
	}
	r.ReviewReasons = append(r.ReviewReasons, s)
}

// within reports whether path is the same as or inside root.
func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// RecordingFiles reports the file inventory used when parsing one recording.
func RecordingFiles(dir string) ([]string, bool, error) {
	var symlinks bool
	var paths []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasPrefix(d.Name(), ReservedFilePrefix) {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			symlinks = true
			return nil
		}
		if d.IsDir() {
			if p != dir && !discDir.MatchString(filepath.Base(p)) {
				return filepath.SkipDir
			}
			return nil
		}
		paths = append(paths, p)
		return nil
	})
	return paths, symlinks, err
}

const SymlinkReviewReason = "symbolic links require review"

func (policy DatePolicy) build(root, dir string, files, paths []string, symlinks bool, fingerprint func(string) (Evidence, error)) (Recording, error) {
	rel, _ := filepath.Rel(root, dir)
	id := sha256.Sum256([]byte(dir))
	r := Recording{ID: hex.EncodeToString(id[:12]), Path: dir, RelativePath: rel, Status: "ready"}
	if symlinks {
		reason(&r, SymlinkReviewReason)
	}
	audioPaths := make(map[string]bool, len(files))
	for _, path := range files {
		audioPaths[path] = true
	}
	var trackListings []noteTrackListing
	dates := map[string]bool{}
	var candidates noteDateCandidates
	artists := map[string]bool{}
	fallbackArtists := map[string]bool{}
	concertFallbackArtists := map[string]bool{}
	for _, p := range paths {
		if err := media.CheckLocal(p); err != nil {
			r.Status = "waiting"
			reason(&r, "file is not locally available: "+filepath.Base(p))
			continue
		}
		ext := strings.ToLower(filepath.Ext(p))
		switch ext {
		case ".txt", ".nfo":
			r.Notes = append(r.Notes, p)
			namedReport := strings.EqualFold(strings.TrimPrefix(filepath.Base(p), "."), "shntool_len.txt")
			if namedReport {
				r.TechnicalReports = append(r.TechnicalReports, p)
			}
			st, err := os.Stat(p)
			if err != nil {
				return r, err
			}
			if st.Size() > 4<<20 {
				reason(&r, "notes exceed 4 MiB")
				break
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return r, err
			}
			if len(b) > 4<<20 {
				reason(&r, "notes exceed 4 MiB")
				break
			}
			s := string(b)
			if !utf8.Valid(b) {
				s, _ = charmap.Windows1252.NewDecoder().String(s)
			}
			if !namedReport && technicalNotesReport(s) {
				r.TechnicalReports = append(r.TechnicalReports, p)
			}
			name, _ := filepath.Rel(dir, p)
			listing := noteTrackListing{name: name, titles: make(map[string]string)}
			priorDates := len(candidates)
			listing.count = parseNotesCandidates(&r, s, listing.titles, &candidates, artists, &listing.numbering)
			if artist := firstLineArtist(s); artist != "" {
				fallbackArtists[artist] = true
				hasConcertDate := slices.ContainsFunc(candidates[priorDates:], func(candidate noteDateCandidate) bool {
					return !candidate.tapeLabel && len(candidate.options) > 0
				})
				if listing.count > 0 || hasConcertDate {
					concertFallbackArtists[artist] = true
				}
			}
			if (listing.count > 0 || listing.combinedShows()) && !slices.ContainsFunc(trackListings, listing.equivalent) {
				trackListings = append(trackListings, listing)
			}
		case ".jpg", ".jpeg", ".png":
			r.ArtworkCandidates = append(r.ArtworkCandidates, p)
		case ".part", ".partial", ".tmp", ".download", ".icloud":
			r.Status = "waiting"
			reason(&r, "incomplete transfer or cloud placeholder: "+filepath.Base(p))
		}
		st, err := os.Stat(p)
		if err != nil {
			return r, err
		}
		if st.Size() == 0 {
			r.Status = "waiting"
			reason(&r, "empty file: "+filepath.Base(p))
		}
		e, err := fingerprint(p)
		if err != nil {
			return r, err
		}
		r.Evidence = append(r.Evidence, e)
		if ext == ".md5" || ext == ".ffp" || ext == ".sfv" {
			checkManifest(&r, p, audioPaths)
		}
	}
	filenameEvidence := filenameDates(dir, r.Notes, files)
	resolved := policy.resolve(candidates, &r, dates, filenameEvidence)
	if len(dates) == 1 && resolved {
		for d := range dates {
			r.Date = d
		}
	} else if len(dates) > 1 {
		reason(&r, "conflicting concert dates or multi-date compilation")
	}
	// Preserve audio basenames that carry the only corroboration of a
	// numeric date which has two valid calendar interpretations.
	if filenameEvidence[r.Date] && !filenameDates(dir, r.Notes, nil)[r.Date] {
		for _, candidate := range candidates {
			if !candidate.tapeLabel && len(candidate.options) > 1 && slices.Contains(candidate.options, r.Date) {
				r.FilenameDateEvidence = r.Date
				break
			}
		}
	}
	if r.Date == "" {
		reason(&r, "concert date is missing or ambiguous")
	}
	if len(concertFallbackArtists) > 0 {
		fallbackArtists = concertFallbackArtists
	}
	if len(artists) == 0 && len(fallbackArtists) > 0 {
		artists = fallbackArtists
		reason(&r, "artist inferred from first line of concert notes; verify before applying")
	}
	if len(artists) == 1 {
		for a := range artists {
			r.Artist = a
		}
	} else if len(artists) > 1 {
		reason(&r, "mixed performers or conflicting artist names")
	}
	if r.Artist == "" {
		reason(&r, "artist is missing")
	}
	if len(r.Notes) == 0 {
		reason(&r, "no local concert notes")
	}
	var titles map[string]string
	var showTracks map[string]Track
	var listedTitles int
	var competing bool
	r.CombinedShows = slices.ContainsFunc(trackListings, noteTrackListing.combinedShows)
	if r.CombinedShows {
		showTracks = reconcileCombinedShowTracks(&r, files, trackListings)
	} else {
		titles, listedTitles, competing = reconcileNoteTrackListings(&r, dir, files, trackListings)
	}
	seen := map[string]bool{}
	for _, p := range files {
		if !CanTag(p) {
			r.PlaybackOnly = true
		}
		d, n := r.fileNumber(p)
		key := fmt.Sprintf("%d:%d", d, n)
		rp, _ := filepath.Rel(root, p)
		t := Track{Path: p, RelativePath: rp, Disc: d, Number: n}
		if r.CombinedShows {
			if match, ok := showTracks[p]; ok {
				t.Disc, t.Number, t.Title = match.Disc, match.Number, match.Title
				t.Show, t.ShowSet = match.Show, match.ShowSet
			}
			r.Tracks = append(r.Tracks, t)
			continue
		}
		// Zero means the filename has no recognized identifier, never track zero.
		if n > 0 {
			t.Title = titles[key]
		}
		if n == 0 {
			reason(&r, "unmatched file without explicit track number: "+filepath.Base(p))
		} else if seen[key] {
			reason(&r, "duplicate file numbering: "+key)
		}
		seen[key] = true
		if t.Title == "" {
			reason(&r, "unmatched audio file: "+filepath.Base(p))
		}
		r.Tracks = append(r.Tracks, t)
	}
	for key := range titles {
		if !seen[key] {
			reason(&r, "listed track has no audio file: "+key)
		}
	}
	if !r.CombinedShows && !competing && listedTitles != len(files) {
		reason(&r, fmt.Sprintf("track count mismatch: %d listed titles, %d audio files", listedTitles, len(files)))
	}
	if !r.CombinedShows && len(trackListings) == 1 {
		setNumbers := verifiedSingleShowSets(r, trackListings[0], titles)
		for i, set := range setNumbers {
			r.Tracks[i].ShowSet = set
		}
	}
	sort.Slice(r.Tracks, func(i, j int) bool {
		a, b := r.Tracks[i], r.Tracks[j]
		if a.Disc != b.Disc {
			return a.Disc < b.Disc
		}
		if a.Number != b.Number {
			return a.Number < b.Number
		}
		return a.Path < b.Path
	})
	chooseArt(&r)
	r.Album = concertAlbum(r.Date, r.Venue, r.City)
	if r.Venue == "" {
		reason(&r, "venue is missing")
	}
	h := sha256.New()
	for _, e := range r.Evidence {
		rel, _ := filepath.Rel(dir, e.Path)
		fmt.Fprintf(h, "%s\x00%s\x00%d\x00%d\n", filepath.ToSlash(rel), e.SHA256, e.Size, e.ModTime)
	}
	if policy == ReviewAmbiguous {
		h.Write([]byte("\x00review-ambiguous-dates"))
	}
	if r.CombinedShows {
		h.Write([]byte("\x00combined-shows"))
	}
	r.Fingerprint = hex.EncodeToString(h.Sum(nil))
	RefreshPlan(&r)
	if len(r.ReviewReasons) > 0 && r.Status != "waiting" {
		r.Status = "needs-review"
	}
	return r, nil
}

// MatchesFileNumber reports whether discovery would resolve path to the given
// disc and track numbers.
func MatchesFileNumber(path string, disc, track int) bool {
	d, n := fileNumber(path)
	return d == disc && n == track
}

// Track listings are considered separately from concert metadata. A companion
// can corroborate the date or supply a venue without claiming any track IDs.
type noteTrackListing struct {
	name      string
	titles    map[string]string
	numbering []noteLine
	count     int
}

func (listing noteTrackListing) equivalent(other noteTrackListing) bool {
	return listing.count == len(listing.titles) && listing.count == other.count &&
		maps.Equal(listing.titles, other.titles) && slices.EqualFunc(listing.numbering, other.numbering, func(a, b noteLine) bool {
		return a.kind != noteAmbiguousSection && a.kind == b.kind && a.isSet == b.isSet &&
			a.disc == b.disc && a.number == b.number && a.show == b.show && a.showSet == b.showSet
	})
}

func reconcileNoteTrackListings(r *Recording, dir string, files []string, listings []noteTrackListing) (titles map[string]string, count int, competing bool) {
	if len(listings) == 0 {
		return nil, 0, false
	}

	if len(listings) == 1 {
		listing := listings[0]
		titles, count = listing.titles, listing.count
		if sets := continuousNoteSets(listing.numbering, titles); len(sets) > 0 {
			titles, r.ContinuousSetNumbering = reconcileContinuousSets(r, dir, files, sets, titles)
			if !r.ContinuousSetNumbering {
				titles = reconcileSetLocalFiles(r, dir, files, sets, titles)
			}
			return titles, count, false
		}
	} else {
		titles = make(map[string]string)
		owners := make(map[string]string)
		conflicting := make(map[string]bool)
		for _, listing := range listings {
			count += listing.count
			for key, title := range listing.titles {
				if owner, exists := owners[key]; exists {
					conflicting[owner] = true
					conflicting[listing.name] = true
				}
				owners[key] = listing.name
				titles[key] = title
			}
		}
		if len(conflicting) > 0 {
			reason(r, "competing track listings in show notes: "+strings.Join(slices.Sorted(maps.Keys(conflicting)), ", "))
			return nil, 0, true
		}
	}

	for _, listing := range listings {
		if hasUnverifiedSetLocalNumbering(r, listing.numbering, files) {
			reason(r, "set-local filenames require a complete continuous show-note sequence")
			return nil, count, false
		}
	}
	return titles, count, false
}

type continuousNoteSet struct {
	first int
	last  int
}

func continuousNoteSets(numbering []noteLine, titles map[string]string) []continuousNoteSet {
	var sets []continuousNoteSet
	previous := 0
	for _, line := range numbering {
		switch line.kind {
		case noteSection:
			if !line.isSet || line.disc != len(sets)+1 || (len(sets) > 0 && sets[len(sets)-1].last == 0) {
				return nil
			}
			sets = append(sets, continuousNoteSet{first: previous + 1})
		case noteEntry:
			if len(sets) == 0 || line.number != previous+1 {
				return nil
			}
			previous = line.number
			sets[len(sets)-1].last = previous
		default:
			return nil
		}
	}
	if len(sets) < 2 || sets[len(sets)-1].last == 0 || previous != len(titles) {
		return nil
	}
	return sets
}

// A later set starting above 1 may continue the previous set. Compact
// names and file numbers below that start are evidence against interpreting
// overlapping printed numbers as local IDs without complete reconciliation.
func hasUnverifiedSetLocalNumbering(r *Recording, numbering []noteLine, files []string) bool {
	firstBySet := make(map[int]int)
	disc := 0
	for _, line := range numbering {
		switch line.kind {
		case noteSection:
			disc = 0
			if line.isSet && line.disc > 1 {
				disc = line.disc
			}
		case noteEntry:
			if disc != 0 && line.number > 1 {
				old := firstBySet[disc]
				if old == 0 || line.number > old {
					firstBySet[disc] = line.number
				}
			}
			disc = 0
		case noteExplicitEntry, noteAmbiguousSection:
			disc = 0
		}
	}
	if len(firstBySet) == 0 {
		return false
	}
	for _, path := range files {
		disc, number := r.fileNumber(path)
		if isCompactSetFile(path) || (number > 0 && number < firstBySet[disc]) {
			return true
		}
	}
	return false
}

// A numbered Set can mark a performance break rather than a physical disc.
// Use one disc only when the flat files independently carry the continuous IDs.
func reconcileContinuousSets(r *Recording, dir string, files []string, sets []continuousNoteSet, titles map[string]string) (map[string]string, bool) {
	if len(titles) != len(files) {
		return titles, false
	}
	seen := make(map[int]bool, len(files))
	for _, path := range files {
		number := continuousSetFileNumber(path, r.Artist)
		if filepath.Dir(path) != dir || number < 1 || number > len(titles) || seen[number] {
			return titles, false
		}
		seen[number] = true
	}
	flat := make(map[string]string, len(titles))
	for i, set := range sets {
		for n := set.first; n <= set.last; n++ {
			flat[fmt.Sprintf("1:%d", n)] = titles[fmt.Sprintf("%d:%d", i+1, n)]
		}
	}
	return flat, true
}

// When flat filenames carry set-local IDs, project the printed numbers by
// each set's offset only after its files independently cover every local ID.
func reconcileSetLocalFiles(r *Recording, dir string, files []string, sets []continuousNoteSet, titles map[string]string) map[string]string {
	fileNumbers := make([][]int, len(sets))
	hasLocalIDs, hasCompactFiles, outsideSets := false, false, false
	for _, path := range files {
		hasCompactFiles = hasCompactFiles || isCompactSetFile(path)
		disc, number := r.fileNumber(path)
		if filepath.Dir(path) != dir || disc < 1 || disc > len(sets) {
			outsideSets = true
			continue
		}
		fileNumbers[disc-1] = append(fileNumbers[disc-1], number)
		hasLocalIDs = hasLocalIDs || (disc > 1 && number > 0 && number < sets[disc-1].first)
	}
	if !hasLocalIDs && !hasCompactFiles {
		return titles
	}
	if outsideSets {
		reason(r, "audio files fall outside the flat set numbering")
		return nil
	}
	anyGlobal, allGlobal := false, true
	for i, set := range sets[1:] {
		covered := coversNumbers(fileNumbers[i+1], set.first, set.last)
		anyGlobal = anyGlobal || covered
		allGlobal = allGlobal && covered
	}
	if !hasLocalIDs && allGlobal && coversNumbers(fileNumbers[0], 1, sets[0].last) {
		return titles
	}
	if anyGlobal {
		reason(r, "conflicting continuous and set-local filename numbering")
	}
	local := make(map[string]string, len(titles))
	for i, set := range sets {
		disc, count := i+1, set.last-set.first+1
		numbers := fileNumbers[i]
		switch {
		case len(numbers) != count:
			reason(r, fmt.Sprintf("set %d track count mismatch: %d listed titles, %d audio files", disc, count, len(numbers)))
		case !coversNumbers(numbers, 1, count):
			reason(r, fmt.Sprintf("set %d filenames do not uniquely cover track numbers 1–%d", disc, count))
		case !anyGlobal || disc == 1:
			for n := 1; n <= count; n++ {
				local[fmt.Sprintf("%d:%d", disc, n)] = titles[fmt.Sprintf("%d:%d", disc, set.first+n-1)]
			}
		}
	}
	return local
}

func coversNumbers(numbers []int, first, last int) bool {
	if len(numbers) != last-first+1 {
		return false
	}
	seen := make(map[int]bool, len(numbers))
	for _, n := range numbers {
		if n < first || n > last || seen[n] {
			return false
		}
		seen[n] = true
	}
	return true
}

// MatchesContinuousSetFileNumber reports whether a flat filename can still be
// matched to continuously numbered sets after a rename.
func MatchesContinuousSetFileNumber(path string, track int) bool {
	return track > 0 && continuousSetFileNumber(path, "") == track
}

func continuousSetFileNumber(path, artist string) int {
	base := filepath.Base(path)
	leading := leadingT.FindStringSubmatch(base)
	plain := leading != nil && !fileDT.MatchString(base) && !fileNumericDT.MatchString(base) &&
		!fileT.MatchString(base) && !datedFileIdentifier.MatchString(base)
	// Non-leading explicit identifiers can carry track identity after a
	// metadata prefix. Short leading numbers can compete with them.
	explicit := (singleDiscTrackToken.MatchString(base) || datedFileIdentifier.MatchString(base)) &&
		(leading == nil || len(leading[1]) >= 4)
	if discDir.MatchString(filepath.Base(filepath.Dir(path))) {
		return 0
	}
	disc, track := fileNumber(path)
	if disc != 1 {
		return 0
	}
	if track == 0 {
		return artistTrackNumber(path, artist)
	}
	if !plain && !explicit {
		return 0
	}
	return track
}

// FilenameDirectoryDisc returns the disc inferred from the file's parent.
func FilenameDirectoryDisc(path string) int {
	if m := discDir.FindStringSubmatch(filepath.Base(filepath.Dir(path))); m != nil {
		d, _ := strconv.Atoi(m[1])
		return d
	}
	return 1
}

func isCompactSetFile(path string) bool {
	base := filepath.Base(path)
	return compactSetFile.MatchString(strings.TrimSuffix(base, filepath.Ext(base)))
}

func fileNumber(path string) (int, int) {
	disc, track, _ := fileNumberWithExplicitDisc(path)
	return disc, track
}

func (r *Recording) fileNumber(path string) (int, int) {
	disc, track := fileNumber(path)
	if track == 0 && !r.CombinedShows {
		track = artistTrackNumber(path, r.Artist)
	}
	return disc, track
}

// A joined tNN suffix is an identifier only when the notes corroborate the
// entire artist prefix. Keep context-free filename checks independent of notes.
func artistTrackNumber(path, artist string) int {
	if artist == "" {
		return 0
	}
	base := filepath.Base(path)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	m := artistTrackSuffix.FindStringSubmatch(stem)
	if m == nil || !strings.EqualFold(m[1], strings.ReplaceAll(artist, " ", "")) {
		return 0
	}
	number, _ := strconv.Atoi(m[2])
	return number
}

func fileNumberWithExplicitDisc(path string) (int, int, bool) {
	base := filepath.Base(path)
	d := FilenameDirectoryDisc(path)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	if m := compactSetFile.FindStringSubmatch(stem); m != nil {
		dd, _ := strconv.Atoi(m[1])
		n, _ := strconv.Atoi(m[2])
		return dd, n, true
	}
	dated := datedFileIdentifier.FindStringSubmatch(stem)
	numberedPart := base
	if dated != nil {
		// Keep earlier identifiers eligible. Words after a dated identifier
		// belong to the filename's description and cannot supply track numbers.
		numberedPart = dated[1]
	}
	if m := fileDT.FindStringSubmatch(numberedPart); m != nil {
		dd, _ := strconv.Atoi(m[1])
		n, _ := strconv.Atoi(m[2])
		return dd, n, true
	}
	if m := fileNumericDT.FindStringSubmatch(numberedPart); m != nil {
		dd, _ := strconv.Atoi(m[1])
		n, _ := strconv.Atoi(m[2])
		return dd, n, true
	}
	if m := fileT.FindStringSubmatch(numberedPart); m != nil {
		n, _ := strconv.Atoi(m[1])
		return d, n, false
	}
	leading := leadingT.FindStringSubmatch(numberedPart)
	if dated != nil {
		date, disc, track, suffix := dated[2], dated[3], dated[4], dated[5]
		// The pattern validates placeholder dates for track matching only.
		// Fully numeric dates must also be valid calendar dates.
		_, dateErr := time.Parse("2006-01-02", date)
		validDatePrefix := dateErr == nil || strings.HasSuffix(strings.ToLower(date), "-xx")
		// A terminal dated identifier keeps its established priority. With
		// a description, an earlier explicit leading number still wins.
		validSuffix := suffix == "" || (leading == nil && (suffix[0] == ' ' || suffix[0] == '\t'))
		if validDatePrefix && len(disc) <= 2 && len(track) <= 3 && validSuffix {
			if disc != "" {
				d, _ = strconv.Atoi(disc)
			}
			n, _ := strconv.Atoi(track)
			return d, n, disc != ""
		}
	}
	if leading != nil {
		n, _ := strconv.Atoi(leading[1])
		return d, n, false
	}
	// A letter-only recording prefix with a terminal, padded number is an
	// identifier such as ericburdon-01. Exclude dates and descriptive names
	// with additional numeric tokens rather than interpreting their last number.
	if m := suffixedT.FindStringSubmatch(stem); m != nil {
		n, _ := strconv.Atoi(m[1])
		return d, n, false
	}
	return d, 0, false
}

// Recognize complete artist/date/city @ venue, artist/venue/city/date, or
// artist/event/venue/city/date headers. A lone first line could instead be a
// recording or transfer label.
func parseUnlabelledHeader(r *Recording, source []noteLine, artists map[string]bool) {
	var lines []noteLine
	for _, item := range source {
		if item.text != "" {
			lines = append(lines, item)
			if len(lines) == 5 {
				break
			}
		}
	}
	if len(lines) < 3 || !plainHeaderLine(lines[0]) {
		return
	}
	if len(lines) == 5 && headerDate(lines[4]) && plainHeaderLine(lines[1]) && plainHeaderLine(lines[2]) && plainHeaderLine(lines[3]) && strings.Contains(lines[3].text, ",") {
		event := strings.TrimSpace(strings.TrimSuffix(lines[1].text, ","))
		venue := strings.TrimSpace(strings.TrimSuffix(lines[2].text, ","))
		if event != "" && venue != "" {
			artists[lines[0].text] = true
			if strings.HasPrefix(strings.ToLower(event), "aka ") || strings.HasPrefix(strings.ToLower(event), "a.k.a. ") {
				event = ""
			}
			if event != "" {
				venue = event + ", " + venue
			}
			setLocation(r, "venue", &r.Venue, venue)
			setLocation(r, "city", &r.City, lines[3].text)
			return
		}
	}
	// A second common taper header has separate artist, venue, city and
	// date lines. An ambiguous numeric date still identifies the structure;
	// parseDates keeps that ambiguity for review without discarding the artist.
	if len(lines) >= 4 && headerDate(lines[3]) && plainHeaderLine(lines[1]) && plainHeaderLine(lines[2]) && strings.Contains(lines[2].text, ",") {
		venue := strings.TrimSpace(strings.TrimSuffix(lines[1].text, ","))
		city := lines[2].text
		if strings.Contains(strings.ToLower(venue), "festival") {
			reason(r, "event and venue/city header needs review")
			// The comma may separate a venue from a municipality, not city from region.
			city = ""
		}
		if venue != "" {
			artists[lines[0].text] = true
			setLocation(r, "venue", &r.Venue, venue)
			setLocation(r, "city", &r.City, city)
			return
		}
	}
	date := weekdayPrefix.ReplaceAllString(lines[1].text, "")
	if isoDate.FindString(date) != date && numericDate.FindString(date) != date && namedDate.FindString(date) != date {
		return
	}
	parsed := map[string]bool{}
	probe := Recording{}
	parseDates(&probe, date, parsed)
	if len(parsed) != 1 || len(probe.ReviewReasons) != 0 || strings.Count(lines[2].text, " @ ") != 1 || lines[2].kind != noteText {
		return
	}
	location := strings.SplitN(lines[2].text, " @ ", 2)
	city, venue := strings.TrimSpace(location[0]), strings.TrimSpace(location[1])
	if city == "" || venue == "" || strings.ContainsAny(city+venue, ":>") {
		return
	}
	if len(lines) >= 4 && plainHeaderLine(lines[3]) && explicitCityRegion.MatchString(lines[3].text) {
		// An explicit following location distinguishes event @ venue from city @ venue.
		reason(r, "event or location before venue needs review")
		venue = city + ", " + venue
		city = lines[3].text
	}
	artists[lines[0].text] = true
	setLocation(r, "city", &r.City, city)
	setLocation(r, "venue", &r.Venue, venue)
}

func plainHeaderLine(line noteLine) bool {
	return line.kind == noteText && line.text != "" && !strings.ContainsAny(line.text, ":@>") && !technical(strings.ToLower(line.text)) && !standaloneNoteDate(line.text)
}

func headerDate(line noteLine) bool {
	return isoDate.FindString(line.text) == line.text || numericDate.FindString(line.text) == line.text || namedDate.FindString(line.text) == line.text
}

func setLocation(r *Recording, field string, target *string, value string) {
	if locationUncertainty.MatchString(value) {
		reason(r, "uncertain "+field+" in concert notes: "+value)
	}
	if *target != "" && value != "" && *target != value {
		reason(r, "conflicting "+field+" in concert notes")
	}
	if value != "" {
		*target = value
	}
}

func addTitle(r *Recording, titles map[string]string, d, n int, title string) {
	title = strings.TrimSpace(title)
	if titleUncertainty.MatchString(title) {
		reason(r, "uncertain title for track "+fmt.Sprintf("%d:%d", d, n)+": "+title)
	}
	if otherPerformer.MatchString(title) {
		reason(r, "possible other performer in track "+fmt.Sprintf("%d:%d", d, n)+": "+strings.TrimSpace(title))
	}
	key := fmt.Sprintf("%d:%d", d, n)
	if _, ok := titles[key]; ok {
		reason(r, "duplicate numbering in notes: "+key)
		// Neither title has stronger evidence. Leave the mapping unresolved.
		titles[key] = ""
		return
	}
	titles[key] = title
}
func technical(s string) bool {
	if labelledTransfer.MatchString(s) {
		return true
	}
	for _, prefix := range []string{"transfer", "transferred", "seed", "upload", "remaster", "mastered", "encoded", "extracted", "checksum", "source:", "lineage:", "eac ", "exact audio", "log ", "personnel:", "musicians:", "recording equipment"} {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}
func parseDates(r *Recording, line string, dates map[string]bool) {
	var candidates noteDateCandidates
	candidates.collect(line)
	ReviewAmbiguous.resolve(candidates, r, dates, nil)
}
func chooseArt(r *Recording) {
	var preferred []string
	for _, p := range r.ArtworkCandidates {
		n := strings.ToLower(strings.TrimSuffix(filepath.Base(p), filepath.Ext(p)))
		if n == "cover" || n == "front" || n == "folder" {
			preferred = append(preferred, p)
		}
	}
	if len(preferred) == 1 {
		r.Artwork = preferred[0]
	} else if len(preferred) > 1 {
		reason(r, "multiple preferred artwork candidates")
	} else if len(r.ArtworkCandidates) == 1 {
		r.Artwork = r.ArtworkCandidates[0]
	} else if len(r.ArtworkCandidates) > 1 {
		reason(r, "artwork selection requires review")
	}
}

var manifestFLACPrefix = regexp.MustCompile(`(?i)^.*\.flac`)
var bsdChecksum = regexp.MustCompile(`(?i)^MD5 \((.+\.flac)\) = [0-9a-f]{32}$`)

// ManifestIssue lists unresolved filename references from one checksum manifest.
type ManifestIssue struct {
	Path         string   `json:"path"`
	Missing      []string `json:"missing,omitempty"`
	Inaccessible []string `json:"inaccessible,omitempty"`
}

func (issue ManifestIssue) Summary() string {
	count := len(issue.Missing) + len(issue.Inaccessible)
	if count == 1 {
		return issue.Path + " lists 1 unresolved filename reference"
	}
	return fmt.Sprintf("%s lists %d unresolved filename references", issue.Path, count)
}

func checkManifest(r *Recording, path string, audioPaths map[string]bool) {
	rel, _ := filepath.Rel(r.Path, path)
	issue := ManifestIssue{Path: filepath.ToSlash(rel)}
	f, err := os.Open(path)
	if err != nil {
		reason(r, "cannot read checksum manifest "+issue.Path)
		return
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, (4<<20)+1))
	if err != nil {
		reason(r, "cannot read checksum manifest "+issue.Path)
		return
	}
	if len(b) > 4<<20 {
		reason(r, "checksum manifest exceeds 4 MiB: "+issue.Path)
		return
	}
	managedFFP := strings.EqualFold(filepath.Ext(path), ".ffp")
	for _, line := range strings.Split(strings.TrimPrefix(string(b), "\uFEFF"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "#") {
			continue
		}
		var name string
		if match := bsdChecksum.FindStringSubmatch(line); match != nil {
			name = match[1]
		} else if match := manifestFLACPrefix.FindString(line); match != "" {
			part := strings.TrimSpace(match)
			fields := strings.Fields(part)
			if len(match) == len(line) && len(fields) > 1 && len(fields[0]) == 32 {
				part = strings.TrimSpace(strings.TrimPrefix(part, fields[0]))
				part = strings.TrimPrefix(part, "*")
			}
			name = part
		}
		if name != "" {
			normalized := strings.ReplaceAll(name, "\\", "/")
			relative := filepath.FromSlash(normalized)
			p := filepath.Join(filepath.Dir(path), relative)
			local := !strings.HasPrefix(normalized, "/") && filepath.VolumeName(relative) == ""
			if managedFFP {
				p, local = localpath.FFPReference(r.Path, path, name, true)
			}
			if !local || localpath.Check(r.Path, p) != nil {
				issue.Inaccessible = append(issue.Inaccessible, name)
				continue
			}
			info, err := os.Lstat(p)
			switch {
			case errors.Is(err, fs.ErrNotExist):
				issue.Missing = append(issue.Missing, name)
			case err != nil || !info.Mode().IsRegular() || (managedFFP && !audioPaths[p]):
				issue.Inaccessible = append(issue.Inaccessible, name)
			}
		}
	}
	if len(issue.Missing)+len(issue.Inaccessible) > 0 {
		r.ManifestIssues = append(r.ManifestIssues, issue)
		reason(r, issue.Summary())
	}
}

func RefreshPlan(r *Recording) {
	counts := map[int]int{}
	maxDisc := 0
	for _, t := range r.Tracks {
		if t.Skip {
			continue
		}
		counts[t.Disc]++
		if t.Disc > maxDisc {
			maxDisc = t.Disc
		}
	}
	for i := range r.Tracks {
		t := &r.Tracks[i]
		if t.Skip {
			t.Tags = nil
			t.TrackTotal, t.DiscTotal = 0, 0
			continue
		}
		t.TrackTotal = counts[t.Disc]
		t.DiscTotal = maxDisc
		artist := t.Artist
		if artist == "" {
			artist = r.Artist
		}
		t.Tags = map[string]string{"ARTIST": artist, "ALBUMARTIST": r.Artist, "ALBUM": r.Album, "DATE": r.Date, "TITLE": t.Title, "TRACKNUMBER": strconv.Itoa(t.Number), "TRACKTOTAL": strconv.Itoa(t.TrackTotal), "DISCNUMBER": strconv.Itoa(t.Disc), "DISCTOTAL": strconv.Itoa(t.DiscTotal)}
		if r.OmitDiscTags {
			delete(t.Tags, "DISCNUMBER")
			delete(t.Tags, "DISCTOTAL")
		} else if r.ShowDiscNumbers {
			if label := t.ShowDiscLabel(); label != "" {
				t.Tags["DISCNUMBER"] = label
				delete(t.Tags, "DISCTOTAL")
			}
		}
		if r.DateUnknown {
			delete(t.Tags, "DATE")
		}
	}
}
func Fingerprint(path string) (Evidence, error) {
	return FingerprintContext(context.Background(), path)
}

type contextReader struct {
	context.Context
	io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.Context.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func FingerprintContext(ctx context.Context, path string) (Evidence, error) {
	if err := ctx.Err(); err != nil {
		return Evidence{}, err
	}
	if err := media.CheckLocal(path); err != nil {
		return Evidence{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return Evidence{}, err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return Evidence{}, err
	}
	if !before.Mode().IsRegular() {
		return Evidence{}, fmt.Errorf("not a regular local file: %s", path)
	}
	h := sha256.New()
	if _, err = io.Copy(h, contextReader{ctx, f}); err != nil {
		return Evidence{}, err
	}
	after, err := f.Stat()
	if err != nil {
		return Evidence{}, err
	}
	if before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return Evidence{}, fmt.Errorf("%w: %s", ErrFileChanged, path)
	}
	return Evidence{Path: path, SHA256: hex.EncodeToString(h.Sum(nil)), Size: after.Size(), ModTime: after.ModTime().UnixNano()}, nil
}
func ValidateEvidence(evidence []Evidence) error {
	for _, want := range evidence {
		got, err := Fingerprint(want.Path)
		if err != nil {
			return err
		}
		if got.SHA256 != want.SHA256 || got.Size != want.Size || got.ModTime != want.ModTime {
			return fmt.Errorf("input changed; rescan required: %s", want.Path)
		}
	}
	return nil
}
