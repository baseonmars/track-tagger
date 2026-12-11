package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"track-tagger/internal/media"
)

func hasSourceFFP(item Item) bool {
	for _, ev := range item.Evidence {
		if strings.EqualFold(filepath.Ext(ev.Path), ".ffp") {
			return true
		}
	}
	return false
}

// completedCopyFingerprint returns the canonical output when it has no
// corresponding source file. A reviewed Copy may have replaced competing
// source manifests with a newly generated canonical manifest.
func (e *Engine) completedCopyFingerprint(item Item) (target, known string, err error) {
	target, err = e.destination(filepath.Join(item.Path, filepath.Base(item.Path)+".ffp"))
	if err != nil {
		return "", "", err
	}
	known, err = e.store.known(target)
	if err != nil || !hasSourceFFP(item) {
		return target, known, err
	}
	if known != "" {
		generated, err := e.store.companionOutput(target, "", known)
		if generated || err != nil {
			return target, known, err
		}
	}
	return "", "", nil
}

// A matching completion already verified the recording and its owned outputs.
// Only a missing standalone fingerprint schedules work for that completion.
func (e *Engine) decorateFFP(item *Item, browse bool) error {
	if e.DisableAutoFFP {
		return nil
	}
	var outputs []renameOutput
	if item.Status == "completed" {
		if e.Mode == Copy {
			target, known, err := e.completedCopyFingerprint(*item)
			if err != nil || target == "" {
				return err
			}
			var hash string
			if browse {
				ev, err := e.outputCache.FingerprintStamped(target)
				if err != nil && !os.IsNotExist(err) {
					return err
				}
				hash = ev.SHA256
			} else {
				hash, err = media.Hash(target)
				if err != nil && !os.IsNotExist(err) {
					return err
				}
			}
			if hash != "" {
				if known != hash {
					return fmt.Errorf("destination collision or external edit: %s", target)
				}
				return nil
			}
		} else if hasSourceFFP(*item) {
			return nil
		}
		var err error
		outputs, err = e.ffpOnlyOutputs(*item)
		if err != nil {
			return err
		}
		item.AutoFFP, item.FFPOnly = true, true
	}
	if !item.AutoFFP {
		return nil
	}
	validation := ffpScan
	if browse {
		validation = ffpBrowse
	}
	plan, err := e.planFFP(*item, outputs, item.Reviewed, validation)
	item.FFP = plan
	if err != nil {
		return err
	}
	if item.FFPOnly && plan != nil {
		item.Status = "ready"
	}
	return nil
}

func (e *Engine) approvedFFPForDestination(expected *FFPPlan) (*FFPPlan, error) {
	if expected != nil && e.Mode == Copy && expected.Target == expected.Path {
		// A preview plan can be applied to a new Copy destination.
		mapped := *expected
		target, err := e.destination(expected.Path)
		if err != nil {
			return nil, err
		}
		mapped.Target = target
		expected = &mapped
	}
	return expected, nil
}

func (e *Engine) checkApprovedFFP(expected, actual *FFPPlan) error {
	expected, err := e.approvedFFPForDestination(expected)
	if err != nil {
		return err
	}
	return validateFFPPlan(expected, actual)
}
