//go:build windows

package winapi

import (
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

var (
	modGdi32 = syscall.NewLazyDLL("gdi32.dll")

	procGetDC                  = modUser32.NewProc("GetDC")
	procReleaseDC              = modUser32.NewProc("ReleaseDC")
	procGetSystemMetrics       = modUser32.NewProc("GetSystemMetrics")
	procPrintWindow            = modUser32.NewProc("PrintWindow")
	procCreateCompatibleDC     = modGdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBitmap = modGdi32.NewProc("CreateCompatibleBitmap")
	procSelectObject           = modGdi32.NewProc("SelectObject")
	procBitBlt                 = modGdi32.NewProc("BitBlt")
	procGetDIBits              = modGdi32.NewProc("GetDIBits")
	procDeleteObject           = modGdi32.NewProc("DeleteObject")
	procDeleteDC               = modGdi32.NewProc("DeleteDC")
)

const (
	smCxScreen        = 0
	smCyScreen        = 1
	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCxVirtualScreen = 78
	smCyVirtualScreen = 79

	srcCopy    = 0x00CC0020
	captureBlt = 0x40000000
	dibRGB     = 0
	biRGB      = 0

	pwRenderFullContent = 0x00000002
)

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

type bitmapInfo struct {
	BmiHeader bitmapInfoHeader
	BmiColors [1]uint32
}

func captureRectBGRA(x, y, w, h int) ([]byte, error) {
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("ukuran layar tidak valid: %dx%d", w, h)
	}
	if w > 4096 {
		w = 4096
	}
	if h > 2160 {
		h = 2160
	}

	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return nil, fmt.Errorf("GetDC(0) gagal")
	}
	defer procReleaseDC.Call(0, screenDC)

	memDC, _, _ := procCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC gagal")
	}
	defer procDeleteDC.Call(memDC)

	hBmp, _, _ := procCreateCompatibleBitmap.Call(screenDC, uintptr(w), uintptr(h))
	if hBmp == 0 {
		return nil, fmt.Errorf("CreateCompatibleBitmap gagal")
	}
	defer procDeleteObject.Call(hBmp)

	oldObj, _, _ := procSelectObject.Call(memDC, hBmp)
	defer procSelectObject.Call(memDC, oldObj)

	ok, _, _ := procBitBlt.Call(
		memDC, 0, 0, uintptr(w), uintptr(h),
		screenDC, uintptr(x), uintptr(y),
		uintptr(srcCopy|captureBlt),
	)
	if ok == 0 {
		return nil, fmt.Errorf("BitBlt gagal (sesi desktop mungkin terkunci)")
	}

	return extractDIBitsBGRA(memDC, hBmp, w, h)
}

func extractDIBitsBGRA(memDC, hBmp uintptr, w, h int) ([]byte, error) {
	var bi bitmapInfo
	bi.BmiHeader.BiSize = uint32(unsafe.Sizeof(bi.BmiHeader))
	bi.BmiHeader.BiWidth = int32(w)
	bi.BmiHeader.BiHeight = -int32(h) // top-down
	bi.BmiHeader.BiPlanes = 1
	bi.BmiHeader.BiBitCount = 32
	bi.BmiHeader.BiCompression = biRGB

	buf := make([]byte, w*h*4)
	lines, _, _ := procGetDIBits.Call(
		memDC,
		hBmp,
		0,
		uintptr(h),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&bi)),
		dibRGB,
	)
	if lines == 0 {
		return nil, fmt.Errorf("GetDIBits gagal membaca piksel")
	}
	return buf, nil
}

// CaptureScreenJPEG captures the VPS desktop screen as a compressed JPEG snapshot.
func CaptureScreenJPEG(maxWidth, quality int) ([]byte, int, int, error) {
	vx, _, _ := procGetSystemMetrics.Call(smXVirtualScreen)
	vy, _, _ := procGetSystemMetrics.Call(smYVirtualScreen)
	vw, _, _ := procGetSystemMetrics.Call(smCxVirtualScreen)
	vh, _, _ := procGetSystemMetrics.Call(smCyVirtualScreen)
	x, y, w, h := int(int32(vx)), int(int32(vy)), int(vw), int(vh)
	if w <= 0 || h <= 0 {
		x, y = 0, 0
		pw, _, _ := procGetSystemMetrics.Call(smCxScreen)
		ph, _, _ := procGetSystemMetrics.Call(smCyScreen)
		w, h = int(pw), int(ph)
	}
	bgra, err := captureRectBGRA(x, y, w, h)
	if err != nil {
		return nil, 0, 0, err
	}
	return encodeBGRAtoJPEG(bgra, w, h, maxWidth, quality)
}

