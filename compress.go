package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	"math"
	"os"
	"os/exec"
)

const (
	minQuality = 40
	maxQuality = 92
)

var errCompositeJPEG = errors.New("JPEG contains additional media")

// checkStandaloneJPEG walks marker lengths so embedded thumbnails and stuffed
// bytes within an entropy-coded scan cannot be mistaken for the final marker.
func checkStandaloneJPEG(data []byte) error {
	if !bytes.HasPrefix(data, []byte{0xff, 0xd8}) {
		return fmt.Errorf("missing JPEG start marker")
	}
	data = data[2:]
	scan := false
	for len(data) > 0 {
		if scan {
			i := bytes.IndexByte(data, 0xff)
			if i < 0 {
				break
			}
			data = data[i:]
		}
		if data[0] != 0xff {
			return fmt.Errorf("invalid JPEG marker")
		}
		for len(data) > 0 && data[0] == 0xff {
			data = data[1:]
		}
		if len(data) == 0 {
			break
		}
		marker := data[0]
		data = data[1:]
		switch {
		case scan && (marker == 0 || marker >= 0xd0 && marker <= 0xd7):
			continue
		case marker == 0xd9:
			if len(bytes.Trim(data, "\x00")) != 0 {
				return errCompositeJPEG
			}
			return nil
		case marker == 0x01:
			continue
		}
		if len(data) < 2 {
			break
		}
		n := int(binary.BigEndian.Uint16(data))
		if n < 2 || n > len(data) {
			break
		}
		if marker == 0xe2 && bytes.HasPrefix(data[2:n], []byte("MPF\x00")) {
			return errCompositeJPEG
		}
		scan = marker == 0xda
		data = data[n:]
	}
	return fmt.Errorf("incomplete JPEG")
}

// compressJPEG re-encodes a JPEG to the largest size <= maxSize bytes,
// preserving EXIF. It binary-searches the JPEG quality factor first;
// if even q=40 still exceeds maxSize, it progressively downscales the
// longest edge and retries.
//
// Strategy:
//   - Always start from the original buffer (compounding lossy passes
//     would degrade quality unnecessarily).
//   - Binary-search q in [40, 92]. Accept the highest q whose size <= maxSize.
//   - If best q=40 still > maxSize, downscale longest-edge to {2400, 1920,
//     1600, 1280, 1024} and retry the binary search at each step.
func compressJPEG(ctx context.Context, in []byte, maxSize int) ([]byte, string, error) {
	if err := checkStandaloneJPEG(in); err != nil {
		return nil, "", err
	}
	tmpIn, err := writeTemp(in)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = os.Remove(tmpIn) }()

	// First try at native resolution.
	best, q, fits, err := searchQuality(ctx, tmpIn, "", maxSize)
	if err != nil {
		return nil, "", err
	}
	if fits {
		return best, fmt.Sprintf("native q=%d", q), nil
	}

	// Need to downscale. Rungs >= the original longest edge are no-ops
	// ("only shrink") that would repeat the native search — skip them.
	longestEdge := math.MaxInt
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(in)); err == nil {
		longestEdge = max(cfg.Width, cfg.Height)
	}
	for _, edge := range []int{2400, 1920, 1600, 1280, 1024} {
		if edge >= longestEdge {
			continue
		}
		resize := fmt.Sprintf("%dx%d>", edge, edge) // ImageMagick: only shrink
		// Size is monotone in quality: if even minQuality exceeds maxSize,
		// the whole rung is hopeless — one probe instead of a full search.
		floor, err := encodeJPEG(ctx, tmpIn, resize, minQuality)
		if err != nil {
			return nil, "", err
		}
		if len(floor) > maxSize {
			best = floor
			continue
		}
		buf, q, fits, err := searchQuality(ctx, tmpIn, resize, maxSize)
		if err != nil {
			return nil, "", err
		}
		if fits {
			return buf, fmt.Sprintf("resize=%d q=%d", edge, q), nil
		}
		best = buf
	}
	return best, "best-effort", nil
}

// searchQuality binary-searches the JPEG quality in [minQuality, maxQuality].
// It returns the highest-quality buffer that is <= maxSize (fits=true), or —
// if none fits — the smallest buffer produced (fits=false, best effort for
// the caller to keep iterating).
func searchQuality(ctx context.Context, srcPath, resize string, maxSize int) (buf []byte, q int, fits bool, err error) {
	lo, hi := minQuality, maxQuality
	var bestFit, smallest []byte
	var bestFitQ, smallestQ int
	for lo <= hi {
		mid := (lo + hi) / 2
		out, err := encodeJPEG(ctx, srcPath, resize, mid)
		if err != nil {
			return nil, 0, false, err
		}
		if smallest == nil || len(out) < len(smallest) {
			smallest, smallestQ = out, mid
		}
		if len(out) > maxSize {
			hi = mid - 1
			continue
		}
		// fits — try to push quality higher.
		bestFit, bestFitQ = out, mid
		lo = mid + 1
	}
	if bestFit != nil {
		return bestFit, bestFitQ, true, nil
	}
	return smallest, smallestQ, false, nil
}

func encodeJPEG(ctx context.Context, srcPath, resize string, quality int) ([]byte, error) {
	args := []string{srcPath}
	if resize != "" {
		args = append(args, "-resize", resize)
	}
	args = append(args,
		"-sampling-factor", "4:2:0",
		"-quality", fmt.Sprintf("%d", quality),
		"-interlace", "Plane",
		"-define", "jpeg:optimize-coding=true",
		"jpeg:-",
	)
	cmd := exec.CommandContext(ctx, "magick", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("magick: %w (%s)", err, stderr.String())
	}
	return stdout.Bytes(), nil
}

func writeTemp(data []byte) (string, error) {
	f, err := os.CreateTemp("", "gdc-*.jpg")
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}
