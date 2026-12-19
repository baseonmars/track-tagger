package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
	"track-tagger/internal/catalog"
	"track-tagger/internal/filenameformat"
	"track-tagger/internal/localpath"
	"track-tagger/internal/media"
)

// renameFilename produces the default portable basename.
func renameFilename(number int, title string) string {
	return filenameformat.Render(filenameformat.Default, fmt.Sprintf("%02d", number), title, "", "", "flac")
}

var renameIdentifierLike = regexp.MustCompile(`(?i)(?:[^a-z0-9](?:(?:d|disc|cd|s|set)[ _-]*\d+[ _.-]*t?\d+|t\d+)|\d{4}-\d{2}-\d{2}(?:[sd]\d+)?t\d+)`)

// PreserveFilenameDate reports whether changing the track's basename would
// remove filename evidence used to resolve the concert date.
func (item Item) PreserveFilenameDate(t catalog.Track) bool {
	return item.IdentifierSafeNames && item.FilenameDateEvidence != "" && catalog.FilenameContainsDate(t.Path, item.FilenameDateEvidence)
}

func (item Item) renameDestination(path string, t catalog.Track) string {
	if !item.RenameFiles || t.Skip || item.PreserveFilenameDate(t) {
		return path
	}
	name := item.renderFilename(path, t)
	if name == "" {
		return path
	}
	if norm.NFC.String(name) == norm.NFC.String(filepath.Base(path)) {
		return path
	}
	return filepath.Join(filepath.Dir(path), name)
}

// Match the full arrow before the single character so the dash is removed.
var segueMarkers = strings.NewReplacer("->", "}", ">", "}")

var missingAudioMarker = regexp.MustCompile(`/{2,}`)

var guestFootnote = regexp.MustCompile(`([ \t]*)[*#@](?:[ \t]*[*#@])*([ \t]*)(->|>|/{2,}|$)`)
var titleSlash = regexp.MustCompile(`[ \t]*/+[ \t]*`)

func cleanFilenameTitle(title string) string {
	title = guestFootnote.ReplaceAllStringFunc(title, func(match string) string {
		parts := guestFootnote.FindStringSubmatch(match)
		if parts[3] == "" {
			return ""
		}
		if parts[1] != "" {
			return parts[1] + parts[3]
		}
		return parts[2] + parts[3]
	})
	return titleSlash.ReplaceAllStringFunc(title, func(match string) string {
		if strings.TrimSpace(match) == "/" {
			return " and "
		}
		return match
	})
}

func (item *Item) useCurrentFilenameTitles() {
	item.MarkIncompleteTitles = true
	item.MarkSegueTitles = true
	item.CleanFilenameTitles = true
}

// A double slash in a taper's notes marks missing audio. Only expand the
// marker in the title used for filenames, preserving the original FLAC tag.
func filenameTitle(title string) string {
	if !strings.Contains(title, "//") {
		return title
	}
	title = missingAudioMarker.ReplaceAllString(title, "")
	title = strings.Join(strings.Fields(title), " ")
	const suffix = "(incomplete)"
	if title == "" {
		return suffix
	}
	if strings.HasSuffix(strings.ToLower(title), suffix) {
		return title
	}
	return title + " " + suffix
}

func (item Item) titleFilenamesChanged() bool {
	if !item.RenameFiles || (item.MarkIncompleteTitles && item.MarkSegueTitles && item.CleanFilenameTitles) {
		return false
	}
	current := item
	current.useCurrentFilenameTitles()
	for _, track := range item.Tracks {
		if current.ProposedFilename(track) != item.ProposedFilename(track) {
			return true
		}
	}
	return false
}

func (item Item) renderFilename(path string, t catalog.Track) string {
	if item.CleanFilenameTitles {
		t.Title = cleanFilenameTitle(t.Title)
	}
	if item.MarkSegueTitles && strings.Contains(t.Title, ">") {
		t.Title = segueMarkers.Replace(t.Title)
	}
	if item.MarkIncompleteTitles {
		t.Title = filenameTitle(t.Title)
	}
	if item.CombinedShows {
		return filenameformat.RenderShowTrack(item.FilenameFormat, t.Show, t.ShowSet, t.Number, t.Title, item.Album, item.Date)
	}
	if item.ContinuousSetNumbering && filenameformat.UsesExplicitNumber(item.FilenameFormat) {
		return ""
	}
	includeDisc := item.AutomaticDiscNumbers && t.DiscTotal > 1 && filepath.Dir(t.Path) == item.Path
	if item.FilenameFormat == "" || item.FilenameFormat == filenameformat.Default {
		name := renameFilename(t.Number, t.Title)
		if item.IdentifierSafeNames && (includeDisc || catalog.FilenameDirectoryDisc(t.Path) != t.Disc || renameIdentifierLike.MatchString(name)) {
			// Preserve the default prefix for flat multidisc recordings
			// and titles containing competing identifiers.
			number := fmt.Sprintf("d%dt%02d", t.Disc, t.Number)
			return filenameformat.Render(filenameformat.Default, number, t.Title, "", "", "flac")
		}
		return name
	}
	return filenameformat.RenderTrack(item.FilenameFormat, path, t.Disc, t.Number, t.Title, item.Album, item.Date, includeDisc)
}

func (item Item) validateFilenameFormat() error {
	if !item.RenameFiles {
		return nil
	}
	if err := filenameformat.Validate(item.FilenameFormat); err != nil {
		return err
	}
	for _, t := range item.Tracks {
		if t.Skip || item.PreserveFilenameDate(t) {
			continue
		}
		if err := item.validateCustomFilename(t.Path, t); err != nil {
			return err
		}
	}
	return nil
}

func (item Item) validateCustomFilename(path string, t catalog.Track) error {
	if item.CombinedShows && (t.Show == "" || !filenameformat.UsesShowNumber(item.FilenameFormat)) {
		return nil
	}
	if item.FilenameFormat == "" || item.FilenameFormat == filenameformat.Default {
		return nil
	}
	if item.ContinuousSetNumbering && filenameformat.UsesExplicitNumber(item.FilenameFormat) {
		return errors.New("use %n for recordings with continuous set numbering because their filenames do not identify individual sets")
	}
	if filenameformat.UsesDate(item.FilenameFormat) && strings.TrimSpace(item.Date) == "" {
		return errors.New("the filename format uses %d; enter a concert date or change the format")
	}
	name := item.renderFilename(path, t)
	if name == "" {
		return fmt.Errorf("the filename format cannot produce a safe name preserving the disc and track number for %s; change the format", filepath.Base(t.Path))
	}
	if item.ContinuousSetNumbering && !catalog.MatchesContinuousSetFileNumber(filepath.Join(filepath.Dir(path), name), t.Number) {
		return fmt.Errorf("the filename format would break continuous set numbering for %s; use %%n for the track number and place it first if needed", filepath.Base(t.Path))
	}
	return nil
}

// ProposedFilename returns a new basename when the plan proposes renaming a track.
func (item Item) ProposedFilename(t catalog.Track) string {
	if item.PlaybackOnly || !item.RenameFiles || t.Skip || t.Number < 1 || strings.TrimSpace(t.Title) == "" {
		return ""
	}
	target := item.renameDestination(t.Path, t)
	if target == t.Path {
		return ""
	}
	return filepath.Base(target)
}

