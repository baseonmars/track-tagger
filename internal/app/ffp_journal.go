package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"track-tagger/internal/media"
)

func (e *Engine) ffpOnlyOutputs(item Item) ([]renameOutput, error) {
	outputs := make([]renameOutput, 0, len(item.Tracks))
	for _, track := range item.Tracks {
		target := track.Path
		if e.Mode == Copy {
			ordinary, err := e.destination(track.Path)
			if err != nil {
				return nil, err
			}
			target, err = e.store.copyTarget(e.completionKey(item.ID), track.Path, ordinary)
			if err != nil {
				return nil, err
			}
			if target == "" {
				return nil, fmt.Errorf("completed copy has no owned output for %s", track.Path)
			}
		}
		outputs = append(outputs, renameOutput{Source: track.Path, Prior: target, Target: target})
	}
	return outputs, nil
}

func (e *Engine) applyFFPOnly(item Item, outputs []renameOutput) (string, error) {
	if item.FFP == nil {
		return "", nil
	}
	if item.FFP.Original != "" || (e.Mode != Copy && len(item.FFP.Remove) != 0) {
		return "", errors.New("the completed recording fingerprint plan no longer describes a missing source manifest")
	}
	if e.Mode == Copy {
		for _, o := range outputs {
			if err := safePath(e.Destination, o.Target); err != nil {
				return "", err
			}
			before, err := e.targetAllowed(o.Target)
			if err != nil {
				return "", err
			}
			if before == "" {
				return "", fmt.Errorf("completed copy output is missing: %s", o.Target)
			}
			src, err := media.Inspect(o.Source)
			if err != nil {
				return "", err
			}
			dst, err := media.Inspect(o.Target)
			if err != nil {
				return "", err
			}
			if dst.FileHash != before || src.AudioHash != dst.AudioHash {
				return "", fmt.Errorf("completed copy audio changed: %s", o.Target)
			}
		}
	}
	return e.applyRename(item, outputs, nil, nil)
}

func (e *Engine) addFFPOutputs(b *renameBatch) error {
	plan := b.Item.FFP
	if plan == nil {
		return nil
	}
	if plan.Action == "" || (plan.Conflict != "" && !b.Item.Reviewed) || len(plan.Replacement) == 0 || hashBytes(plan.Replacement) != plan.SHA256 {
		return errors.New("fingerprint manifest is unresolved or its replacement was not validated")
	}
	target, err := e.destination(plan.Path)
	if err != nil {
		return err
	}
	if target != plan.Target {
		return errors.New("fingerprint destination changed")
	}
	// Copy may already include the original as a plain companion. Replace
	// those outputs so only the verified plan can publish the manifest.
	b.Outputs = slices.DeleteFunc(b.Outputs, func(o renameOutput) bool {
		return o.Source == plan.Path || plan.Remove[o.Source] != ""
	})
	before := plan.Original
	if b.Mode == Copy {
		before = plan.Before
	}
	o := renameOutput{Source: plan.Path, Target: target, ManagedFFP: true}
	if before != "" {
		o.Prior = target
	}
	b.Outputs = append(b.Outputs, o)

	for _, ev := range b.Item.Evidence {
		want := plan.Remove[ev.Path]
		if want == "" {
			continue
		}
		if ev.SHA256 != want {
			return fmt.Errorf("competing fingerprint manifest changed: %s", ev.Path)
		}
		target, err := e.destination(ev.Path)
		if err != nil {
			return err
		}
		prior := target
		if b.Item.FFPOnly {
			// Backfill repairs only the missing canonical file. Competing
			// copy paths must still be absent from the approved prior job.
			prior = ""
		}
		b.Outputs = append(b.Outputs, renameOutput{Source: ev.Path, Prior: prior, Target: target, ManagedFFP: true, Remove: true})
	}
	for target := range plan.RemoveOwned {
		rel, err := filepath.Rel(e.Destination, target)
		if err != nil {
			return err
		}
		b.Outputs = append(b.Outputs, renameOutput{Source: filepath.Join(e.Source, rel), Prior: target, Target: target, ManagedFFP: true, Remove: true})
	}
	return nil
}

func (b *renameBatch) verifyFFPOutputs() error {
	plan := b.Item.FFP
	if plan == nil {
		return nil
	}
	for _, o := range b.Outputs {
		if b.Item.FFPOnly && !o.ManagedFFP && o.Before == "" {
			return fmt.Errorf("completed track is missing: %s", o.Target)
		}
		if !o.ManagedFFP {
			continue
		}
		if o.Remove {
			if before := plan.RemoveOwned[o.Target]; before != "" && o.Before != before {
				return fmt.Errorf("competing fingerprint destination changed while planning: %s", o.Target)
			}
			continue
		}
		before := plan.Original
		if b.Mode == Copy {
			before = plan.Before
		}
		if o.Before != before {
			return fmt.Errorf("fingerprint destination changed while planning: %s", o.Target)
		}
	}
	return nil
}

// Check aliases as well as the exact path before publishing a staged FFP.
// MoveExclusive separately enforces no replacement at the destination itself.
func checkFFPAbsent(o renameOutput) error {
	entries, err := os.ReadDir(filepath.Dir(o.Target))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if renamePathKey(entry.Name()) == renamePathKey(filepath.Base(o.Target)) {
			return fmt.Errorf("fingerprint destination appeared during publication: %s", filepath.Join(filepath.Dir(o.Target), entry.Name()))
		}
	}
	return nil
}
