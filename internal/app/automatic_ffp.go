package app

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"track-tagger/internal/catalog"
	"track-tagger/internal/media"
)

// FFPPlan records the approved standalone fingerprint action and source
// evidence. Replacement is computed again from the current inputs at apply.
type FFPPlan struct {
	Action      string            `json:"action"`
	Path        string            `json:"path"`
	Target      string            `json:"target"`
	Original    string            `json:"original,omitempty"`
	Before      string            `json:"before,omitempty"`
	SHA256      string            `json:"sha256,omitempty"`
	Conflict    string            `json:"conflict,omitempty"`
	Remove      map[string]string `json:"remove,omitempty"`
	RemoveOwned map[string]string `json:"remove_owned,omitempty"`
	Replacement []byte            `json:"-"`
}

func validateFFPPlan(expected, actual *FFPPlan) error {
	if expected == nil && actual == nil {
		return nil
	}
	if expected == nil || actual == nil ||
		expected.Action != actual.Action || expected.Path != actual.Path || expected.Target != actual.Target ||
		expected.Original != actual.Original || expected.Before != actual.Before ||
		expected.Conflict != actual.Conflict || !maps.Equal(expected.Remove, actual.Remove) ||
		!maps.Equal(expected.RemoveOwned, actual.RemoveOwned) ||
		(expected.SHA256 != "" && expected.SHA256 != actual.SHA256) {
		return errors.New("the standalone FLAC fingerprint plan changed; refresh the recording and approve the current plan")
	}
	return nil
}

type ffpValidation uint8

// An unsupported FLAC cannot be fixed by approving a replacement manifest.
type ffpVerificationHeaderError struct{ error }

const (
	ffpBrowse ffpValidation = iota // Header-only browse using cached file evidence.
	ffpScan                        // Scan with fresh hashes and verify newly built fingerprints.
	ffpStrict                      // Verify matching existing fingerprints before approval or apply.
)

