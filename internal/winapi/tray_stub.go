//go:build !windows

package winapi

// TrayCallbacks defines actions invoked from the Windows System Tray icon.
type TrayCallbacks struct {
	OnOpen        func()
	OnOpenBrowser func()
	OnTrimRAM     func()
	OnToggleGhost func()
	OnLockVault   func()
	OnQuit        func()
}

func StartTray(tooltip string, cb TrayCallbacks) {}
func StopTray()                                  {}
func ShowTrayNotification(title, message string, isWarning bool) {}