func renameWouldChange(item Item) bool {
	for _, t := range item.Tracks {
		if item.ProposedFilename(t) != "" {
			return true
		}
	}
	return false
}

func renamePathKey(path string) string {
	return norm.NFC.String(cases.Fold().String(path))
}

var errManifestTooLarge = errors.New("updated manifest would exceed 4 MiB")

var embeddedFingerprint = regexp.MustCompile(`(?mi)(?:\.flac[ \t]*[: \t][ \t]*[0-9a-f]{8,128}[ \t]*\r?$|^[0-9a-f]{32,128}[ \t]+\*?.+\.flac[ \t]*\r?$|^MD5 \(.+\.flac\) = [0-9a-f]{32}[ \t]*\r?$)`)

func checkRenameManifests(item Item, allowed ...string) error {
	return validateRenameManifests(item, nil, allowed...)
}

func validateRenameManifests(item Item, checksums map[string]*renameMD5, allowed ...string) error {
	for _, ev := range item.Evidence {
		name := strings.TrimSuffix(strings.ToLower(filepath.Base(ev.Path)), ".txt")
		extension := filepath.Ext(name)
		if extension == "" {
			extension = "." + name
		}
		actualExtension := strings.ToLower(filepath.Ext(ev.Path))
		if (actualExtension == ".md5" || actualExtension == ".ffp") && slices.Contains(allowed, ev.Path) {
			continue
		}
		switch extension {
		case ".md5":
			if !strings.EqualFold(filepath.Ext(ev.Path), ".md5") {
				return fmt.Errorf("cannot rename files while checksum manifest %s is present; keep Rename FLAC files unchecked to apply tags", filepath.Base(ev.Path))
			}

			if item.AutomaticChecksums || item.Reviewed && item.CleanupMD5 {
				manifest, err := planRenameMD5(item, ev.Path)
				if err == nil && item.AutomaticChecksums {
					err = manifest.checkRenamedPaths(item)
				}
				if err != nil {
					return fmt.Errorf("cannot rename files with checksum manifest %s: %w", filepath.Base(ev.Path), err)
				}
				if checksums != nil {
					checksums[ev.Path] = manifest
				}
				continue
			}
			return fmt.Errorf("renaming with checksum manifest %s requires approved cleanup. Select Clean up whole-file MD5 manifests to preview changes, or clear Rename FLAC files to keep the current names", filepath.Base(ev.Path))
		case ".ffp":
			if !strings.EqualFold(filepath.Ext(ev.Path), ".ffp") {
				return fmt.Errorf("cannot rename files while checksum manifest %s is present; keep Rename FLAC files unchecked to apply tags", filepath.Base(ev.Path))
			}
			if item.AutoFFP {
				continue
			}
			if item.AutomaticChecksums || item.Reviewed {
				if _, err := planRenameFFP(item, ev, nil); err != nil {
					return fmt.Errorf("cannot rename files with checksum manifest %s: %w", filepath.Base(ev.Path), err)
				}
				continue
			}
			return fmt.Errorf("cannot rename files while checksum manifest %s is present; approve a review to update verified FLAC fingerprints", filepath.Base(ev.Path))
		case ".sfv", ".sha", ".sha1", ".sha256", ".sha512", ".crc32":
			return fmt.Errorf("cannot rename files while checksum manifest %s is present; keep Rename FLAC files unchecked to apply tags", filepath.Base(ev.Path))
		}
		if embeddedFFPCompanion(ev.Path) && !slices.Contains(allowed, ev.Path) {
			data, err := renderRenameEmbeddedFFP(item, ev, nil, false)
			if err != nil {
				return fmt.Errorf("cannot check %s for fingerprint entries: %w; keep Rename FLAC files unchecked to apply tags", filepath.Base(ev.Path), err)
			}
			if data != nil && !item.Reviewed && !item.AutomaticChecksums {
				return fmt.Errorf("cannot rename files while %s contains fingerprint entries; approve a review to update verified FLAC fingerprints", filepath.Base(ev.Path))
			}
		}
	}
	return nil
}

type renameOutput struct {
	Source        string
	Prior         string
	Target        string
	Backup        string
	Stage         string
	Before        string
	After         string
	Metadata      []byte
	AfterEvidence catalog.Evidence
	Companion     bool
	Remove        bool
	StaleManifest bool `json:",omitempty"`
	ManagedFFP    bool `json:",omitempty"`
	omitted       bool
	FileMode      os.FileMode
	SourceHash    string
}

type renameBatch struct {
	Key, Job            string
	Source, Destination string
	Mode                Mode
	Undo                bool
	RestoreCopy         bool
	// A tag-only Copy keeps the destination files and restores their metadata.
	CopyMetadataOnly   bool `json:",omitempty"`
	Item               Item
	Phase              string
	CompletionEvidence string `json:",omitempty"`
	Outputs            []renameOutput
	ManifestUndoInputs map[string]string
}

func (b renameBatch) root() string {
	if b.Mode == Copy {
		return b.Destination
	}
	return b.Source
}

func (b renameBatch) restoresCopyState() bool {
	if b.CopyMetadataOnly {
		return false
	}
	if b.RestoreCopy {
		return true
	}
	for _, o := range b.Outputs {
		if o.Remove && o.Prior != "" {
			return true
		}
	}
	return false
}

func (e *Engine) renameMoves(item Item) ([]renameOutput, error) {
	if !item.RenameFiles && e.Mode != Copy {
		return nil, nil
	}
	outputs, changed, err := e.renameOutputs(item, false)
	if !changed {
		return nil, err
	}
	return outputs, err
}

func (e *Engine) renameOutputs(item Item, includeCopyCompanions bool) ([]renameOutput, bool, error) {
	if item.RenameFiles {
		if err := filenameformat.Validate(item.FilenameFormat); err != nil {
			return nil, false, err
		}
	}
	var outputs []renameOutput
	changed := false
	for _, t := range item.Tracks {
		ordinary, err := e.destination(t.Path)
		if err != nil {
			return nil, false, err
		}
		prior := ordinary
		if e.Mode == Copy {
			prior, err = e.store.copyTarget(e.completionKey(item.ID), t.Path, ordinary)
			if err != nil {
				return nil, false, err
			}
		}
		if item.RenameFiles && !t.Skip && !item.PreserveFilenameDate(t) {
			if err := item.validateCustomFilename(ordinary, t); err != nil {
				return nil, false, err
			}
		}
		target := item.renameDestination(ordinary, t)
		if item.CombinedShows && target != ordinary && !catalog.MatchesShowFileNumber(target, t.Show, t.ShowSet, t.Number) {
			return nil, false, fmt.Errorf("generated filename for %s would change its show, set or track number", filepath.Base(t.Path))
		}
		if !item.CombinedShows && item.RenameFiles && item.IdentifierSafeNames && !t.Skip && !item.PreserveFilenameDate(t) && !catalog.MatchesFileNumber(target, t.Disc, t.Number) {
			return nil, false, fmt.Errorf("generated filename for %s would change its disc or track number in the destination folder; choose a different destination or turn off Rename FLAC files", filepath.Base(t.Path))
		}
		changed = changed || target != ordinary || (prior != "" && prior != target)
		outputs = append(outputs, renameOutput{Source: t.Path, Prior: prior, Target: target})
	}
	if e.Mode == Copy && !changed {
		for _, ev := range item.Evidence {
			if !strings.EqualFold(filepath.Ext(ev.Path), ".md5") {
				continue
			}
			rewritten, err := e.rewrittenManifest(ev.Path)
			if err != nil {
				return nil, false, err
			}
			changed = changed || rewritten
		}
	}
	if (changed || includeCopyCompanions) && e.Mode == Copy {
		for _, ev := range item.Evidence {
			if catalog.CanTag(ev.Path) {
				continue
			}
			target, err := e.destination(ev.Path)
			if err != nil {
				return nil, false, err
			}
			outputs = append(outputs, renameOutput{Source: ev.Path, Prior: target, Target: target})
		}
	}
	return outputs, changed, nil
}