func (e *Engine) planFFP(item Item, outputs []renameOutput, approveConflicts bool, validation ffpValidation) (*FFPPlan, error) {
	if !item.AutoFFP || e.DisableAutoFFP || item.PlaybackOnly || item.NoShowNotes {
		return nil, nil
	}
	strict := validation != ffpBrowse
	item.pcmProofs = &e.pcmProofs
	accepted := slices.DeleteFunc(slices.Clone(item.Tracks), func(track catalog.Track) bool {
		return track.Skip || !catalog.CanTag(track.Path)
	})
	if len(accepted) == 0 {
		return nil, nil
	}
	manifests := slices.DeleteFunc(slices.Clone(item.Evidence), func(ev catalog.Evidence) bool {
		return !strings.EqualFold(filepath.Ext(ev.Path), ".ffp")
	})
	slices.SortFunc(manifests, func(a, b catalog.Evidence) int { return strings.Compare(a.Path, b.Path) })
	canonical := filepath.Join(item.Path, filepath.Base(item.Path)+".ffp")
	plan := &FFPPlan{Action: "Create", Path: canonical}
	var retained catalog.Evidence
	switch len(manifests) {
	case 0:
	case 1:
		retained = manifests[0]
	default:
		var names []string
		plan.Remove = make(map[string]string, len(manifests))
		for _, ev := range manifests {
			name, err := filepath.Rel(item.Path, ev.Path)
			if err != nil {
				return nil, err
			}
			names = append(names, name)
			if retained.Path == "" && renamePathKey(ev.Path) == renamePathKey(canonical) {
				retained = ev
			} else {
				plan.Remove[ev.Path] = ev.SHA256
			}
		}
		plan.Action = "Rebuild"
		plan.Conflict = fmt.Sprintf("Multiple standalone FLAC fingerprint files compete: %s", strings.Join(names, ", "))
	}
	if retained.Path != "" {
		plan.Path, plan.Original = retained.Path, retained.SHA256
	}
	var copyConflict string
	if strings.HasPrefix(filepath.Base(plan.Path), catalog.ReservedFilePrefix) {
		return nil, fmt.Errorf("cannot create fingerprint file %s because its name is reserved for recovery files; rename the recording folder or provide a standalone .ffp with a different name", filepath.Base(plan.Path))
	}
	var err error
	plan.Target, err = e.destination(plan.Path)
	if err != nil {
		return nil, err
	}
	if e.Mode == Copy && e.store != nil {
		plan.Before, err = e.copyFFPBefore(plan.Target, strict)
		if err != nil {
			return nil, err
		}
		copyConflict, err = e.planPriorCopyFFPs(item, plan, canonical, strict)
		if err != nil {
			return nil, err
		}
	}
	targets := make(map[string]string, len(outputs))
	for _, output := range outputs {
		targets[output.Source] = output.Target
	}
	root, err := e.destination(item.Path)
	if err != nil {
		return nil, err
	}
	references := make(map[string]string, len(accepted))
	seen := make(map[string]bool, len(accepted))
	var audioOutputs []renameOutput
	for _, track := range accepted {
		target := targets[track.Path]
		if target == "" {
			target, err = e.destination(item.renameDestination(track.Path, track))
			if err != nil {
				return nil, err
			}
		}
		relative, err := filepath.Rel(filepath.Dir(plan.Target), target)
		if err != nil {
			return nil, err
		}
		reference := filepath.ToSlash(relative)
		key := renamePathKey(reference)
		if !inside(root, target) || strings.ContainsAny(reference, ":\\\r\n\x00") ||
			!utf8.ValidString(reference) || strings.TrimSpace(reference) != reference ||
			strings.HasPrefix(reference, "#") || strings.HasPrefix(reference, ";") || seen[key] {
			return nil, fmt.Errorf("cannot represent %q as an unambiguous fingerprint path in %s", reference, filepath.Base(plan.Target))
		}
		seen[key], references[track.Path] = true, reference
		audioOutputs = append(audioOutputs, renameOutput{Source: track.Path, Target: target})
	}
	oldFingerprints := make(map[string][16]byte)
	if retained.Path != "" && plan.Conflict == "" {
		original, err := readFFPEvidence(item, retained)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", filepath.Base(retained.Path), err)
		}
		rewritten, checkErr := rewriteFFPLinesWithPolicy(item, retained.Path, original, audioOutputs, nil, strict, false, true, oldFingerprints)
		var headerErr ffpVerificationHeaderError
		switch {
		case errors.As(checkErr, &headerErr):
			return nil, fmt.Errorf("verify %s: %w", filepath.Base(retained.Path), checkErr)
		case checkErr != nil:
			plan.Action = "Rebuild"
			plan.Conflict = fmt.Sprintf("FLAC fingerprint file %s: %v", filepath.Base(retained.Path), checkErr)
			// The approved revision supersedes the old track list. The file
			// remains separate evidence and its original hash is still required.
			oldFingerprints = nil
		case len(oldFingerprints) != len(accepted):
			plan.Action = "Rebuild"
		default:
			if validation == ffpStrict {
				for _, ev := range item.Evidence {
					expected, ok := oldFingerprints[ev.Path]
					if !ok {
						continue
					}
					// The strict rewrite compared the freshly read encoded bytes
					// with this same SHA256 before recording the independent digest.
					if err := item.pcmProofs.verify(ev.Path, pcmProof{fileSHA256: ev.SHA256, pcmMD5: expected}); err != nil {
						return nil, fmt.Errorf("verify FLAC audio for %s: %w", filepath.Base(ev.Path), err)
					}
				}
			}
			hash := hashBytes(rewritten)
			plan.Action, plan.Replacement, plan.SHA256 = "Update filenames", rewritten, hash
			if copyConflict != "" {
				plan.Conflict = copyConflict
				if !approveConflicts {
					plan.Action = ""
					return plan, errors.New(plan.Conflict)
				}
				if hash == plan.Original {
					plan.Action = "Copy"
				}
				return plan, nil
			}
			if hash == plan.Original && (plan.Before == "" || plan.Before == hash) {
				return nil, nil
			}
			if plan.Before == hash {
				// Copy must still route through verified staging so a changed
				// source manifest cannot replace the owned, already correct one.
				plan.Action = "Keep"
			}
			return plan, nil
		}
	}
	if copyConflict != "" {
		if plan.Conflict == "" {
			plan.Conflict = copyConflict
		} else {
			plan.Conflict += ". " + copyConflict
		}
	}
	if plan.Conflict != "" && !approveConflicts {
		plan.Action = ""
		return plan, errors.New(plan.Conflict)
	}
	if len(plan.Remove) > 0 && strict {
		for _, ev := range manifests {
			if _, err := readFFPEvidence(item, ev); err != nil {
				return nil, fmt.Errorf("verify %s: %w", filepath.Base(ev.Path), err)
			}
		}
	}
	if plan.Before != "" {
		plan.Action = "Rebuild"
	}
	plan.Replacement, err = buildFFP(item, audioOutputs, references, oldFingerprints, strict)
	if err != nil {
		return nil, err
	}
	if plan.Replacement != nil {
		plan.SHA256 = hashBytes(plan.Replacement)
	}
	if plan.Before != "" && plan.Before == plan.SHA256 && len(plan.Remove) == 0 && len(plan.RemoveOwned) == 0 {
		if plan.Original == "" {
			return nil, nil
		}
		if plan.Conflict == "" {
			plan.Action = "Keep"
		}
	}
	return plan, nil
}

