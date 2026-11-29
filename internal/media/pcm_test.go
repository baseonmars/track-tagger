package media

import (
	"bytes"
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	flac "github.com/mewkiz/flac"
	"github.com/mewkiz/flac/frame"
	"github.com/mewkiz/flac/meta"
)

func TestVerifyPCMChecksum(t *testing.T) {
	source := filepath.Join("..", "..", "tests", "testdata", "tone.flac")
	original, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	// Independent decode of the mono 16-bit sine wave.
	raw, err := hex.DecodeString("4486c1ce3fcbea73ee2293a29fb9e716")
	if err != nil {
		t.Fatal(err)
	}
	expected := [md5.Size]byte(raw)

	for _, tc := range []struct {
		name   string
		edit   func([]byte) []byte
		errMsg string
	}{
		{name: "valid"},
		{name: "forged fingerprint", errMsg: "decoded FLAC checksum", edit: func(data []byte) []byte {
			data[26] ^= 1
			return data
		}},
		{name: "bad CRC", errMsg: "CRC-16", edit: func(data []byte) []byte {
			data[len(data)-1] ^= 1
			return data
		}},
		{name: "truncated frame", errMsg: "unexpected EOF", edit: func(data []byte) []byte {
			return data[:len(data)-1]
		}},
		{name: "trailing byte", errMsg: "unexpected data after final FLAC frame", edit: func(data []byte) []byte {
			return append(data, 0xff)
		}},
		{name: "wrong sample total", errMsg: "disagrees with STREAMINFO", edit: func(data []byte) []byte {
			data[25]--
			return data
		}},
		{name: "different encoded file", errMsg: "encoded FLAC changed since scan"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := bytes.Clone(original)
			fingerprint := expected
			if tc.edit != nil {
				data = tc.edit(data)
			}
			if tc.name == "forged fingerprint" {
				// Both STREAMINFO and the supplied fingerprint agree on the wrong
				// digest. The decoded PCM still has to match.
				fingerprint[0] ^= 1
			}
			encoded := sha256.Sum256(data)
			if tc.name == "different encoded file" {
				encoded[0] ^= 1
			}
			path := filepath.Join(t.TempDir(), "fixture.flac")
			if err := os.WriteFile(path, data, 0600); err != nil {
				t.Fatal(err)
			}
			err := VerifyPCMChecksum(path, fingerprint, fmt.Sprintf("%x", encoded))
			if tc.errMsg == "" && err != nil {
				t.Fatal(err)
			}
			if tc.errMsg != "" && (err == nil || !strings.Contains(err.Error(), tc.errMsg)) {
				t.Fatalf("got %v, want error containing %q", err, tc.errMsg)
			}
		})
	}
}

func TestVerifyPCMChecksumStereo(t *testing.T) {
	for _, bits := range []uint8{8, 20, 24} {
		t.Run(fmt.Sprint(bits), func(t *testing.T) {
			testVerifyStereoPCM(t, bits)
		})
	}
}

func testVerifyStereoPCM(t *testing.T, bits uint8) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stereo.flac")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	enc, err := flac.NewEncoder(f, &meta.StreamInfo{SampleRate: 96000, NChannels: 2, BitsPerSample: bits})
	if err != nil {
		t.Fatal(err)
	}
	var pcm []byte
	bytesPerSample := int((bits + 7) / 8)
	for range 2 {
		left := &frame.Subframe{SubHeader: frame.SubHeader{Pred: frame.PredVerbatim}, NSamples: 16}
		right := &frame.Subframe{SubHeader: frame.SubHeader{Pred: frame.PredVerbatim}, NSamples: 16}
		for i := range int32(16) {
			leftSample := int32(1)<<(bits-2) + i
			rightSample := -(int32(1) << (bits - 1)) + i
			left.Samples = append(left.Samples, leftSample)
			right.Samples = append(right.Samples, rightSample)
			var encoded [4]byte
			binary.LittleEndian.PutUint32(encoded[:], uint32(leftSample))
			pcm = append(pcm, encoded[:bytesPerSample]...)
			binary.LittleEndian.PutUint32(encoded[:], uint32(rightSample))
			pcm = append(pcm, encoded[:bytesPerSample]...)
		}
		err := enc.WriteFrame(&frame.Frame{
			Header: frame.Header{
				HasFixedBlockSize: true, BlockSize: 16, SampleRate: 96000,
				Channels: frame.ChannelsMidSide, BitsPerSample: bits,
			},
			Subframes: []*frame.Subframe{left, right},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := enc.Close(); err != nil {
		t.Fatal(err)
	}
	encoded, err := Hash(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyPCMChecksum(path, md5.Sum(pcm), encoded); err != nil {
		t.Fatal(err)
	}
}