// Preflight checks every output before staging, using actual directory entries
// so aliases, directories and symlinks cannot masquerade as owned files.
func (b *renameBatch) preflight(s *Store) error {
	return b.checkPreflight(s, true)
}

func (b renameBatch) previewPreflight(s *Store) error {
	b.Outputs = slices.Clone(b.Outputs)
	return b.checkPreflight(s, false)
}

func (b *renameBatch) checkPreflight(s *Store, verifyContents bool) error {
	prior := make(map[string]renameOutput, len(b.Outputs))
	destinations := make(map[string]renameOutput, len(b.Outputs))
	sources := make(map[string]string, len(b.Item.Evidence))
	for _, ev := range b.Item.Evidence {
		sources[ev.Path] = ev.SHA256
	}
	for i := range b.Outputs {
		o := &b.Outputs[i]
		for _, path := range []string{o.Prior, o.Target} {
			if path == "" {
				continue
			}
			if err := safePath(b.root(), path); err != nil {
				return err
			}
		}
		key := renamePathKey(o.Target)
		if other, ok := destinations[key]; ok {
			return fmt.Errorf("destination collision between %s and %s: %s", o.Source, other.Source, o.Target)
		}
		destinations[key] = *o
		if o.Prior == "" {
			continue
		}

		h, err := b.preflightPriorHash(s, o.Prior, sources[o.Prior], verifyContents)
		if err == nil && h == "" && b.Mode == Copy && !b.Undo {
			o.Prior = ""
			continue
		}
		if err != nil {
			return err
		}
		if b.Mode == Copy {
			known, err := s.known(o.Prior)
			if err != nil {
				return err
			}
			if h == "" || known == "" || h != known {
				return fmt.Errorf("destination collision or external edit for %s: %s", o.Source, o.Prior)
			}
			if o.Remove && !o.ManagedFFP && !b.Undo && h != sources[o.Source] {
				return fmt.Errorf("owned destination manifest differs from the approved source: %s", o.Prior)
			}
		} else if h == "" || h != sources[o.Prior] {
			return fmt.Errorf("source changed before renaming: %s", o.Prior)
		}
		key = renamePathKey(o.Prior)
		if other, ok := prior[key]; ok {
			return fmt.Errorf("case collision between %s and %s", o.Prior, other.Prior)
		}
		o.Before = h
		prior[key] = *o
	}

	seenDirs := map[string]bool{}
	for _, o := range b.Outputs {
		dir := filepath.Dir(o.Target)
		if seenDirs[dir] {
			continue
		}
		seenDirs[dir] = true
		entries, err := os.ReadDir(dir)
		if os.IsNotExist(err) && b.Mode == Copy {
			continue
		}
		if err != nil {
			return err
		}
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			key := renamePathKey(path)
			dest, ok := destinations[key]
			if !ok {
				continue
			}
			owner, allowed := prior[key]
			if !allowed || norm.NFC.String(owner.Prior) != norm.NFC.String(path) {
				return fmt.Errorf("destination collision for %s: %s conflicts with %s", dest.Source, dest.Target, path)
			}
		}
	}
	return nil
}

func (b *renameBatch) preflightPriorHash(s *Store, path, sourceHash string, verifyContents bool) (string, error) {
	if verifyContents {
		return renameHash(path)
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("expected a regular file: %s", path)
	}
	if b.Mode == Copy {
		known, err := s.known(path)
		if err == nil && known == "" {
			return "", fmt.Errorf("destination collision for %s", path)
		}
		return known, err
	}
	return sourceHash, nil
}

func reserveRenamePath(dir, kind string) (string, error) {
	f, err := os.CreateTemp(dir, catalog.ReservedFilePrefix+kind+"-*")
	if err != nil {
		return "", err
	}
	name := f.Name()
	closeErr := f.Close()
	return name, errors.Join(closeErr, os.Remove(name))
}

func (e *Engine) rewrittenManifest(source string) (bool, error) {
	target, err := e.destination(source)
	if err != nil {
		return false, err
	}
	return e.store.rewrittenManifest(target)
}

func renameMovesAudio(item Item, outputs []renameOutput) bool {
	return renameWouldChange(item) || slices.ContainsFunc(outputs, func(o renameOutput) bool {
		return catalog.CanTag(o.Source) && o.Prior != "" && o.Prior != o.Target
	})
}

