//go:build windows

package winapi

import (
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

// TrayCallbacks defines actions invoked from the Windows System Tray icon.
type TrayCallbacks struct {
	OnOpen        func()
	OnOpenBrowser func()
	OnTrimRAM     func()
	OnToggleGhost func()
	OnLockVault   func()
	OnQuit        func()
}

const (
	wmApp         = 0x8000
	wmTrayIcon    = wmApp + 1
	wmCommand     = 0x0111
	wmDestroy     = 0x0002
	wmLButtonUp   = 0x0202
	wmLButtonDbl  = 0x0203
	wmRButtonUp   = 0x0205
	wmNull        = 0x0000

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
	nifInfo    = 0x00000010

	niifInfo    = 0x00000001
	niifWarning = 0x00000002

	mfString    = 0x00000000
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmBottomAlign = 0x0020

	idiApplication = 32512

	trayCmdOpen        = 1001
	trayCmdTrim        = 1002
	trayCmdGhost       = 1003
	trayCmdLock        = 1004
	trayCmdQuit        = 1005
	trayCmdOpenBrowser = 1006
)

var (
	procRegisterClassExW      = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW       = modUser32.NewProc("CreateWindowExW")
	procDefWindowProcW        = modUser32.NewProc("DefWindowProcW")
	procGetMessageW           = modUser32.NewProc("GetMessageW")
	procTranslateMessage      = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW      = modUser32.NewProc("DispatchMessageW")
	procPostMessageW          = modUser32.NewProc("PostMessageW")
	procPostQuitMessage       = modUser32.NewProc("PostQuitMessage")
	procDestroyWindow         = modUser32.NewProc("DestroyWindow")
	procLoadIconW             = modUser32.NewProc("LoadIconW")
	procCreatePopupMenu       = modUser32.NewProc("CreatePopupMenu")
	procAppendMenuW           = modUser32.NewProc("AppendMenuW")
	procTrackPopupMenu        = modUser32.NewProc("TrackPopupMenu")
	procDestroyMenu           = modUser32.NewProc("DestroyMenu")
	procGetCursorPos          = modUser32.NewProc("GetCursorPos")
	procShellNotifyIconW      = modShell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW      = modKernel32.NewProc("GetModuleHandleW")
)

type wndClassExW struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type point struct {
	X int32
	Y int32
}

type winMsg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

type notifyIconDataW struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         [16]byte
	HBalloonIcon     uintptr
}

var (
	trayMu   sync.Mutex
	trayHwnd uintptr
	trayCB   TrayCallbacks
)

func trayWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmTrayIcon:
		ev := uint32(lParam & 0xFFFF)
		if ev == wmLButtonUp || ev == wmLButtonDbl {
			trayMu.Lock()
			fn := trayCB.OnOpen
			trayMu.Unlock()
			if fn != nil {
				go fn()
			}
			return 0
		}
		if ev == wmRButtonUp {
			showTrayMenu(hwnd)
			return 0
		}
	case wmCommand:
		cmdID := uint32(wParam & 0xFFFF)
		trayMu.Lock()
		cb := trayCB
		trayMu.Unlock()
		switch cmdID {
		case trayCmdOpen:
			if cb.OnOpen != nil {
				go cb.OnOpen()
			}
		case trayCmdOpenBrowser:
			if cb.OnOpenBrowser != nil {
				go cb.OnOpenBrowser()
			}
		case trayCmdTrim:
			if cb.OnTrimRAM != nil {
				go cb.OnTrimRAM()
			}
		case trayCmdGhost:
			if cb.OnToggleGhost != nil {
				go cb.OnToggleGhost()
			}
		case trayCmdLock:
			if cb.OnLockVault != nil {
				go cb.OnLockVault()
			}
		case trayCmdQuit:
			if cb.OnQuit != nil {
				go cb.OnQuit()
			}
		}
		return 0
	case wmDestroy:
		removeTrayIcon(hwnd)
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func showTrayMenu(hwnd uintptr) {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)

	addItem := func(id uintptr, label string) {
		p, _ := syscall.UTF16PtrFromString(label)
		_, _, _ = procAppendMenuW.Call(menu, mfString, id, uintptr(unsafe.Pointer(p)))
	}
	addSep := func() {
		_, _, _ = procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	}

	addItem(trayCmdOpen, "Buka Dashboard HLMANAGER")
	addItem(trayCmdOpenBrowser, "Buka di Browser Biasa")
	addSep()
	addItem(trayCmdTrim, "Trim All RAM Roblox")
	addItem(trayCmdGhost, "Toggle Ghost AFK Mode")
	addItem(trayCmdLock, "Kunci Brankas Sekarang")
	addSep()
	addItem(trayCmdQuit, "Keluar Total HLMANAGER")

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWindow.Call(hwnd)
	_, _, _ = procTrackPopupMenu.Call(menu, tpmRightButton|tpmBottomAlign, uintptr(pt.X), uintptr(pt.Y), 0, hwnd, 0)
	_, _, _ = procPostMessageW.Call(hwnd, wmNull, 0, 0)
}