func (e *Engine) planPriorCopyFFPs(item Item, plan *FFPPlan, canonical string, strict bool) (string, error) {
	root, err := e.destination(item.Path)
	if err != nil {
		return "", err
	}
	previous, err := e.store.copyFingerprintTargets(item.ID, root)
	if err != nil {
		return "", err
	}
	current := map[string]string{renamePathKey(plan.Target): plan.Target}
	for source := range plan.Remove {
		target, err := e.destination(source)
		if err != nil {
			return "", err
		}
		current[renamePathKey(target)] = target
	}
	canonicalTarget := filepath.Join(root, filepath.Base(canonical))
	if current[renamePathKey(canonicalTarget)] == "" && !slices.ContainsFunc(previous, func(target string) bool {
		return renamePathKey(target) == renamePathKey(canonicalTarget)
	}) {
		before, err := e.copyFFPBefore(canonicalTarget, strict)
		if err != nil {
			return "", err
		}
		if before != "" {
			return "", fmt.Errorf("destination fingerprint competes with the source: %s", canonicalTarget)
		}
	}
	var names []string
	for _, target := range previous {
		if current[renamePathKey(target)] == target {
			continue
		}
		if err := safePath(root, target); err != nil {
			return "", err
		}
		before, err := e.copyFFPBefore(target, strict)
		if err != nil {
			return "", err
		}
		if before == "" {
			continue
		}
		if alias := current[renamePathKey(target)]; alias != "" {
			return "", fmt.Errorf("case or Unicode collision between destination fingerprints %s and %s", target, alias)
		}
		if plan.RemoveOwned == nil {
			plan.RemoveOwned = make(map[string]string)
		}
		plan.RemoveOwned[target] = before
		name, err := filepath.Rel(root, target)
		if err != nil {
			return "", err
		}
		names = append(names, name)
	}
	if len(names) == 0 {
		return "", nil
	}
	return fmt.Sprintf("Fingerprint output %s replaces prior copy fingerprints: %s", filepath.Base(plan.Target), strings.Join(names, ", ")), nil
}

func (e *Engine) copyFFPBefore(target string, strict bool) (string, error) {
	if strict {
		return e.targetAllowed(target)
	}
	ev, err := e.outputCache.FingerprintStamped(target)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	known, err := e.store.known(target)
	if err != nil {
		return "", err
	}
	if known == "" || known != ev.SHA256 {
		return "", fmt.Errorf("destination collision or external edit: %s", target)
	}
	return known, nil
}

func buildFFP(item Item, outputs []renameOutput, references map[string]string, old map[string][16]byte, strict bool) ([]byte, error) {
	hashes := make(map[string]string, len(item.Evidence))
	for _, ev := range item.Evidence {
		hashes[ev.Path] = ev.SHA256
	}
	var data strings.Builder
	hasMissingChecksum := false
	for _, output := range outputs {
		if err := safePath(item.Path, output.Source); err != nil {
			return nil, err
		}

		var checksum [16]byte
		var err error
		if strict {
			var expected *[16]byte
			if prior, ok := old[output.Source]; ok {
				expected = &prior
			}
			checksum, err = item.pcmProofs.checksum(output.Source, hashes[output.Source], expected)
		} else {
			var info media.Info
			info, err = media.InspectMetadata(output.Source)
			if err == nil {
				checksum = [16]byte(info.Metadata[26:42])
				hasMissingChecksum = hasMissingChecksum || checksum == ([16]byte{})
			}
		}
		if err != nil {
			return nil, fmt.Errorf("verify FLAC audio for %s: %w", filepath.Base(output.Source), err)
		}
		fmt.Fprintf(&data, "%s:%x\n", references[output.Source], checksum)
		if data.Len() > maxCompanionBytes {
			return nil, errManifestTooLarge
		}
	}
	if hasMissingChecksum {
		return nil, nil
	}
	return []byte(data.String()), nil
}