func (e *Engine) applyRename(item Item, outputs []renameOutput, removals []manifestDecision, verifiedMD5 map[string]*renameMD5) (string, error) {
	b := renameBatch{Source: e.Source, Destination: e.Destination, Mode: e.Mode, Item: item, Phase: "evacuating", Outputs: outputs}
	metadataEvidence := item.Evidence
	if item.FFPOnly {
		metadataEvidence = nil
	}
	ownedManifests := make(map[string]bool)
	for _, ev := range metadataEvidence {
		extension := strings.ToLower(filepath.Ext(ev.Path))
		if extension != ".md5" && (e.Mode != Copy || extension != ".ffp") {
			continue
		}
		rewritten, err := e.rewrittenManifest(ev.Path)
		if err != nil {
			return "", err
		}
		if rewritten {
			ownedManifests[ev.Path] = true
		}
	}
	removals = slices.DeleteFunc(slices.Clone(removals), func(removal manifestDecision) bool {
		return ownedManifests[removal.Path]
	})
	removedPaths := md5RemovalPaths(removals)
	for _, removal := range removals {
		source := removal.Path
		target, err := e.destination(source)
		if err != nil {
			return "", err
		}
		if e.Mode == Write {
			b.Outputs = append(b.Outputs, renameOutput{Source: source, Prior: target, Target: target, Remove: true, StaleManifest: removal.Stale})
		} else {
			for i := range b.Outputs {
				if b.Outputs[i].Source == source {
					b.Outputs[i].Remove = true
					b.Outputs[i].StaleManifest = removal.Stale
					break
				}
			}
		}
	}
	fingerprints, err := e.planReportUpdates(item, outputs, true)
	if err != nil {
		return "", err
	}
	checksums := make(map[string]*renameMD5)
	reviewedRename := item.Reviewed && renameWouldChange(item)
	namesMoving := renameMovesAudio(item, outputs)
	automaticRename := namesMoving && item.AutomaticChecksums
	// An earlier rename can leave report references stale even when this
	// apply keeps all the FLAC names. Include any affected whole-file MD5s.
	if len(fingerprints) > 0 && !namesMoving {
		for _, path := range md5ManifestPaths(item) {
			if slices.Contains(removedPaths, path) || verifiedMD5[path] != nil {
				continue
			}
			manifest, err := planReportMD5(item, path, fingerprints)
			if err != nil {
				return "", err
			}
			if manifest != nil {
				if verifiedMD5 == nil {
					verifiedMD5 = make(map[string]*renameMD5)
				}
				verifiedMD5[path] = manifest
			}
		}
	}
	for _, ev := range metadataEvidence {
		if _, changed := fingerprints[ev.Path]; changed {
			if !item.Reviewed && !item.AutomaticChecksums {
				return "", fmt.Errorf("updating report filenames in %s requires approval; save and apply a review for the requested filenames", filepath.Base(ev.Path))
			}
			if e.Mode == Write {
				b.Outputs = append(b.Outputs, renameOutput{Source: ev.Path, Prior: ev.Path, Target: ev.Path})
			}
			continue
		}
		if !reviewedRename && !automaticRename && !ownedManifests[ev.Path] && verifiedMD5[ev.Path] == nil {
			continue
		}
		switch strings.ToLower(filepath.Ext(ev.Path)) {
		case ".ffp":
			if item.AutoFFP {
				continue
			}
			data, err := renderRenameFFP(item, ev, outputs, true)
			if err != nil {
				return "", fmt.Errorf("cannot update checksum manifest %s: %w", filepath.Base(ev.Path), err)
			}
			if hashBytes(data) == ev.SHA256 && e.Mode == Write {
				continue
			}
			fingerprints[ev.Path] = data
		case ".md5":
			if slices.Contains(removedPaths, ev.Path) || (!item.CleanupMD5 && !automaticRename && !ownedManifests[ev.Path] && verifiedMD5[ev.Path] == nil) {
				continue
			}
			plan := verifiedMD5[ev.Path]
			if plan == nil {
				var err error
				plan, err = planRenameMD5(item, ev.Path)
				if err != nil {
					return "", fmt.Errorf("cannot update checksum manifest %s: %w", filepath.Base(ev.Path), err)
				}
			}
			checksums[ev.Path] = plan
		default:
			continue
		}
		if e.Mode == Write {
			b.Outputs = append(b.Outputs, renameOutput{Source: ev.Path, Prior: ev.Path, Target: ev.Path})
		}
	}
	if err := e.addFFPOutputs(&b); err != nil {
		return "", err
	}
	b.CopyMetadataOnly = e.Mode == Copy && !namesMoving && item.FFP == nil && len(checksums) == 0 && len(fingerprints) == 0
	// Whole-file checksums describe the staged audio and companion outputs.
	slices.SortStableFunc(b.Outputs, func(a, c renameOutput) int {
		switch {
		case checksums[a.Source] != nil && checksums[c.Source] == nil:
			return 1
		case checksums[a.Source] == nil && checksums[c.Source] != nil:
			return -1
		default:
			return 0
		}
	})
	if err := b.preflight(e.store); err != nil {
		return "", err
	}
	if err := b.verifyFFPOutputs(); err != nil {
		return "", err
	}
	sourceHashes := make(map[string]string, len(item.Evidence))
	for _, ev := range item.Evidence {
		sourceHashes[ev.Path] = ev.SHA256
	}
	var lines []string
	for i := range b.Outputs {
		o := &b.Outputs[i]
		if !o.Remove || o.ManagedFFP {
			continue
		}
		if e.Mode == Copy && o.Prior == "" {
			owned, err := e.store.companionOutput(o.Target, sourceHashes[o.Source], "")
			if err != nil {
				return "", err
			}
			if owned {
				// Keep the absence check but do not journal a second removal.
				o.Remove = false
				o.omitted = true
				continue
			}
		}
		lines = append(lines, (manifestDecision{Path: o.Source, Stale: o.StaleManifest}).cleanupLine(item.Path, namesMoving))
	}
	var note notesEdit
	if !item.FFPOnly && item.NotesSignatureEnabled && item.AddNotesSignature {
		lines = append(lines, notesSignature)
	}
	if replacement, ok := fingerprints[notesTarget(item)]; len(lines) > 0 && ok {
		updated, err := appendNotesLines(replacement, lines...)
		if err != nil {
			return "", fmt.Errorf("cannot edit %s: %w", filepath.Base(notesTarget(item)), err)
		}
		fingerprints[notesTarget(item)] = updated
	} else if len(lines) > 0 {
		note = e.planNotesEdit(item, notesTarget(item), lines...)
		if note.replacement == nil && !note.alreadyPresent {
			return "", errors.New(note.Reason)
		}
		if note.replacement != nil && e.Mode == Write {
			b.Outputs = slices.Insert(b.Outputs, 0, renameOutput{Source: note.Source, Prior: note.Target, Target: note.Target})
			if err := b.preflight(e.store); err != nil {
				return "", err
			}
		}
	}
	tracks := make(map[string]catalog.Track, len(item.Tracks))
	for _, t := range item.Tracks {
		tracks[t.Path] = t
	}
	// Capture prior copy bytes while staging because the mixed MD5 output is
	// computed last and can make the batch eligible for whole-copy Undo.
	captureCopyState := e.Mode == Copy && (b.restoresCopyState() || item.FFP != nil || len(fingerprints) > 0 || len(checksums) > 0)
	var copyStateOnly []*renameOutput
	stageManifest := func(o *renameOutput, replacement []byte, sourceHash string) error {
		priorHash := o.Before
		if o.Prior == "" {
			priorHash = sourceHash
		}
		if e.Mode == Copy && hashBytes(replacement) != priorHash {
			b.RestoreCopy = true
		}
		return stageRenameManifest(o, replacement, sourceHash)
	}
	err = b.stage(func(o *renameOutput) error {
		t, audio := tracks[o.Source]
		if !audio {
			sourceHash := sourceHashes[o.Source]
			if o.ManagedFFP && !o.Remove {
				err := stageRenameManifest(o, item.FFP.Replacement, sourceHash)
				if err == nil && e.Mode == Copy && o.Before != o.After {
					b.RestoreCopy = true
				}
				return err
			}
			if replacement, ok := fingerprints[o.Source]; ok {
				authorized := automaticRename || item.AutomaticChecksums && embeddedFFPCompanion(o.Source)
				if !item.Reviewed && !authorized && hashBytes(replacement) != o.Before {
					return fmt.Errorf("updating FLAC fingerprints in %s requires approval; save and apply a review for the requested filenames", filepath.Base(o.Source))
				}
				return stageManifest(o, replacement, sourceHash)
			}
			if manifest := checksums[o.Source]; manifest != nil {
				replacement, err := manifest.replacement(b.Outputs)
				if err != nil {
					return fmt.Errorf("cannot update checksum manifest %s: %w", filepath.Base(o.Source), err)
				}
				automaticUpdate := item.AutomaticChecksums && (namesMoving || ownedManifests[o.Source] || verifiedMD5[o.Source] != nil)
				if !automaticUpdate && (!item.Reviewed || !item.CleanupMD5) && hashBytes(replacement) != o.Before {
					return fmt.Errorf("updating the reviewed manifest %s requires approval; select Clean up MD5 manifests and save the review", filepath.Base(o.Source))
				}
				return stageManifest(o, replacement, sourceHash)
			}
			if err := e.stageRenameCompanion(o, note, sourceHash, b.CopyMetadataOnly); err != nil {
				return err
			}
			if captureCopyState && o.Prior != "" && o.Before != o.After && !o.Companion {
				data, mode, err := readCompanion(o.Prior)
				if err != nil {
					return err
				}
				if hashBytes(data) != o.Before {
					return fmt.Errorf("companion changed before staging: %s", o.Prior)
				}
				o.Metadata, o.FileMode, o.Companion, o.SourceHash = data, mode, true, sourceHash
				copyStateOnly = append(copyStateOnly, o)
			}
			return nil
		}
		if t.Skip && e.Mode == Write {
			o.After = o.Before
			return nil
		}
		in, err := media.Inspect(o.Source)
		if err != nil {
			return err
		}
		if in.FileHash != sourceHashes[o.Source] {
			return fmt.Errorf("source changed while staging: %s", o.Source)
		}
		if !item.Reviewed && !t.Skip {
			for key, value := range t.Tags {
				if old := in.Tags[key]; old != "" && old != value {
					return fmt.Errorf("existing %s conflicts in %s", key, o.Source)
				}
			}
		}
		o.Metadata = in.Metadata
		if e.Mode == Copy {
			o.SourceHash = in.FileHash
		}
		copySource := o.Source
		if o.Prior != "" && e.Mode == Copy {
			prior, err := media.Inspect(o.Prior)
			if err != nil {
				return err
			}
			if prior.FileHash != o.Before {
				return fmt.Errorf("destination changed while staging: %s", o.Prior)
			}
			if prior.AudioHash != in.AudioHash {
				return fmt.Errorf("source audio differs from the existing copy for %s; use a new destination", o.Source)
			}
			if !item.Reviewed && !t.Skip {
				for key, value := range t.Tags {
					if old := prior.Tags[key]; old != "" && old != value {
						return fmt.Errorf("existing %s conflicts in %s; approve a review to replace it", key, o.Prior)
					}
				}
				in = prior
			}
			o.Metadata = prior.Metadata
			copySource = o.Prior
		}
		if t.Skip {
			if !captureCopyState || o.Prior == "" {
				o.Metadata = nil
			} else {
				copyStateOnly = append(copyStateOnly, o)
			}
			hash := in.FileHash
			if o.Prior != "" {
				hash = o.Before
			}
			return o.stageCopy(copySource, hash)
		}
		stageSource := o.Source
		if !item.Reviewed {
			stageSource = copySource
		}
		out, err := media.StageInspected(stageSource, o.Stage, in, t.Tags, item.Artwork, item.Reviewed, item.tagRemovals(t)...)
		o.After = out.FileHash
		return err
	})
	if err != nil {
		b.removeStages()
		return "", err
	}
	if !b.restoresCopyState() {
		// Even when filenames changed, Copy Undo normally restores tags
		// in place. Record that decision for recovery and batched Undo.
		b.CopyMetadataOnly = e.Mode == Copy
		for _, o := range copyStateOnly {
			o.Metadata, o.FileMode, o.Companion, o.SourceHash = nil, 0, false, ""
		}
	}
	if err := e.rememberManifestUndoInputs(&b, checksums, fingerprints); err != nil {
		b.removeStages()
		return "", err
	}
	return e.startRename(&b)
}

