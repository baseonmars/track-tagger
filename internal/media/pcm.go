package media

import (
	"bufio"
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/mewkiz/flac/frame"
)

// CheckPCMVerificationHeader checks whether inspected STREAMINFO has the
// parameters required to verify decoded PCM.
func (info Info) CheckPCMVerificationHeader() error {
	if len(info.Metadata) < 42 {
		return errors.New("missing FLAC STREAMINFO")
	}
	return parsePCMStreamInfo(info.Metadata[8:42]).validate()
}

type pcmStreamInfo struct {
	minBlock, maxBlock uint64
	rate               uint32
	channels           int
	bits               uint8
	total              uint64
}

func parsePCMStreamInfo(info []byte) pcmStreamInfo {
	parameters := binary.BigEndian.Uint64(info[10:18])
	return pcmStreamInfo{
		minBlock: uint64(binary.BigEndian.Uint16(info[:2])),
		maxBlock: uint64(binary.BigEndian.Uint16(info[2:4])),
		rate:     uint32(parameters >> 44),
		channels: int((parameters>>41)&7) + 1,
		bits:     uint8((parameters>>36)&31) + 1,
		total:    parameters & ((1 << 36) - 1),
	}
}

func (info pcmStreamInfo) validate() error {
	if info.minBlock < 16 || info.maxBlock < info.minBlock || info.rate == 0 || info.total == 0 {
		return errors.New("invalid or incomplete FLAC STREAMINFO parameters")
	}
	if info.bits < 4 || info.bits > 24 {
		return fmt.Errorf("automatic FLAC verification does not support %d-bit audio", info.bits)
	}
	return nil
}

// VerifyPCMChecksum checks a local FLAC against an independent audio fingerprint
// and proves that the exact encoded file decoded here matches the scan evidence.
func VerifyPCMChecksum(path string, expected [md5.Size]byte, expectedSHA256 string) error {
	if expected == ([md5.Size]byte{}) {
		return errors.New("missing FLAC verification evidence")
	}
	_, err := verifyPCMChecksum(path, expectedSHA256, &expected, false)
	return err
}

// VerifiedPCMChecksum computes the FLAC fingerprint and checks it against
// the STREAMINFO checksum when populated. expected, if supplied, is an
// independent checksum from a fingerprint manifest.
func VerifiedPCMChecksum(path, expectedSHA256 string, expected *[md5.Size]byte) ([md5.Size]byte, error) {
	return verifyPCMChecksum(path, expectedSHA256, expected, true)
}

func verifyPCMChecksum(path, expectedSHA256 string, expected *[md5.Size]byte, allowAbsentHeader bool) ([md5.Size]byte, error) {
	if expectedSHA256 == "" {
		return [md5.Size]byte{}, errors.New("missing FLAC verification evidence")
	}
	if err := CheckLocal(path); err != nil {
		return [md5.Size]byte{}, err
	}
	f, err := os.Open(path)
	if err != nil {
		return [md5.Size]byte{}, err
	}
	defer f.Close()
	encoded := sha256.New()
	reader := bufio.NewReaderSize(io.TeeReader(f, encoded), 64*1024)
	blocks, _, err := readMetadata(reader)
	if err != nil {
		return [md5.Size]byte{}, fmt.Errorf("read FLAC metadata: %w", err)
	}
	info := blocks[0].Data
	headerMD5 := [md5.Size]byte(info[18:34])
	if expected != nil && headerMD5 != *expected && (!allowAbsentHeader || headerMD5 != ([md5.Size]byte{})) {
		return [md5.Size]byte{}, errors.New("FLAC STREAMINFO checksum differs from the independent fingerprint")
	}
	stream := parsePCMStreamInfo(info)
	if err := stream.validate(); err != nil {
		return [md5.Size]byte{}, err
	}

	minBlock, maxBlock := stream.minBlock, stream.maxBlock
	rate, channels, bits, total := stream.rate, stream.channels, stream.bits, stream.total

	pcm := md5.New()
	var fixed bool
	var count, frames uint64
	sampleBytes := (int(bits) + 7) / 8
	interleaved := make([]byte, 0, int(maxBlock)*channels*sampleBytes)
	for count < total {
		next, err := frame.New(reader)
		if err != nil {
			return [md5.Size]byte{}, fmt.Errorf("read FLAC frame %d: %w", frames, err)
		}
		size := uint64(next.BlockSize)
		if size == 0 || size > maxBlock || size > total-count ||
			(size < minBlock && count+size != total) ||
			next.Channels.Count() != channels ||
			(next.SampleRate != 0 && next.SampleRate != rate) ||
			(next.BitsPerSample != 0 && next.BitsPerSample != bits) {
			return [md5.Size]byte{}, fmt.Errorf("FLAC frame %d disagrees with STREAMINFO", frames)
		}
		if frames == 0 {
			fixed = next.HasFixedBlockSize
		}
		index := count
		if fixed {
			index = frames
		}
		if next.HasFixedBlockSize != fixed || next.Num != index || (fixed && minBlock != maxBlock) ||
			(fixed && size != maxBlock && count+size != total) {
			return [md5.Size]byte{}, fmt.Errorf("invalid FLAC frame sequence at frame %d", frames)
		}
		next.BitsPerSample = bits
		if err := decodePCMFrame(next); err != nil {
			return [md5.Size]byte{}, fmt.Errorf("decode FLAC frame %d: %w", frames, err)
		}
		for _, channel := range next.Subframes {
			if channel == nil || len(channel.Samples) != int(size) {
				return [md5.Size]byte{}, fmt.Errorf("incomplete FLAC samples in frame %d", frames)
			}
		}
		interleaved = interleaved[:0]
		limit := int32(1) << (bits - 1)
		for i := range int(size) {
			for _, channel := range next.Subframes {
				sample := channel.Samples[i]
				if sample < -limit || sample >= limit {
					return [md5.Size]byte{}, fmt.Errorf("out-of-range FLAC sample in frame %d", frames)
				}
				interleaved = append(interleaved, byte(sample))
				if sampleBytes >= 2 {
					interleaved = append(interleaved, byte(sample>>8))
				}
				if sampleBytes == 3 {
					interleaved = append(interleaved, byte(sample>>16))
				}
			}
		}
		pcm.Write(interleaved)
		count += size
		frames++
	}

	if _, err := reader.ReadByte(); err != io.EOF {
		if err != nil {
			return [md5.Size]byte{}, fmt.Errorf("check FLAC stream end: %w", err)
		}
		return [md5.Size]byte{}, errors.New("unexpected data after final FLAC frame")
	}
	if hex.EncodeToString(encoded.Sum(nil)) != expectedSHA256 {
		return [md5.Size]byte{}, errors.New("encoded FLAC changed since scan")
	}
	checksum := [md5.Size]byte(pcm.Sum(nil))
	if expected != nil && checksum != *expected {
		return [md5.Size]byte{}, errors.New("decoded FLAC checksum differs from the independent fingerprint")
	}
	if headerMD5 != ([md5.Size]byte{}) && checksum != headerMD5 {
		return [md5.Size]byte{}, errors.New("decoded FLAC checksum differs from STREAMINFO")
	}
	return checksum, nil
}

// A failure inside the third-party decoder leaves this recording in review.
func decodePCMFrame(next *frame.Frame) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("FLAC frame decoder failed on malformed input")
		}
	}()
	return next.Parse()
}