func removeTrayIcon(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = hwnd
	nid.UID = 1
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

// StartTray launches a native pure-Go Windows System Tray icon on a dedicated OS thread.
func StartTray(tooltip string, cb TrayCallbacks) {
	trayMu.Lock()
	trayCB = cb
	trayMu.Unlock()

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		hInst, _, _ := procGetModuleHandleW.Call(0)
		className, _ := syscall.UTF16PtrFromString("HLMANAGER_TrayWindowClass")
		hIcon, _, _ := procLoadIconW.Call(0, idiApplication)

		wc := wndClassExW{
			Size:      uint32(unsafe.Sizeof(wndClassExW{})),
			WndProc:   syscall.NewCallback(trayWndProc),
			Instance:  hInst,
			Icon:      hIcon,
			ClassName: className,
			IconSm:    hIcon,
		}
		_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

		title, _ := syscall.UTF16PtrFromString("HLMANAGER Tray")
		hwnd, _, _ := procCreateWindowExW.Call(
			0,
			uintptr(unsafe.Pointer(className)),
			uintptr(unsafe.Pointer(title)),
			0, 0, 0, 0, 0,
			0, 0, hInst, 0,
		)
		if hwnd == 0 {
			return
		}

		trayMu.Lock()
		trayHwnd = hwnd
		trayMu.Unlock()

		var nid notifyIconDataW
		nid.CbSize = uint32(unsafe.Sizeof(nid))
		nid.HWnd = hwnd
		nid.UID = 1
		nid.UFlags = nifMessage | nifIcon | nifTip
		nid.UCallbackMessage = wmTrayIcon
		nid.HIcon = hIcon
		tipU16, _ := syscall.UTF16FromString(tooltip)
		copy(nid.SzTip[:len(nid.SzTip)-1], tipU16)
		_, _, _ = procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))

		var m winMsg
		for {
			ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(ret) <= 0 {
				break
			}
			_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
	}()
}

// StopTray removes the Windows System Tray icon and exits the tray message loop cleanly.
func StopTray() {
	trayMu.Lock()
	hwnd := trayHwnd
	trayHwnd = 0
	trayMu.Unlock()
	if hwnd != 0 {
		removeTrayIcon(hwnd)
		_, _, _ = procPostMessageW.Call(hwnd, wmDestroy, 0, 0)
	}
}

// ShowTrayNotification displays a native Windows balloon/toast notification from the HLMANAGER tray icon.
func ShowTrayNotification(title, message string, isWarning bool) {
	trayMu.Lock()
	hwnd := trayHwnd
	trayMu.Unlock()
	if hwnd == 0 {
		return
	}
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = hwnd
	nid.UID = 1
	nid.UFlags = nifInfo
	if isWarning {
		nid.DwInfoFlags = niifWarning
	} else {
		nid.DwInfoFlags = niifInfo
	}
	if t16, err := syscall.UTF16FromString(title); err == nil {
		copy(nid.SzInfoTitle[:len(nid.SzInfoTitle)-1], t16)
	}
	if m16, err := syscall.UTF16FromString(message); err == nil {
		copy(nid.SzInfo[:len(nid.SzInfo)-1], m16)
	}
	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}
