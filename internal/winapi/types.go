package winapi

import "errors"

// Shared OS-agnostic data structures used by winapi implementations and stubs.

// ErrWindowAccessDenied is returned when Windows UIPI blocks modifying an elevated window (e.g. Roblox/Volt running as Admin).
var ErrWindowAccessDenied = errors.New("akses ditolak Windows (UIPI): Roblox/Volt berjalan sebagai Administrator — jalankan HLMANAGER dengan Run as Administrator")

type SystemMemory struct {
	MemoryLoadPct  uint32  `json:"memoryLoadPct"`
	TotalPhysMB    uint64  `json:"totalPhysMB"`
	AvailPhysMB    uint64  `json:"availPhysMB"`
	UsedPhysMB     uint64  `json:"usedPhysMB"`
	TotalCommitMB  uint64  `json:"totalCommitMB"`
	AvailCommitMB  uint64  `json:"availCommitMB"`
	UsedCommitMB   uint64  `json:"usedCommitMB"`
	CommitLoadPct  float64 `json:"commitLoadPct"`
	PagefileSizeMB uint64  `json:"pagefileSizeMB"`
}

type ProcessEntry struct {
	PID         uint32 `json:"pid"`
	ParentPID   uint32 `json:"parentPid"`
	ExeName     string `json:"exeName"`
	FullPath    string `json:"fullPath,omitempty"`
	Threads     uint32 `json:"threads"`
	WorkingSetB uint64 `json:"workingSetBytes"`
	PrivateB    uint64 `json:"privateBytes"`
}

type WindowInfo struct {
	HWND        uintptr `json:"hwnd"`
	PID         uint32  `json:"pid"`
	Title       string  `json:"title"`
	Visible     bool    `json:"visible"`
	Minimized   bool    `json:"minimized"`
	Hung        bool    `json:"hung"`
	X           int32   `json:"x"`
	Y           int32   `json:"y"`
	Width       int32   `json:"width"`
	Height      int32   `json:"height"`
}

// RobloxErrorDialog describes a blocking native Windows MessageBox (#32770) spawned by Roblox
// (such as "Authentication Failed — Error Code: 403" or "Roblox Crash").
type RobloxErrorDialog struct {
	HWND    uintptr `json:"hwnd"`
	PID     uint32  `json:"pid"`
	ExeName string  `json:"exeName"`
	Title   string  `json:"title"`
	Body    string  `json:"body"`
	Code    string  `json:"code"` // e.g. "403", "crash", "http", "auth"
}

type Rect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type CpuTopology struct {
	TotalLogical int      `json:"totalLogical"`
	IsHybrid     bool     `json:"isHybrid"`
	ECoreCount   int      `json:"eCoreCount"`
	PCoreCount   int      `json:"pCoreCount"`
	ECoreIDs     []uint32 `json:"-"`
	QuarantineIDs []uint32 `json:"-"` // E-Cores on hybrid CPUs, or upper half cores on homogeneous CPUs
}

type CoolModeBackup struct {
	Active         bool   `json:"active"`
	MaxCpuPct      uint32 `json:"maxCpuPct"`
	OrigBoostAC    uint32 `json:"origBoostAC"`
	OrigBoostDC    uint32 `json:"origBoostDC"`
	OrigThrottleAC uint32 `json:"origThrottleAC"`
	OrigThrottleDC uint32 `json:"origThrottleDC"`
	HasBackup      bool   `json:"hasBackup"`
}

const (
	PriorityNormal      uint32 = 0x00000020
	PriorityBelowNormal uint32 = 0x00004000
	PriorityIdle        uint32 = 0x00000040

	SWHide           int32 = 0
	SWShowNormal     int32 = 1
	SWShowMinimized  int32 = 2
	SWShowMinNoAct   int32 = 7
	SWRestore        int32 = 9
)
