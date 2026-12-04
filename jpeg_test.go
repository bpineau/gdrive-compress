package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/jpeg"
	"os/exec"
	"testing"
)

func TestCompositeJPEGIsNeverRecompressed(t *testing.T) {
	var photo bytes.Buffer
	if err := jpeg.Encode(&photo, image.NewGray(image.Rect(0, 0, 9, 8)), nil); err != nil {
		t.Fatal(err)
	}
	// An EXIF thumbnail can contain its own end marker before the main scan.
	withEXIF := append([]byte{0xff, 0xd8, 0xff, 0xe1, 0, 6, 'E', 'x', 0xff, 0xd9}, photo.Bytes()[2:]...)
	if err := checkStandaloneJPEG(withEXIF); err != nil {
		t.Fatal(err)
	}
	for _, tail := range [][]byte{photo.Bytes(), []byte("video-data"), []byte{0, 0, 0, 12, 'f', 't', 'y', 'p'}} {
		input := append(bytes.Clone(withEXIF), tail...)
		out, _, err := compressJPEG(context.Background(), input, 600*1024)
		if err == nil || out != nil {
			t.Fatal("replaced a composite image")
		}
	}
}

func TestCompressionRetainsEXIFOrientation(t *testing.T) {
	if _, err := exec.LookPath("magick"); err != nil {
		t.Skip("requires ImageMagick")
	}
	var photo bytes.Buffer
	if err := jpeg.Encode(&photo, image.NewGray(image.Rect(0, 0, 9, 8)), nil); err != nil {
		t.Fatal(err)
	}
	// One TIFF IFD entry: orientation (tag 0x0112), SHORT, value 6.
	payload := []byte("Exif\x00\x00II\x2a\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00\x00\x00\x00\x00")
	img := []byte{0xff, 0xd8, 0xff, 0xe1}
	img = binary.BigEndian.AppendUint16(img, uint16(len(payload)+2))
	img = append(img, payload...)
	img = append(img, photo.Bytes()[2:]...)
	out, _, err := compressJPEG(context.Background(), img, 600*1024)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("magick", "identify", "-format", "%[EXIF:Orientation]", "jpeg:-")
	cmd.Stdin = bytes.NewReader(out)
	orientation, err := cmd.Output()
	if err != nil || string(orientation) != "6" {
		t.Fatalf("orientation %q: %v", orientation, err)
	}
}