// rememberManifestUndoInputs records unchanged dependencies that have no file
// journal of their own. A prior copy may list different files than the source.
func (e *Engine) rememberManifestUndoInputs(b *renameBatch, checksums map[string]*renameMD5, fingerprints map[string][]byte) error {
	priors := make(map[string]renameOutput, len(b.Outputs))
	for _, o := range b.Outputs {
		if o.Prior != "" {
			priors[norm.NFC.String(o.Prior)] = o
		}
	}
	sourceEvidence := b.originalEvidence()
	for _, manifest := range b.Outputs {
		if manifest.Stage == "" && !manifest.Remove {
			continue
		}
		if manifest.Prior == "" {
			if !b.CopyMetadataOnly || !manifest.Remove || len(manifest.Metadata) == 0 {
				continue
			}
			manifest.Prior = manifest.Target
		}
		_, checksum := checksums[manifest.Source]
		checksum = checksum || (manifest.Remove && !manifest.ManagedFFP)
		_, fingerprint := fingerprints[manifest.Source]
		fingerprint = fingerprint || manifest.ManagedFFP
		if !checksum && !fingerprint {
			continue
		}
		recording := b.Item.Path
		if manifest.ManagedFFP && b.Mode == Copy {
			var err error
			recording, err = e.destination(recording)
			if err != nil {
				return err
			}
		}
		// Technical tables can refer to a previous filename. Guard every
		// unchanged track covered by the report even when a path is stale.
		if fingerprint && embeddedFFPCompanion(manifest.Source) {
			for _, o := range priors {
				if catalog.CanTag(o.Source) && o.Stage == "" && !o.Remove {
					if b.ManifestUndoInputs == nil {
						b.ManifestUndoInputs = make(map[string]string)
					}
					b.ManifestUndoInputs[o.Prior] = o.Before
				}
			}
		}
		legacyEncoding := fingerprint && !utf8.Valid(manifest.Metadata)
		for offset, raw := range ffpLines(string(manifest.Metadata), fingerprint && embeddedFFPCompanion(manifest.Source)) {
			line := strings.TrimSuffix(raw, "\r")
			var path string
			var ok bool
			if checksum {
				start, end, _, _, parsed := md5EntrySpans(line)
				if parsed {
					path, ok = md5LocalPath(manifest.Prior, line[start:end])
				}
			} else {
				if offset == 0 {
					line = strings.TrimPrefix(line, "\uFEFF")
				}
				trimmed := strings.TrimSpace(line)
				comment := strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";")
				if comment && !embeddedFFPCompanion(manifest.Source) {
					continue
				}
				if parts := ffpLine.FindStringSubmatchIndex(line); parts != nil {
					name, err := decodeFFPReference(line[parts[2]:parts[3]], legacyEncoding)
					if err != nil {
						return err
					}
					path, ok = localpath.FFPReference(recording, manifest.Prior, name, manifest.ManagedFFP)
					if comment {
						key := norm.NFC.String(path)
						_, prior := priors[key]
						_, source := sourceEvidence[key]
						ok = ok && (prior || (b.Mode == Write && source))
					}
				}
			}
			if !ok {
				continue
			}
			hash := ""
			if prior, found := priors[norm.NFC.String(path)]; found {
				if prior.Stage != "" || prior.Remove {
					continue
				}
				path, hash = prior.Prior, prior.Before
			} else if b.Mode == Write {
				hash = sourceEvidence[norm.NFC.String(path)].SHA256
			} else {
				if err := safePath(b.root(), path); err != nil {
					return err
				}
				var err error
				hash, err = e.store.known(path)
				if err != nil {
					return err
				}
				if hash == "" {
					if err := expectRenameHash(path, ""); err != nil {
						return fmt.Errorf("cannot verify prior checksum manifest reference: %w", err)
					}
				}
			}
			if hash == "" {
				continue
			}
			if b.ManifestUndoInputs == nil {
				b.ManifestUndoInputs = make(map[string]string)
			}
			b.ManifestUndoInputs[path] = hash
		}
	}
	return nil
}

