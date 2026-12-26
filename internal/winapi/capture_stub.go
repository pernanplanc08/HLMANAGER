//go:build !windows

package winapi

import "fmt"

func CaptureScreenJPEG(maxWidth, quality int) ([]byte, int, int, error) {
	return nil, 0, 0, fmt.Errorf("screenshot hanya tersedia di Windows")
}

func CaptureWindowByPIDJPEG(pid uint32, maxWidth, quality int) ([]byte, int, int, error) {
	return nil, 0, 0, fmt.Errorf("screenshot jendela hanya tersedia di Windows")
}

func SetWindowsAutoStart(appName, exePath string, enabled bool) error {
	return nil
}
