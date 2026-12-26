package winapi

import (
	"bytes"
	"image/jpeg"
	"testing"
)

func TestEncodeBGRAtoJPEGAndDownscale(t *testing.T) {
	w, h := 1920, 1080
	bgra := make([]byte, w*h*4)
	for i := 0; i < len(bgra); i += 4 {
		bgra[i] = 40    // B
		bgra[i+1] = 180 // G
		bgra[i+2] = 240 // R
		bgra[i+3] = 255
	}
	if isFrameMostlyBlack(bgra, w, h) {
		t.Fatalf("expected colorful frame not to be detected as mostly black")
	}
	black := make([]byte, 320*200*4)
	if !isFrameMostlyBlack(black, 320, 200) {
		t.Fatalf("expected all-zero frame to be detected as mostly black")
	}

	jpg, outW, outH, err := encodeBGRAtoJPEG(bgra, w, h, 960, 65)
	if err != nil {
		t.Fatalf("encodeBGRAtoJPEG failed: %v", err)
	}
	if outW != 960 || outH != 540 {
		t.Fatalf("expected 960x540 downscale, got %dx%d", outW, outH)
	}
	if len(jpg) < 100 || jpg[0] != 0xFF || jpg[1] != 0xD8 {
		t.Fatalf("expected valid JPEG header, got len=%d", len(jpg))
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(jpg))
	if err != nil || cfg.Width != 960 || cfg.Height != 540 {
		t.Fatalf("decoded JPEG dimensions mismatch: %dx%d err=%v", cfg.Width, cfg.Height, err)
	}
}
