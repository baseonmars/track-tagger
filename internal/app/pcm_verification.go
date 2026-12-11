package app

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"track-tagger/internal/media"
)

type pcmProof struct {
	fileSHA256            string
	pcmMD5                [16]byte
	requireHeaderChecksum bool
}

// A fresh whole-file hash binds each cache hit to the exact bytes decoded
// earlier. Reconciliation and strict apply can share that decoding work.
type pcmVerificationCache struct {
	mu       sync.Mutex
	verified map[pcmProof]struct{}
}

func verifyStaleFLAC(item Item, path, fileSHA256 string, fingerprints *map[string][16]byte) error {
	if !strings.EqualFold(filepath.Ext(path), ".flac") {
		return fmt.Errorf("only FLAC files with an independent fingerprint can recover a stale checksum")
	}
	if *fingerprints == nil {
		byPath := make(map[string][16]byte)
		for _, ev := range item.Evidence {
			if strings.EqualFold(filepath.Ext(ev.Path), ".ffp") {
				if _, err := readRenameFFP(item, ev, nil, false, byPath); err != nil {
					return fmt.Errorf("verify %s: %w", filepath.Base(ev.Path), err)
				}
			}
		}
		*fingerprints = byPath
	}
	expected, ok := (*fingerprints)[path]
	if !ok {
		return fmt.Errorf("no independent FFP entry for %s", filepath.Base(path))
	}
	return item.pcmProofs.verify(path, pcmProof{fileSHA256: fileSHA256, pcmMD5: expected, requireHeaderChecksum: true})
}

// The caller must have freshly checked that the local file matches the encoded SHA256.
func (cache *pcmVerificationCache) verify(path string, proof pcmProof) error {
	if cache != nil {
		cache.mu.Lock()
		_, verified := cache.verified[proof]
		cache.mu.Unlock()
		if verified {
			return nil
		}
	}
	var err error
	if proof.requireHeaderChecksum {
		err = media.VerifyPCMChecksum(path, proof.pcmMD5, proof.fileSHA256)
	} else {
		_, err = media.VerifiedPCMChecksum(path, proof.fileSHA256, &proof.pcmMD5)
	}
	if err != nil {
		return err
	}
	if cache != nil {
		cache.mu.Lock()
		defer cache.mu.Unlock()
		if cache.verified == nil || len(cache.verified) >= 4096 {
			cache.verified = make(map[pcmProof]struct{})
		}
		cache.verified[proof] = struct{}{}
	}
	return nil
}
