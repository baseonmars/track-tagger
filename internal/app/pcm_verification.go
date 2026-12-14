package app

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"track-tagger/internal/catalog"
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
	verified map[string]pcmProof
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

func (cache *pcmVerificationCache) lookup(sha string) (pcmProof, bool) {
	if cache == nil {
		return pcmProof{}, false
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	proof, ok := cache.verified[sha]
	return proof, ok
}

func (cache *pcmVerificationCache) remember(proof pcmProof) {
	if cache == nil {
		return
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.verified[proof.fileSHA256].requireHeaderChecksum {
		return
	}
	if cache.verified == nil || len(cache.verified) >= 4096 {
		cache.verified = make(map[string]pcmProof)
	}
	cache.verified[proof.fileSHA256] = proof
}

// Creating or rebuilding an FFP can start with evidence from an earlier plan.
// On a cache miss the decoder checks the full encoded hash as it reads.
func (cache *pcmVerificationCache) checksum(path, sha string, expected *[16]byte) ([16]byte, error) {
	if proof, ok := cache.lookup(sha); ok {
		current, err := catalog.Fingerprint(path)
		if err != nil {
			return [16]byte{}, err
		}
		if current.SHA256 != sha {
			return [16]byte{}, fmt.Errorf("encoded FLAC changed since scan")
		}
		if expected != nil && *expected != proof.pcmMD5 {
			return [16]byte{}, fmt.Errorf("decoded FLAC checksum differs from the independent fingerprint")
		}
		return proof.pcmMD5, nil
	}
	digest, err := media.VerifiedPCMChecksum(path, sha, expected)
	if err == nil {
		cache.remember(pcmProof{fileSHA256: sha, pcmMD5: digest})
	}
	return digest, err
}

// The caller must have freshly checked that the local file matches the encoded SHA256.
func (cache *pcmVerificationCache) verify(path string, proof pcmProof) error {
	if prior, ok := cache.lookup(proof.fileSHA256); ok && prior.pcmMD5 == proof.pcmMD5 &&
		(!proof.requireHeaderChecksum || prior.requireHeaderChecksum) {
		return nil
	}
	var err error
	if proof.requireHeaderChecksum {
		err = media.VerifyPCMChecksum(path, proof.pcmMD5, proof.fileSHA256)
	} else {
		_, err = media.VerifiedPCMChecksum(path, proof.fileSHA256, &proof.pcmMD5)
	}
	if err == nil {
		cache.remember(proof)
	}
	return err
}