// CaptureWindowByPIDJPEG captures a specific Roblox window via PrintWindow (works even when covered),
// falling back to a cropped desktop capture if PrintWindow returns a blank D3D frame.
func CaptureWindowByPIDJPEG(pid uint32, maxWidth, quality int) ([]byte, int, int, error) {
	if pid == 0 {
		return CaptureScreenJPEG(maxWidth, quality)
	}
	wins := EnumWindowsForPIDs(map[uint32]bool{pid: true})
	var target *WindowInfo
	for i := range wins {
		if wins[i].Width >= 40 && wins[i].Height >= 40 {
			if target == nil || wins[i].Width*wins[i].Height > target.Width*target.Height {
				target = &wins[i]
			}
		}
	}
	if target == nil || target.HWND == 0 {
		return nil, 0, 0, fmt.Errorf("jendela untuk PID %d tidak ditemukan atau sedang minimized", pid)
	}

	var rc struct {
		Left, Top, Right, Bottom int32
	}
	r1, _, _ := procGetWindowRect.Call(target.HWND, uintptr(unsafe.Pointer(&rc)))
	if r1 == 0 {
		return nil, 0, 0, fmt.Errorf("gagal membaca posisi jendela PID %d", pid)
	}
	w := int(rc.Right - rc.Left)
	h := int(rc.Bottom - rc.Top)
	if w < 16 || h < 16 {
		return nil, 0, 0, fmt.Errorf("jendela PID %d sedang minimized (%dx%d)", pid, w, h)
	}
	if w > 3840 {
		w = 3840
	}
	if h > 2160 {
		h = 2160
	}

	// Attempt 1: PrintWindow with PW_RENDERFULLCONTENT (works behind other windows on Win10/11)
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC != 0 {
		memDC, _, _ := procCreateCompatibleDC.Call(screenDC)
		if memDC != 0 {
			hBmp, _, _ := procCreateCompatibleBitmap.Call(screenDC, uintptr(w), uintptr(h))
			if hBmp != 0 {
				oldObj, _, _ := procSelectObject.Call(memDC, hBmp)
				pwOK, _, _ := procPrintWindow.Call(target.HWND, memDC, pwRenderFullContent)
				if pwOK != 0 {
					if bgra, err := extractDIBitsBGRA(memDC, hBmp, w, h); err == nil && !isFrameMostlyBlack(bgra, w, h) {
						procSelectObject.Call(memDC, oldObj)
						procDeleteObject.Call(hBmp)
						procDeleteDC.Call(memDC)
						procReleaseDC.Call(0, screenDC)
						return encodeBGRAtoJPEG(bgra, w, h, maxWidth, quality)
					}
				}
				procSelectObject.Call(memDC, oldObj)
				procDeleteObject.Call(hBmp)
			}
			procDeleteDC.Call(memDC)
		}
		procReleaseDC.Call(0, screenDC)
	}

	// Attempt 2: Fallback desktop BitBlt cropped to the window rectangle
	bgra, err := captureRectBGRA(int(rc.Left), int(rc.Top), w, h)
	if err != nil {
		return nil, 0, 0, err
	}
	return encodeBGRAtoJPEG(bgra, w, h, maxWidth, quality)
}

const windowsRunKey = `Software\Microsoft\Windows\CurrentVersion\Run`

// SetWindowsAutoStart enables or removes HKCU\...\Run auto-start entry for HLMANAGER.
func SetWindowsAutoStart(appName, exePath string, enabled bool) error {
	name := strings.TrimSpace(appName)
	if name == "" {
		name = "HLMANAGER"
	}
	if !enabled {
		return RegDeleteHKCUValue(windowsRunKey, name)
	}
	p := strings.TrimSpace(exePath)
	if p == "" {
		return fmt.Errorf("path executable tidak ditemukan")
	}
	return RegSetHKCUSZ(windowsRunKey, name, fmt.Sprintf(`"%s"`, p))
}