func stageRenameManifest(o *renameOutput, replacement []byte, sourceHash string) error {
	if len(replacement) > maxCompanionBytes {
		return fmt.Errorf("cannot stage %s: %w", filepath.Base(o.Source), errManifestTooLarge)
	}
	path, want := o.Prior, o.Before
	if path == "" {
		if o.ManagedFFP && sourceHash == "" {
			o.Companion, o.FileMode = true, 0644
			o.After = hashBytes(replacement)
			return writeCompanionStage(o.Stage, replacement, o.FileMode)
		}
		path, want = o.Source, sourceHash
		if hashBytes(replacement) == want {
			return o.stageCopy(path, want)
		}
	}
	original, mode, err := readCompanion(path)
	if err != nil {
		return err
	}
	if hashBytes(original) != want {
		return fmt.Errorf("manifest changed before staging: %s", path)
	}
	o.Metadata, o.FileMode, o.Companion, o.SourceHash = original, mode, true, sourceHash
	o.After = hashBytes(replacement)
	return writeCompanionStage(o.Stage, replacement, mode)
}

func (e *Engine) stageRenameCompanion(o *renameOutput, note notesEdit, sourceHash string, copyMetadataOnly bool) error {
	if o.Remove {
		o.Companion, o.SourceHash = true, sourceHash
		path, want := o.Prior, o.Before
		if path == "" {
			if !copyMetadataOnly {
				return nil
			}
			// Undo restores the source MD5 into an ordinary new copy. Capture
			// its bytes here without publishing an invalid intermediate file.
			path, want = o.Source, sourceHash
		}
		data, mode, err := readCompanion(path)
		if err != nil {
			return err
		}
		if hashBytes(data) != want {
			return fmt.Errorf("manifest changed before staging: %s", path)
		}
		o.Metadata, o.FileMode = data, mode
		return nil
	}
	if o.Source == note.Source && note.replacement != nil {
		path := o.Prior
		if path == "" {
			path = o.Source
		}
		data, mode, err := readCompanion(path)
		if err != nil {
			return err
		}
		if hashBytes(data) != note.beforeHash {
			return fmt.Errorf("notes changed before staging: %s", path)
		}
		o.Metadata, o.FileMode, o.Companion, o.SourceHash = data, mode, true, sourceHash
		o.After = hashBytes(note.replacement)
		return writeCompanionStage(o.Stage, note.replacement, mode)
	}
	if o.Prior != "" && o.Before != sourceHash {
		preserved, err := e.store.companionOutput(o.Prior, sourceHash, o.Before)
		if err != nil {
			return err
		}
		if preserved {
			o.After = o.Before
			return nil
		}
	}
	return o.stageCopy(o.Source, sourceHash)
}

func (o *renameOutput) stageCopy(path, want string) error {
	if err := copyFile(path, o.Stage); err != nil {
		return err
	}
	hash, err := media.Hash(o.Stage)
	if err == nil && hash != want {
		return fmt.Errorf("source changed while staging: %s", path)
	}
	o.After = hash
	return err
}

