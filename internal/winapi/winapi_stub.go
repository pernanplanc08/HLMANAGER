//go:build !windows

package winapi

import (
	"fmt"
	"time"
)

// Non-Windows stub implementation so unit tests & dev checks can run on Linux/macOS.

func IsWindows() bool                                               { return false }
func IsAdmin() bool                                                 { return false }
func RelaunchAsAdmin(extraArgs string) error                        { return fmt.Errorf("hanya tersedia di Windows") }
func GetSystemMemory() (SystemMemory, error)                        { return SystemMemory{TotalPhysMB: 16384, AvailPhysMB: 8192, UsedPhysMB: 8192, MemoryLoadPct: 50, TotalCommitMB: 32768, AvailCommitMB: 20480, UsedCommitMB: 12288, CommitLoadPct: 37.5, PagefileSizeMB: 16384}, nil }
func GetDiskSpaceGB(path string) (float64, float64)                 { return 64.0, 128.0 }
func GetSystemCPUPercent() float64                                  { return 12.5 }
func ListProcessesByNames(names []string) ([]ProcessEntry, error)   { return nil, nil }
func GetProcessMemory(pid uint32) (uint64, uint64)                  { return 0, 0 }
func GetProcessPath(pid uint32) string                              { return "" }
func GetProcessCreationTime(pid uint32) (time.Time, bool)           { return time.Time{}, false }
func TrimWorkingSet(pid uint32) error                               { return nil }
func SetProcessPriority(pid uint32, priorityClass uint32) error     { return nil }
func SetProcessEcoQoS(pid uint32, enable bool) error                { return nil }
func CreateAndCapJobObject(pid uint32, cpuPercent int) (uintptr, error) { return 1, nil }
func UpdateJobCpuCap(hJob uintptr, cpuPercent int, enable bool) error   { return nil }
func CloseHandle(h uintptr)                                         {}
func DetectCpuTopology() CpuTopology                                { return CpuTopology{TotalLogical: 8, IsHybrid: false} }
func SetProcessCpuSets(pid uint32, ids []uint32) error              { return nil }
func EnablePrivilege(name string) error                             { return nil }
func KernelPurgeStandby(lowPriorityOnly bool) error                 { return fmt.Errorf("hanya tersedia di Windows") }
func KernelPageCombining() (float64, error)                         { return 0, fmt.Errorf("hanya tersedia di Windows") }
func SetCoolMode(enable bool, maxCpuPct uint32, backup *CoolModeBackup) error { return fmt.Errorf("hanya tersedia di Windows") }
func InitDPIAwareness()                                             {}
func EnumWindowsForPIDs(pids map[uint32]bool) []WindowInfo          { return nil }
func GetWorkArea() Rect                                             { return Rect{Left: 0, Top: 0, Right: 1920, Bottom: 1040} }
func MoveResizeWindow(hwnd uintptr, x, y, w, h int32) error         { return nil }
func ShowWindowCmd(hwnd uintptr, cmd int32)                         {}
func SetWindowTitle(hwnd uintptr, title string)                     {}
func FocusWindow(hwnd uintptr)                                      {}
func TerminatePID(pid uint32) error                                 { return nil }
func CreateSingletonEvent(name string) (uintptr, bool, error)       { return 1, false, nil }
func CreateSingletonMutex(name string) (uintptr, bool, error)       { return 1, false, nil }
func ReleaseAndCloseMutex(h uintptr)                                {}
func RegSetHKCUSZ(subKey, valueName, data string) error             { return fmt.Errorf("hanya tersedia di Windows") }
func RegDeleteHKCUValue(subKey, valueName string) error             { return nil }
func RegReadHKLMStringList(subKey, valueName string) ([]string, error) { return nil, fmt.Errorf("hanya tersedia di Windows") }
func RegWriteHKLMMultiSZ(subKey, valueName string, values []string) error { return fmt.Errorf("hanya tersedia di Windows") }
func OpenDesktopApp(url string)                                     {}
func OpenInDefaultBrowser(url string)                               {}
func OpenFolderInExplorer(dir string) error                         { return fmt.Errorf("hanya tersedia di Windows") }
func FindRobloxErrorDialogs() []RobloxErrorDialog                   { return nil }
func DismissAndTerminateDialog(d RobloxErrorDialog) error           { return nil }

