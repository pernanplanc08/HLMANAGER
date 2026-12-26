package winapi

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
)

// encodeBGRAtoJPEG converts a top-down 32-bit BGRA buffer to a resized JPEG image.
// Pure Go stdlib implementation (zero external dependencies).
func encodeBGRAtoJPEG(bgra []byte, srcW, srcH, maxWidth, quality int) ([]byte, int, int, error) {
	if srcW <= 0 || srcH <= 0 {
		return nil, 0, 0, fmt.Errorf("dimensi gambar tidak valid: %dx%d", srcW, srcH)
	}
	need := srcW * srcH * 4
	if len(bgra) < need {
		return nil, 0, 0, fmt.Errorf("buffer piksel tidak lengkap (%d < %d)", len(bgra), need)
	}
	if quality < 35 {
		quality = 35
	} else if quality > 90 {
		quality = 90
	}

	dstW, dstH := srcW, srcH
	if maxWidth > 0 && srcW > maxWidth {
		dstW = maxWidth
		dstH = (srcH * maxWidth) / srcW
		if dstH < 1 {
			dstH = 1
		}
	}

	img := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	if dstW == srcW && dstH == srcH {
		pix := img.Pix
		for i := 0; i < need; i += 4 {
			pix[i] = bgra[i+2]   // R
			pix[i+1] = bgra[i+1] // G
			pix[i+2] = bgra[i]   // B
			pix[i+3] = 255       // A
		}
	} else {
		// Fast bilinear-like 2x2 box sampling when downscaling for crisp readable text
		pix := img.Pix
		for dy := 0; dy < dstH; dy++ {
			sy := (dy * srcH) / dstH
			sy2 := sy + 1
			if sy2 >= srcH {
				sy2 = srcH - 1
			}
			row1 := sy * srcW * 4
			row2 := sy2 * srcW * 4
			dstRow := dy * dstW * 4
			for dx := 0; dx < dstW; dx++ {
				sx := (dx * srcW) / dstW
				sx2 := sx + 1
				if sx2 >= srcW {
					sx2 = srcW - 1
				}
				i00 := row1 + sx*4
				i10 := row1 + sx2*4
				i01 := row2 + sx*4
				i11 := row2 + sx2*4
				di := dstRow + dx*4
				pix[di] = byte((int(bgra[i00+2]) + int(bgra[i10+2]) + int(bgra[i01+2]) + int(bgra[i11+2])) >> 2)
				pix[di+1] = byte((int(bgra[i00+1]) + int(bgra[i10+1]) + int(bgra[i01+1]) + int(bgra[i11+1])) >> 2)
				pix[di+2] = byte((int(bgra[i00]) + int(bgra[i10]) + int(bgra[i01]) + int(bgra[i11])) >> 2)
				pix[di+3] = 255
			}
		}
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, 0, 0, err
	}
	return buf.Bytes(), dstW, dstH, nil
}

// isFrameMostlyBlack samples a grid of pixels to detect when PrintWindow returned a blank D3D11 frame.
func isFrameMostlyBlack(bgra []byte, w, h int) bool {
	if w <= 0 || h <= 0 || len(bgra) < w*h*4 {
		return true
	}
	nonBlack := 0
	const steps = 8
	for gy := 1; gy < steps; gy++ {
		y := (gy * h) / steps
		for gx := 1; gx < steps; gx++ {
			x := (gx * w) / steps
			idx := (y*w + x) * 4
			if bgra[idx] > 8 || bgra[idx+1] > 8 || bgra[idx+2] > 8 {
				nonBlack++
				if nonBlack >= 3 {
					return false
				}
			}
		}
	}
	return true
}