func (b *renameBatch) stage(transform func(*renameOutput) error) error {
	for i := range b.Outputs {
		o := &b.Outputs[i]
		if o.omitted || b.Item.FFPOnly && !o.ManagedFFP {
			o.After = o.Before
			continue
		}
		if o.Remove {
			if err := transform(o); err != nil {
				return err
			}
			if o.Prior != "" {
				var err error
				o.Backup, err = reserveRenamePath(filepath.Dir(o.Prior), "rename-backup")
				if err != nil {
					return err
				}
			}
			continue
		}
		dir := filepath.Dir(o.Target)
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
		var err error
		o.Stage, err = reserveRenamePath(dir, "rename-stage")
		if err != nil {
			return err
		}
		if err = transform(o); err != nil {
			return err
		}
		if o.Prior == o.Target && o.Before == o.After {
			if err = os.Remove(o.Stage); err != nil && !os.IsNotExist(err) {
				return err
			}
			o.Stage = ""
			continue
		}
		o.AfterEvidence, err = catalog.Fingerprint(o.Stage)
		if err != nil {
			return err
		}
		if o.AfterEvidence.SHA256 != o.After {
			return fmt.Errorf("rename stage changed while preparing: %s", o.Stage)
		}
		o.AfterEvidence.Path = o.Target
		if err = media.SyncDirectory(dir); err != nil {
			return err
		}
		if o.Prior != "" {
			o.Backup, err = reserveRenamePath(filepath.Dir(o.Prior), "rename-backup")
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func (b *renameBatch) removeStages() {
	for _, o := range b.Outputs {
		if o.Stage != "" {
			_ = os.Remove(o.Stage)
		}
	}
}

func (e *Engine) startRename(b *renameBatch) (string, error) {
	// Staging can take a while. Do not publish any files until the entire
	// recording and every destination have been checked again.
	if _, err := e.checkRenameEvidence(b, b.originalEvidence()); err != nil {
		b.removeStages()
		return "", err
	}
	if err := b.verifyStages(); err != nil {
		b.removeStages()
		return "", err
	}
	if !b.Undo {
		b.Job = strconv.FormatInt(time.Now().UnixNano(), 10)
		b.Key = b.Job
	}
	if err := e.store.startRename(b); err != nil {
		b.removeStages()
		return "", err
	}
	if err := e.commitRename(b); err != nil {
		return b.Job, fmt.Errorf("rename job %s paused: %w; retry using the same source, mode and state directory", b.Job, err)
	}
	return b.Job, nil
}

func (b *renameBatch) verifyStages() error {
	tracked := make(map[string]renameOutput)
	for _, o := range b.Outputs {
		if o.Prior != "" {
			tracked[renamePathKey(o.Prior)] = o
			if err := expectRenameHash(o.Prior, o.Before); err != nil {
				return err
			}
		}
		if o.Stage != "" {
			if err := expectRenameHash(o.Stage, o.After); err != nil {
				return err
			}
		}
	}
	for _, o := range b.Outputs {
		if prior, ok := tracked[renamePathKey(o.Target)]; ok {
			// If the two spellings are distinct on this filesystem, check the
			// target separately so an unrelated file cannot slip through.
			from, err := os.Lstat(prior.Prior)
			if err != nil {
				return err
			}
			to, err := os.Lstat(o.Target)
			if err == nil && os.SameFile(from, to) {
				continue
			}
		}
		if err := expectRenameHash(o.Target, ""); err != nil {
			return fmt.Errorf("destination collision for %s: %w", o.Source, err)
		}
	}
	return nil
}

func renameHash(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	return hashOrMissing(path)
}

func expectRenameHash(path, want string) error {
	hash, err := renameHash(path)
	if err != nil {
		return err
	}
	if hash != want {
		return fmt.Errorf("file changed or destination is occupied: %s", path)
	}
	return nil
}

func (e *Engine) commitRename(b *renameBatch) error {
	if b.Phase == "committed" {
		return e.cleanupRename(b)
	}
	if err := b.checkPaths(); err != nil {
		return err
	}
	want, err := b.currentEvidence()
	if err != nil {
		return err
	}
	if b.Phase == "evacuating" {
		for _, o := range b.Outputs {
			if o.Backup == "" {
				continue
			}
			h, err := renameHash(o.Backup)
			if err != nil {
				return err
			}
			if h == o.Before {
				continue
			}
			if _, err = e.checkRenameEvidence(b, want); err != nil {
				return err
			}
			if err = expectRenameHash(o.Prior, o.Before); err != nil {
				return err
			}
			if err = media.MoveExclusive(o.Prior, o.Backup); err != nil {
				return err
			}
			if b.Mode == Write {
				delete(want, norm.NFC.String(o.Prior))
			}
		}
		b.Phase = "publishing"
		if err = e.store.updateRename(b); err != nil {
			return err
		}
	}
	for _, o := range b.Outputs {
		if o.Stage == "" {
			continue
		}
		h, err := renameHash(o.Stage)
		if err != nil {
			return err
		}
		if h == "" {
			continue
		}
		if _, err = e.checkRenameEvidence(b, want); err != nil {
			return err
		}
		if err = expectRenameHash(o.Stage, o.After); err != nil {
			return err
		}
		if o.ManagedFFP {
			if err := safePath(b.root(), o.Target); err != nil {
				return err
			}
			if err := checkFFPAbsent(o); err != nil {
				return err
			}
		}
		if err = media.MoveExclusive(o.Stage, o.Target); err != nil {
			return fmt.Errorf("publish destination for %s: %w", o.Source, err)
		}
		if b.Mode == Write {
			want[norm.NFC.String(o.Target)] = o.AfterEvidence
		}
	}
	fresh, err := e.checkRenameEvidence(b, want)
	if err != nil {
		return err
	}
	for _, o := range b.Outputs {
		if err := expectRenameHash(o.Target, o.After); err != nil {
			return err
		}
	}
	if err = e.store.finishRename(b, fresh); err != nil {
		return err
	}
	return e.cleanupRename(b)
}

func (b *renameBatch) checkPaths() error {
	for _, o := range b.Outputs {
		for _, path := range []string{o.Prior, o.Target, o.Backup, o.Stage} {
			if path == "" {
				continue
			}
			if err := safePath(b.root(), path); err != nil {
				return err
			}
		}
	}
	return nil
}

var errRenameBackupUnavailable = errors.New("rename backup is missing or changed")

// currentEvidence derives the only acceptable source state from the durable
// phase and the presence of verified stages and backups. The exclusive moves
// each change two names atomically, so a crash needs no guessed track mapping.
func (b *renameBatch) currentEvidence() (map[string]catalog.Evidence, error) {
	want := b.originalEvidence()
	for _, o := range b.Outputs {
		if o.Remove && b.Phase == "publishing" {
			if err := expectRenameHash(o.Target, ""); err != nil {
				return nil, err
			}
		}
		if o.Stage == "" && !o.Remove {
			if err := expectRenameHash(o.Target, o.After); err != nil {
				return nil, err
			}
			continue
		}
		if o.Backup != "" {
			h, err := renameHash(o.Backup)
			if err != nil {
				return nil, err
			}
			switch {
			case h == o.Before:
				if b.Mode == Write {
					delete(want, norm.NFC.String(o.Prior))
				}
				if b.Phase == "evacuating" {
					if err = expectRenameHash(o.Prior, ""); err != nil {
						return nil, err
					}
				}
			case h == "" && b.Phase == "evacuating":
				if err = expectRenameHash(o.Prior, o.Before); err != nil {
					return nil, err
				}
			default:
				return nil, fmt.Errorf("%w: %s", errRenameBackupUnavailable, o.Backup)
			}
		}
	}
	for _, o := range b.Outputs {
		if o.Stage == "" {
			continue
		}
		h, err := renameHash(o.Stage)
		if err != nil {
			return nil, err
		}
		switch {
		case h == o.After:
			if o.ManagedFFP && (o.Prior == "" || b.Phase == "publishing") {
				if err = checkFFPAbsent(o); err != nil {
					return nil, err
				}
			}
			if b.Phase == "publishing" {
				if err = expectRenameHash(o.Target, ""); err != nil {
					return nil, err
				}
			}
		case h == "" && b.Phase == "publishing":
			if err = expectRenameHash(o.Target, o.After); err != nil {
				return nil, err
			}
			if b.Mode == Write {
				want[norm.NFC.String(o.Target)] = o.AfterEvidence
			}
		default:
			return nil, fmt.Errorf("rename stage is missing or changed: %s", o.Stage)
		}
	}
	return want, nil
}

func (e *Engine) checkRenameEvidence(b *renameBatch, want map[string]catalog.Evidence) (catalog.Recording, error) {
	if b.Undo {
		for path, hash := range b.ManifestUndoInputs {
			if err := safePath(b.root(), path); err != nil {
				return catalog.Recording{}, err
			}
			if err := expectRenameHash(path, hash); err != nil {
				return catalog.Recording{}, fmt.Errorf("undo refused: file referenced by a checksum manifest changed: %w", err)
			}
		}
	}
	if b.Mode == Copy && b.Undo {
		return catalog.Recording{}, nil
	}
	if err := safePath(b.Source, b.Item.Path); err != nil {
		return catalog.Recording{}, err
	}
	fingerprint := e.strictFingerprint
	if fingerprint == nil {
		fingerprint = catalog.Fingerprint
	}
	fresh, err := e.DatePolicy().ValidateRenameInputs(b.Source, b.Item.Path, fingerprint)
	if err != nil {
		return fresh, err
	}
	if fresh.Status == "waiting" || len(fresh.Evidence) != len(want) {
		return fresh, errors.New("recording inputs changed during renaming")
	}
	for _, found := range fresh.Evidence {
		expected, ok := want[norm.NFC.String(found.Path)]
		if !ok || found.SHA256 != expected.SHA256 || found.Size != expected.Size || found.ModTime != expected.ModTime {
			return fresh, fmt.Errorf("recording input changed during renaming: %s", found.Path)
		}
	}
	return fresh, nil
}

func (e *Engine) cleanupRename(b *renameBatch) error {
	if err := b.checkPaths(); err != nil {
		return err
	}
	// Recovery can resume here after an interruption. Check new destinations
	// and expected absences too, before removing any remaining backups.
	for _, o := range b.Outputs {
		if err := expectRenameHash(o.Target, o.After); err != nil {
			return err
		}
	}
	for _, o := range b.Outputs {
		if o.Backup == "" {
			continue
		}
		h, err := renameHash(o.Backup)
		if err != nil {
			return err
		}
		if h == "" {
			continue
		}
		if h != o.Before {
			return fmt.Errorf("rename backup changed before cleanup: %s", o.Backup)
		}
		if err = media.Remove(o.Backup); err != nil {
			return err
		}
	}
	completion := string(b.Mode) + "|" + b.Destination + "|" + b.Item.ID
	if b.Mode == Write && b.Source == e.Source && e.Mode == Write {
		completion = e.completionKey(b.Item.ID)
	}
	return e.store.completeRename(b, completion)
}

// resumeRenames runs with both writer locks held. Pending work for a different
// source or destination stays available to the original command.
func (e *Engine) resumeRenames(job string, recordingIDs ...string) (map[string]renameBatch, error) {
	pending, err := e.store.pendingRenames(e.Source, e.Destination, e.Mode, job)
	if err != nil {
		return nil, err
	}
	completed := make(map[string]renameBatch)
	selected := make(map[string]bool, len(recordingIDs))
	for _, id := range recordingIDs {
		selected[id] = true
	}
	dirty := false
	for _, b := range pending {
		if len(selected) > 0 && !selected[b.Item.ID] {
			continue
		}
		if !dirty {
			e.invalidateLibrary()
			defer e.invalidateLibrary()
			dirty = true
		}
		if err := e.commitRename(&b); err != nil {
			if e.recoveryErrors == nil {
				e.recoveryErrors = make(map[string]error)
			}
			e.recoveryErrors[b.Key] = err
			return completed, fmt.Errorf("resume rename job %s: %w", b.Job, err)
		}
		delete(e.recoveryErrors, b.Key)
		if !b.Undo {
			completed[b.Item.ID] = b
		}
	}
	return completed, nil
}

func (e *Engine) undoRename(job, source, path string, files []FileJournal) error {
	id := ""
	if err := e.store.db.QueryRow("SELECT recording FROM jobs WHERE id=?", job).Scan(&id); err != nil {
		return err
	}
	base, err := catalog.ScanRecording(source, path)
	if err != nil {
		return err
	}
	if base.ID != id {
		return errors.New("recording path changed before undo")
	}
	b := renameBatch{Key: "undo-" + job, Job: job, Source: source, Mode: Write, Undo: true, Item: Item{Recording: base}, Phase: "evacuating"}
	b.ManifestUndoInputs, err = e.store.manifestUndoInputs(job)
	if err != nil {
		return err
	}
	originals := make(map[string]FileJournal)
	for _, f := range files {
		if f.Status != "committed" || !f.Companion && len(f.Metadata) == 0 {
			continue
		}
		if err := expectRenameHash(f.Target, f.AfterHash); err != nil {
			return fmt.Errorf("undo refused: external edit or later job: %w", err)
		}
		later, err := e.store.laterOutput(f.Target, f.ID)
		if err != nil {
			return err
		}
		if later {
			return fmt.Errorf("undo refused: later job changed %s", f.Target)
		}
		prior := f.Target
		if f.Companion && f.AfterHash == "" {
			prior = ""
		}
		remove := f.Companion && f.BeforeHash == ""
		b.Outputs = append(b.Outputs, renameOutput{Source: f.Target, Prior: prior, Target: f.Source, Remove: remove})
		originals[f.Target] = f
	}
	if len(b.Outputs) == 0 {
		return nil
	}
	if err = b.preflight(e.store); err != nil {
		return err
	}
	return e.stageRenameUndo(&b, originals)
}

func (e *Engine) undoCopyRename(job, source, destination string, priors map[string]string, files []FileJournal) error {
	var item Item
	if err := e.store.db.QueryRow("SELECT recording FROM jobs WHERE id=?", job).Scan(&item.ID); err != nil {
		return err
	}
	b := renameBatch{Key: "undo-" + job, Job: job, Source: source, Destination: destination, Mode: Copy, Undo: true, Item: item, Phase: "evacuating"}
	var err error
	b.ManifestUndoInputs, err = e.store.manifestUndoInputs(job)
	if err != nil {
		return err
	}
	originals := make(map[string]FileJournal)
	for _, f := range files {
		if f.Status != "committed" {
			continue
		}
		target, ok := priors[f.Target]
		if !ok {
			return fmt.Errorf("original copy path missing in history for %s", f.Target)
		}
		if err := expectRenameHash(f.Target, f.AfterHash); err != nil {
			return fmt.Errorf("undo refused: external edit or later job: %w", err)
		}
		later, err := e.store.laterOutput(f.Target, f.ID)
		if err != nil {
			return err
		}
		if later {
			return fmt.Errorf("undo refused: later job changed %s", f.Target)
		}
		current := f.Target
		if f.AfterHash == "" {
			current = ""
		}
		remove := target == ""
		if remove {
			target = f.Target
		}
		b.Outputs = append(b.Outputs, renameOutput{Source: f.Source, Prior: current, Target: target, Remove: remove})
		originals[f.Source] = f
	}
	if len(b.Outputs) == 0 {
		return nil
	}
	if err := b.preflight(e.store); err != nil {
		return err
	}
	return e.stageRenameUndo(&b, originals)
}

func (e *Engine) stageRenameUndo(b *renameBatch, originals map[string]FileJournal) error {
	err := b.stage(func(o *renameOutput) error {
		if o.Remove {
			return nil
		}
		f := originals[o.Source]
		if b.Mode == Copy && o.Prior == o.Target && !f.Companion && len(f.Metadata) == 0 {
			// Plain mirrors and excluded tracks have no tag changes to undo.
			o.After = o.Before
			return nil
		}
		if f.Companion {
			o.After = hashBytes(f.Metadata)
			if o.After != f.BeforeHash {
				return errors.New("original companion contents do not match the journal")
			}
			return writeCompanionStage(o.Stage, f.Metadata, f.Mode)
		}
		restored, err := media.StageRestore(o.Prior, o.Stage, f.Metadata)
		if err != nil {
			return err
		}
		o.After = restored.FileHash
		if o.After != f.BeforeHash {
			return fmt.Errorf("original file contents do not match history: %s", f.Source)
		}
		return nil
	})
	if err != nil {
		b.removeStages()
		return err
	}
	_, err = e.startRename(b)
	return err
}

func (b *renameBatch) originalEvidence() map[string]catalog.Evidence {
	want := make(map[string]catalog.Evidence, len(b.Item.Evidence))
	for _, ev := range b.Item.Evidence {
		want[norm.NFC.String(ev.Path)] = ev
	}
	return want
}

func (e *Engine) matchesPendingRename(job pendingRename) bool {
	return e.Source == job.source && e.Mode != DryRun && e.Mode == job.mode && (job.mode != Copy || e.Destination == job.destination)
}

func (e *Engine) pendingRecoveryMessage(pending []pendingRename) string {
	if len(pending) == 0 {
		return ""
	}
	var message strings.Builder
	for _, job := range pending {
		fmt.Fprintf(&message, "Job %s (%s) is pending. ", job.job, job.summary)
		mode := "Write mode"
		if job.mode == Copy {
			mode = fmt.Sprintf("Copy mode with destination %s", job.destination)
		}
		if e.matchesPendingRename(job) {
			fmt.Fprintf(&message, "Track Tagger retries recovery in this %s session. ", mode)
		} else {
			fmt.Fprintf(&message, "Restart Track Tagger in %s using source %s and state directory %s. ", mode, job.source, e.State)
		}
		if err := e.recoveryErrors[job.key]; err != nil {
			fmt.Fprintf(&message, "The last recovery attempt failed (%s). ", err)
			if errors.Is(err, errRenameBackupUnavailable) {
				message.WriteString("Recovery needs the original temporary backup at the reported path. If you no longer have it, keep the recording and state directory and contact support with the job ID. ")
			}
		}
	}
	message.WriteString("Leave temporary files in place and close any player or editor using the recording. If recovery remains blocked, check Show details in the Windows launcher or the terminal running Track Tagger.")
	return message.String()
}

func (e *Engine) pendingReviewRecoveryMessage(pending []pendingRename) string {
	message := e.pendingRecoveryMessage(pending)
	if message != "" {
		message += " Reopen the recording after recovery to save your review."
	}
	return message
}

// RecoverRenames resumes journaled moves before a writable scan or watch tries
// to discover recordings whose original names have been moved aside.
func (e *Engine) RecoverRenames() error {
	if e.Mode == DryRun {
		return nil
	}
	e.validationMu.Lock()
	defer e.validationMu.Unlock()
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.OpenStorage(); err != nil {
		return err
	}
	batches, err := e.store.pendingRenames(e.Source, e.Destination, e.Mode, "")
	if err != nil || len(batches) == 0 {
		return err
	}
	unlock, err := e.store.acquire()
	if err != nil {
		return err
	}
	defer unlock()
	_, err = e.resumeRenames("")
	return err
}
