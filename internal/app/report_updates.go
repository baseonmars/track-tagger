package app

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"track-tagger/internal/catalog"
)

type reportInput struct {
	data         []byte
	before       string
	aliases      map[string]string
	retireReport bool
}

// An owned copy can contain a signature, cleanup log or earlier renames.
// Build on it while its source revision still matches.
func (e *Engine) reportInput(item Item, ev catalog.Evidence, outputs []renameOutput) (reportInput, error) {
	original, err := readEmbeddedFFP(item, ev)
	if err != nil {
		return reportInput{}, err
	}
	input := reportInput{data: original, before: ev.SHA256}
	if e.Mode != Copy || e.store == nil {
		return input, nil
	}
	target, err := e.destination(ev.Path)
	if err != nil {
		return reportInput{}, err
	}
	hash, err := e.targetAllowed(target)
	if err != nil || hash == "" || hash == ev.SHA256 {
		return input, err
	}
	prior, _, err := readCompanion(target)
	if err != nil {
		return reportInput{}, err
	}
	if hashBytes(prior) != hash {
		return reportInput{}, fmt.Errorf("destination notes changed during validation")
	}
	current, err := e.store.companionOutput(target, ev.SHA256, hash)
	if err != nil {
		return reportInput{}, err
	}
	input.before = hash
	if !current {
		input.retireReport = hasEmbeddedFingerprint(prior) || hasShntoolReport(prior)
		return input, nil
	}
	input.data = prior
	input.aliases = make(map[string]string)
	for _, o := range outputs {
		if o.Prior != "" {
			input.aliases[o.Source] = filepath.Join(filepath.Dir(o.Source), filepath.Base(o.Prior))
		}
	}
	return input, nil
}

// planReportUpdates returns final report bytes keyed by original path.
// Signature and MD5 cleanup lines are appended once, after report changes.
func (e *Engine) planReportUpdates(item Item, outputs []renameOutput, strict bool) (map[string][]byte, error) {
	updates := make(map[string][]byte)
	if item.FFPOnly || item.PlaybackOnly || item.NoShowNotes {
		return updates, nil
	}
	if outputs == nil && (e.Mode != Copy || e.store != nil) {
		var err error
		outputs, _, err = e.renameOutputs(item, true)
		if err != nil {
			return nil, err
		}
	}
	if !item.RenameFiles && !renameMovesAudio(item, outputs) {
		return updates, nil
	}
	var shntool, ffp []byte
	var shntoolPath, ffpPath string
	var standalone []catalog.Evidence
	if item.FFP != nil {
		ffp, ffpPath = item.FFP.Replacement, item.FFP.Path
	}
	for _, ev := range item.Evidence {
		if strings.EqualFold(filepath.Ext(ev.Path), ".ffp") {
			standalone = append(standalone, ev)
		}
		if !slices.Contains(item.TechnicalReports, ev.Path) {
			continue
		}
		input, err := e.reportInput(item, ev, outputs)
		if err != nil {
			return nil, fmt.Errorf("cannot check %s: %w", filepath.Base(ev.Path), err)
		}
		if hasEmbeddedFingerprint(input.data) {
			continue
		}
		data, err := rewriteShntoolReport(input.data, ev.Path, item, outputs)
		if err != nil {
			return nil, fmt.Errorf("cannot update %s: %w", filepath.Base(ev.Path), err)
		}
		if data == nil {
			continue
		}
		if shntoolPath != "" {
			return nil, fmt.Errorf("multiple shntool reports cannot be matched to a single recording")
		}
		shntool, shntoolPath = data, ev.Path
		if hashBytes(data) != input.before {
			updates[ev.Path] = data
		}
	}
	for _, ev := range item.Evidence {
		if !embeddedFFPCompanion(ev.Path) || ev.Path == shntoolPath {
			continue
		}
		input, err := e.reportInput(item, ev, outputs)
		if err != nil {
			return nil, fmt.Errorf("cannot check %s: %w", filepath.Base(ev.Path), err)
		}
		data, err := rewriteFFPLines(item, ev.Path, input.data, outputs, input.aliases, strict, true, nil)
		if err != nil {
			return nil, fmt.Errorf("cannot update fingerprints in %s: %w", filepath.Base(ev.Path), err)
		}
		hasFFP := data != nil
		if !hasFFP {
			data = input.data
		} else if ffpPath == "" && len(standalone) > 1 {
			return nil, fmt.Errorf("multiple .ffp files cannot be matched to the fingerprints in %s", filepath.Base(ev.Path))
		} else if ffpPath == "" && len(standalone) == 1 {
			ffpPath = standalone[0].Path
			ffp, err = renderRenameFFP(item, standalone[0], outputs, strict)
			if err != nil {
				return nil, fmt.Errorf("cannot verify %s: %w", filepath.Base(ffpPath), err)
			}
		}
		updated, err := syncEmbeddedReports(data, ev.Path, item, outputs, shntool, ffp, ffpPath, shntoolPath)
		if err != nil {
			return nil, fmt.Errorf("cannot update reports in %s: %w", filepath.Base(ev.Path), err)
		}
		if updated != nil {
			data = updated
		}
		if (hasFFP || updated != nil || input.retireReport) && hashBytes(data) != input.before {
			updates[ev.Path] = data
		}
	}
	return updates, nil
}
