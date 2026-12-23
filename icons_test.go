package main

import (
	"bytes"
	"image"
	"image/png"
	"testing"
)

func TestPrepareSVGIcon(t *testing.T) {
	svg := []byte("\xef\xbb\xbf" + `<?xml version="1.0" encoding="UTF-8"?>
<!-- Exported icon -->
<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><circle cx="16" cy="16" r="15"/></svg>`)
	ext, encoded, err := prepareIcon(svg)
	if err != nil || ext != ".svg" || !bytes.Equal(svg, encoded) {
		t.Fatalf("expected original vector icon, got %q, %v", ext, err)
	}
	for _, invalid := range []string{
		`<html/>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><path></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"/><extra/>`,
	} {
		if _, _, err := prepareIcon([]byte(invalid)); err == nil {
			t.Errorf("accepted invalid SVG %q", invalid)
		}
	}
}

func TestPrepareRasterIcon(t *testing.T) {
	var input bytes.Buffer
	if err := png.Encode(&input, image.NewNRGBA(image.Rect(0, 0, 256, 64))); err != nil {
		t.Fatal(err)
	}
	ext, encoded, err := prepareIcon(input.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	config, err := png.DecodeConfig(bytes.NewReader(encoded))
	if err != nil || ext != ".png" || config.Width != 128 || config.Height != 32 {
		t.Fatalf("unexpected raster thumbnail: %s %+v %v", ext, config, err)
	}
}
