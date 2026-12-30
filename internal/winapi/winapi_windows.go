//go:build windows

package winapi

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

var (
	modKernel32 = syscall.NewLazyDLL("kernel32.dll")
	modUser32   = syscall.NewLazyDLL("user32.dll")
	modAdvapi32 = syscall.NewLazyDLL("advapi32.dll")
	modNtdll    = syscall.NewLazyDLL("ntdll.dll")
	modPowrprof = syscall.NewLazyDLL("powrprof.dll")
	modShell32  = syscall.NewLazyDLL("shell32.dll")

	procGlobalMemoryStatusEx     = modKernel32.NewProc("GlobalMemoryStatusEx")
	procGetSystemTimes           = modKernel32.NewProc("GetSystemTimes")
	procK32GetProcessMemoryInfo  = modKernel32.NewProc("K32GetProcessMemoryInfo")
	procK32EmptyWorkingSet       = modKernel32.NewProc("K32EmptyWorkingSet")
	procSetProcessWorkingSetEx   = modKernel32.NewProc("SetProcessWorkingSetSizeEx")
	procSetPriorityClass         = modKernel32.NewProc("SetPriorityClass")
	procSetProcessInformation    = modKernel32.NewProc("SetProcessInformation")
	procCreateJobObjectW         = modKernel32.NewProc("CreateJobObjectW")
	procSetInformationJobObject  = modKernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJobObject = modKernel32.NewProc("AssignProcessToJobObject")
	procGetSystemCpuSetInfo      = modKernel32.NewProc("GetSystemCpuSetInformation")
	procSetProcessDefaultCpuSets = modKernel32.NewProc("SetProcessDefaultCpuSets")
	procQueryFullProcessImgNameW = modKernel32.NewProc("QueryFullProcessImageNameW")
	procCreateEventW             = modKernel32.NewProc("CreateEventW")
	procCreateMutexW             = modKernel32.NewProc("CreateMutexW")
	procReleaseMutex             = modKernel32.NewProc("ReleaseMutex")
	procLocalFree                = modKernel32.NewProc("LocalFree")
	procGetDiskFreeSpaceExW      = modKernel32.NewProc("GetDiskFreeSpaceExW")

	procEnumWindows              = modUser32.NewProc("EnumWindows")
	procGetWindowThreadProcessId = modUser32.NewProc("GetWindowThreadProcessId")
	procGetWindowTextW           = modUser32.NewProc("GetWindowTextW")
	procGetWindowTextLengthW     = modUser32.NewProc("GetWindowTextLengthW")
	procSetWindowTextW           = modUser32.NewProc("SetWindowTextW")
	procIsWindowVisible             = modUser32.NewProc("IsWindowVisible")
	procIsIconic                    = modUser32.NewProc("IsIconic")
	procIsZoomed                    = modUser32.NewProc("IsZoomed")
	procIsHungAppWindow             = modUser32.NewProc("IsHungAppWindow")
	procGetWindowRect               = modUser32.NewProc("GetWindowRect")
	procSetWindowPos                = modUser32.NewProc("SetWindowPos")
	procShowWindow                  = modUser32.NewProc("ShowWindow")
	procShowWindowAsync             = modUser32.NewProc("ShowWindowAsync")
	procSendMessageTimeoutW         = modUser32.NewProc("SendMessageTimeoutW")
	procSetForegroundWindow         = modUser32.NewProc("SetForegroundWindow")
	procSystemParametersInfoW       = modUser32.NewProc("SystemParametersInfoW")
	procGetWindow                   = modUser32.NewProc("GetWindow")
	procGetClassNameW               = modUser32.NewProc("GetClassNameW")
	procEnumChildWindows            = modUser32.NewProc("EnumChildWindows")
	procSetProcessDpiAwarenessContext = modUser32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDPIAware          = modUser32.NewProc("SetProcessDPIAware")

	procOpenProcessToken      = modAdvapi32.NewProc("OpenProcessToken")
	procGetTokenInformation   = modAdvapi32.NewProc("GetTokenInformation")
	procLookupPrivilegeValueW = modAdvapi32.NewProc("LookupPrivilegeValueW")
	procAdjustTokenPrivileges = modAdvapi32.NewProc("AdjustTokenPrivileges")
	procRegCreateKeyExW       = modAdvapi32.NewProc("RegCreateKeyExW")
	procRegOpenKeyExW         = modAdvapi32.NewProc("RegOpenKeyExW")
	procRegQueryValueExW      = modAdvapi32.NewProc("RegQueryValueExW")
	procRegSetValueExW        = modAdvapi32.NewProc("RegSetValueExW")
	procRegDeleteValueW       = modAdvapi32.NewProc("RegDeleteValueW")
	procRegCloseKey           = modAdvapi32.NewProc("RegCloseKey")

	procNtSetSystemInformation = modNtdll.NewProc("NtSetSystemInformation")

	procPowerGetActiveScheme   = modPowrprof.NewProc("PowerGetActiveScheme")
	procPowerSetActiveScheme   = modPowrprof.NewProc("PowerSetActiveScheme")
	procPowerReadACValueIndex  = modPowrprof.NewProc("PowerReadACValueIndex")
	procPowerWriteACValueIndex = modPowrprof.NewProc("PowerWriteACValueIndex")
	procPowerReadDCValueIndex  = modPowrprof.NewProc("PowerReadDCValueIndex")
	procPowerWriteDCValueIndex = modPowrprof.NewProc("PowerWriteDCValueIndex")

	procShellExecuteW = modShell32.NewProc("ShellExecuteW")
)

const (
	processQueryLimitedInfo = 0x1000
	processVMRead           = 0x0010
	processSetQuota         = 0x0100
	processSetInformation   = 0x0200
	processSetLimitedInfo   = 0x2000
	processTerminate        = 0x0001

	tokenAdjustPrivileges = 0x0020
	tokenQuery            = 0x0008
	sePrivilegeEnabled    = 0x00000002

	errorAlreadyExists = 183

	hkeyCurrentUser  = uintptr(0x80000001)
	hkeyLocalMachine = uintptr(0x80000002)
	keyRead          = 0x20019
	keyWrite         = 0x20006
	keyAllAccess     = 0xF003F
	regSZ            = 1
	regMultiSZ       = 7
	regDWORD         = 4
)

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

type processMemoryCountersEx struct {
	CB                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
	PrivateUsage               uintptr
}

type processPowerThrottlingState struct {
	Version     uint32
	ControlMask uint32
	StateMask   uint32
}

type jobObjectCpuRateControlInfo struct {
	ControlFlags uint32
	CpuRate      uint32
}

type luid struct {
	LowPart  uint32
	HighPart int32
}

type luidAndAttributes struct {
	Luid       luid
	Attributes uint32
}

type tokenPrivileges struct {
	PrivilegeCount uint32
	Privileges     [1]luidAndAttributes
}

type memoryCombineInfoEx struct {
	Handle        uintptr
	PagesCombined uintptr
	Flags         uint32
	_             uint32
}

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

var (
	guidProcessorSubgroup = guid{0x54533251, 0x82be, 0x4824, [8]byte{0x96, 0xc1, 0x47, 0xb6, 0x0b, 0x74, 0x0d, 0x00}}
	guidPerfBoostMode     = guid{0xbe337238, 0x0d82, 0x4146, [8]byte{0xa9, 0x60, 0x4f, 0x37, 0x49, 0xd4, 0x70, 0xc7}}
	guidProcThrottleMax   = guid{0xbc5038f7, 0x23e0, 0x4960, [8]byte{0x96, 0xda, 0x33, 0xab, 0xaf, 0x59, 0x35, 0xec}}
)

var (
	cpuSampleMu   sync.Mutex
	prevIdle      uint64
	prevKernel    uint64
	prevUser      uint64
	hasPrevSample bool
)

func IsWindows() bool { return true }

func IsAdmin() bool {
	var token syscall.Handle
	curProc, _ := syscall.GetCurrentProcess()
	r1, _, _ := procOpenProcessToken.Call(uintptr(curProc), tokenQuery, uintptr(unsafe.Pointer(&token)))
	if r1 == 0 {
		return false
	}
	defer syscall.CloseHandle(token)

	var elevation uint32
	var retLen uint32
	const tokenElevation = 20
	r1, _, _ = procGetTokenInformation.Call(
		uintptr(token),
		tokenElevation,
		uintptr(unsafe.Pointer(&elevation)),
		unsafe.Sizeof(elevation),
		uintptr(unsafe.Pointer(&retLen)),
	)
	if r1 == 0 {
		return false
	}
	return elevation != 0
}

func RelaunchAsAdmin(extraArgs string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	verb, _ := syscall.UTF16PtrFromString("runas")
	file, _ := syscall.UTF16PtrFromString(exe)
	dir, _ := syscall.UTF16PtrFromString(filepath.Dir(exe))
	var params *uint16
	if extraArgs != "" {
		params, _ = syscall.UTF16PtrFromString(extraArgs)
	}
	r1, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		uintptr(unsafe.Pointer(params)),
		uintptr(unsafe.Pointer(dir)),
		uintptr(SWShowNormal),
	)
	if r1 <= 32 {
		return fmt.Errorf("ShellExecuteW runas gagal (code %d): %v", r1, callErr)
	}
	return nil
}

func GetSystemMemory() (SystemMemory, error) {
	var ms memoryStatusEx
	ms.Length = uint32(unsafe.Sizeof(ms))
	r1, _, err := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms)))
	if r1 == 0 {
		return SystemMemory{}, err
	}
	mb := uint64(1024 * 1024)
	totalPhys := ms.TotalPhys / mb
	availPhys := ms.AvailPhys / mb
	usedPhys := uint64(0)
	if totalPhys >= availPhys {
		usedPhys = totalPhys - availPhys
	}
	totalCommit := ms.TotalPageFile / mb
	availCommit := ms.AvailPageFile / mb
	usedCommit := uint64(0)
	if totalCommit >= availCommit {
		usedCommit = totalCommit - availCommit
	}
	commitPct := 0.0
	if totalCommit > 0 {
		commitPct = float64(usedCommit) * 100.0 / float64(totalCommit)
	}
	pagefileMB := uint64(0)
	if totalCommit > totalPhys {
		pagefileMB = totalCommit - totalPhys
	}
	return SystemMemory{
		MemoryLoadPct:  ms.MemoryLoad,
		TotalPhysMB:    totalPhys,
		AvailPhysMB:    availPhys,
		UsedPhysMB:     usedPhys,
		TotalCommitMB:  totalCommit,
		AvailCommitMB:  availCommit,
		UsedCommitMB:   usedCommit,
		CommitLoadPct:  commitPct,
		PagefileSizeMB: pagefileMB,
	}, nil
}

func filetimeToU64(ft syscall.Filetime) uint64 {
	return (uint64(ft.HighDateTime) << 32) | uint64(ft.LowDateTime)
}

func GetSystemCPUPercent() float64 {
	var idle, kernel, user syscall.Filetime
	r1, _, _ := procGetSystemTimes.Call(
		uintptr(unsafe.Pointer(&idle)),
		uintptr(unsafe.Pointer(&kernel)),
		uintptr(unsafe.Pointer(&user)),
	)
	if r1 == 0 {
		return 0
	}
	curIdle := filetimeToU64(idle)
	curKernel := filetimeToU64(kernel)
	curUser := filetimeToU64(user)

	cpuSampleMu.Lock()
	defer cpuSampleMu.Unlock()
	if !hasPrevSample {
		prevIdle, prevKernel, prevUser = curIdle, curKernel, curUser
		hasPrevSample = true
		return 0
	}
	dIdle := curIdle - prevIdle
	dKernel := curKernel - prevKernel
	dUser := curUser - prevUser
	prevIdle, prevKernel, prevUser = curIdle, curKernel, curUser

	total := dKernel + dUser
	if total == 0 {
		return 0
	}
	busy := total - dIdle
	pct := float64(busy) * 100.0 / float64(total)
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return pct
}

func ListProcessesByNames(names []string) ([]ProcessEntry, error) {
	want := make(map[string]bool, len(names))
	for _, n := range names {
		want[strings.ToLower(n)] = true
	}
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer syscall.CloseHandle(snap)

	var pe syscall.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := syscall.Process32First(snap, &pe); err != nil {
		return nil, err
	}
	var out []ProcessEntry
	for {
		exe := syscall.UTF16ToString(pe.ExeFile[:])
		if len(want) == 0 || want[strings.ToLower(exe)] {
			ws, priv := GetProcessMemory(pe.ProcessID)
			path := GetProcessPath(pe.ProcessID)
			out = append(out, ProcessEntry{
				PID:         pe.ProcessID,
				ParentPID:   pe.ParentProcessID,
				ExeName:     exe,
				FullPath:    path,
				Threads:     pe.Threads,
				WorkingSetB: ws,
				PrivateB:    priv,
			})
		}
		if err := syscall.Process32Next(snap, &pe); err != nil {
			break
		}
	}
	return out, nil
}

func GetProcessMemory(pid uint32) (workingSet uint64, privateBytes uint64) {
	h, err := syscall.OpenProcess(processQueryLimitedInfo|processVMRead, false, pid)
	if err != nil {
		h, err = syscall.OpenProcess(processQueryLimitedInfo, false, pid)
		if err != nil {
			return 0, 0
		}
	}
	defer syscall.CloseHandle(h)

	var pmc processMemoryCountersEx
	pmc.CB = uint32(unsafe.Sizeof(pmc))
	r1, _, _ := procK32GetProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.CB))
	if r1 == 0 {
		return 0, 0
	}
	return uint64(pmc.WorkingSetSize), uint64(pmc.PrivateUsage)
}

func GetProcessPath(pid uint32) string {
	h, err := syscall.OpenProcess(processQueryLimitedInfo, false, pid)
	if err != nil {
		return ""
	}
	defer syscall.CloseHandle(h)

	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	r1, _, _ := procQueryFullProcessImgNameW.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r1 == 0 || size == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:size])
}

// GetProcessCreationTime returns the UTC creation timestamp of a running Windows process.
func GetProcessCreationTime(pid uint32) (time.Time, bool) {
	if pid == 0 {
		return time.Time{}, false
	}
	h, err := syscall.OpenProcess(processQueryLimitedInfo, false, pid)
	if err != nil {
		return time.Time{}, false
	}
	defer syscall.CloseHandle(h)

	var creation, exit, kernel, user syscall.Filetime
	if err := syscall.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return time.Time{}, false
	}
	ns := creation.Nanoseconds()
	if ns <= 0 {
		return time.Time{}, false
	}
	return time.Unix(0, ns).UTC(), true
}

func TrimWorkingSet(pid uint32) error {
	h, err := syscall.OpenProcess(processSetQuota|processQueryLimitedInfo, false, pid)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(h)

	negOne := ^uintptr(0)
	_, _, _ = procSetProcessWorkingSetEx.Call(uintptr(h), negOne, negOne, 0)
	r1, _, callErr := procK32EmptyWorkingSet.Call(uintptr(h))
	if r1 == 0 {
		return callErr
	}
	return nil
}

func SetProcessPriority(pid uint32, priorityClass uint32) error {
	h, err := syscall.OpenProcess(processSetInformation, false, pid)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(h)
	r1, _, callErr := procSetPriorityClass.Call(uintptr(h), uintptr(priorityClass))
	if r1 == 0 {
		return callErr
	}
	return nil
}

func SetProcessEcoQoS(pid uint32, enable bool) error {
	h, err := syscall.OpenProcess(processSetInformation, false, pid)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(h)

	state := processPowerThrottlingState{
		Version:     1,
		ControlMask: 1, // PROCESS_POWER_THROTTLING_EXECUTION_SPEED
		StateMask:   0,
	}
	if enable {
		state.StateMask = 1
	}
	const processPowerThrottling = 4
	r1, _, callErr := procSetProcessInformation.Call(
		uintptr(h),
		processPowerThrottling,
		uintptr(unsafe.Pointer(&state)),
		unsafe.Sizeof(state),
	)
	if r1 == 0 {
		return callErr
	}
	return nil
}

func CreateAndCapJobObject(pid uint32, cpuPercent int) (uintptr, error) {
	if cpuPercent < 1 {
		cpuPercent = 1
	}
	if cpuPercent > 100 {
		cpuPercent = 100
	}
	hJob, _, callErr := procCreateJobObjectW.Call(0, 0)
	if hJob == 0 {
		return 0, fmt.Errorf("CreateJobObjectW: %v", callErr)
	}
	if err := UpdateJobCpuCap(hJob, cpuPercent, true); err != nil {
		_ = syscall.CloseHandle(syscall.Handle(hJob))
		return 0, err
	}
	hProc, err := syscall.OpenProcess(processSetQuota|processTerminate, false, pid)
	if err != nil {
		_ = syscall.CloseHandle(syscall.Handle(hJob))
		return 0, err
	}
	defer syscall.CloseHandle(hProc)

	r1, _, callErr := procAssignProcessToJobObject.Call(hJob, uintptr(hProc))
	if r1 == 0 {
		_ = syscall.CloseHandle(syscall.Handle(hJob))
		return 0, fmt.Errorf("AssignProcessToJobObject(pid=%d): %v", pid, callErr)
	}
	return hJob, nil
}

func UpdateJobCpuCap(hJob uintptr, cpuPercent int, enable bool) error {
	if cpuPercent < 1 {
		cpuPercent = 1
	}
	if cpuPercent > 100 {
		cpuPercent = 100
	}
	info := jobObjectCpuRateControlInfo{}
	if enable {
		// JOB_OBJECT_CPU_RATE_CONTROL_ENABLE (0x1) | JOB_OBJECT_CPU_RATE_CONTROL_HARD_CAP (0x4)
		info.ControlFlags = 0x1 | 0x4
		info.CpuRate = uint32(cpuPercent * 100)
	}
	const jobObjectCpuRateControlInformation = 15
	r1, _, callErr := procSetInformationJobObject.Call(
		hJob,
		jobObjectCpuRateControlInformation,
		uintptr(unsafe.Pointer(&info)),
		unsafe.Sizeof(info),
	)
	if r1 == 0 {
		return fmt.Errorf("SetInformationJobObject: %v", callErr)
	}
	return nil
}

func CloseHandle(h uintptr) {
	if h != 0 {
		_ = syscall.CloseHandle(syscall.Handle(h))
	}
}

func DetectCpuTopology() CpuTopology {
	var retLen uint32
	_, _, _ = procGetSystemCpuSetInfo.Call(0, 0, uintptr(unsafe.Pointer(&retLen)), 0, 0)
	if retLen == 0 {
		return CpuTopology{}
	}
	buf := make([]byte, retLen)
	r1, _, _ := procGetSystemCpuSetInfo.Call(
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(retLen),
		uintptr(unsafe.Pointer(&retLen)),
		0,
		0,
	)
	if r1 == 0 {
		return CpuTopology{}
	}

	type cpuEntry struct {
		id  uint32
		eff uint8
	}
	var entries []cpuEntry
	minEff := uint8(255)
	maxEff := uint8(0)
	for off := uint32(0); off+32 <= retLen; {
		size := *(*uint32)(unsafe.Pointer(&buf[off]))
		if size < 24 || off+size > retLen {
			break
		}
		typ := *(*uint32)(unsafe.Pointer(&buf[off+4]))
		if typ == 0 {
			id := *(*uint32)(unsafe.Pointer(&buf[off+8]))
			eff := buf[off+18]
			entries = append(entries, cpuEntry{id: id, eff: eff})
			if eff < minEff {
				minEff = eff
			}
			if eff > maxEff {
				maxEff = eff
			}
		}
		off += size
	}

	topo := CpuTopology{TotalLogical: len(entries)}
	if len(entries) == 0 {
		return topo
	}
	if maxEff > minEff {
		topo.IsHybrid = true
		for _, e := range entries {
			if e.eff == minEff {
				topo.ECoreIDs = append(topo.ECoreIDs, e.id)
			} else {
				topo.PCoreCount++
			}
		}
		topo.ECoreCount = len(topo.ECoreIDs)
		topo.QuarantineIDs = topo.ECoreIDs
	} else {
		// Homogeneous CPU: reserve first 2 logical processors for OS/UI, quarantine Roblox to remaining cores.
		start := 2
		if len(entries) <= 4 {
			start = 1
		}
		if len(entries) <= 2 {
			start = 0
		}
		for i := start; i < len(entries); i++ {
			topo.QuarantineIDs = append(topo.QuarantineIDs, entries[i].id)
		}
	}
	return topo
}

func SetProcessCpuSets(pid uint32, ids []uint32) error {
	h, err := syscall.OpenProcess(processSetLimitedInfo, false, pid)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(h)

	var ptr uintptr
	if len(ids) > 0 {
		ptr = uintptr(unsafe.Pointer(&ids[0]))
	}
	r1, _, callErr := procSetProcessDefaultCpuSets.Call(uintptr(h), ptr, uintptr(len(ids)))
	if r1 == 0 {
		return callErr
	}
	return nil
}

func EnablePrivilege(name string) error {
	var token syscall.Handle
	curProc, _ := syscall.GetCurrentProcess()
	r1, _, err := procOpenProcessToken.Call(uintptr(curProc), tokenAdjustPrivileges|tokenQuery, uintptr(unsafe.Pointer(&token)))
	if r1 == 0 {
		return fmt.Errorf("OpenProcessToken: %v", err)
	}
	defer syscall.CloseHandle(token)

	privName, _ := syscall.UTF16PtrFromString(name)
	var id luid
	r1, _, err = procLookupPrivilegeValueW.Call(0, uintptr(unsafe.Pointer(privName)), uintptr(unsafe.Pointer(&id)))
	if r1 == 0 {
		return fmt.Errorf("LookupPrivilegeValueW(%s): %v", name, err)
	}
	tp := tokenPrivileges{
		PrivilegeCount: 1,
		Privileges: [1]luidAndAttributes{
			{Luid: id, Attributes: sePrivilegeEnabled},
		},
	}
	r1, _, err = procAdjustTokenPrivileges.Call(
		uintptr(token),
		0,
		uintptr(unsafe.Pointer(&tp)),
		unsafe.Sizeof(tp),
		0,
		0,
	)
	if r1 == 0 {
		return fmt.Errorf("AdjustTokenPrivileges(%s): %v", name, err)
	}
	return nil
}

func KernelPurgeStandby(lowPriorityOnly bool) error {
	if !IsAdmin() {
		return fmt.Errorf("membutuhkan hak Administrator")
	}
	_ = EnablePrivilege("SeProfileSingleProcessPrivilege")
	_ = EnablePrivilege("SeIncreaseQuotaPrivilege")

	const systemMemoryListInformation = 80
	cmd := uint32(4) // MemoryPurgeStandbyList
	if lowPriorityOnly {
		cmd = 5 // MemoryPurgeLowPriorityStandbyList
	}
	status, _, _ := procNtSetSystemInformation.Call(
		systemMemoryListInformation,
		uintptr(unsafe.Pointer(&cmd)),
		unsafe.Sizeof(cmd),
	)
	if status != 0 {
		return fmt.Errorf("NtSetSystemInformation(Standby=%d) NTSTATUS=0x%X", cmd, status)
	}
	return nil
}

func KernelPageCombining() (savedMB float64, err error) {
	if !IsAdmin() {
		return 0, fmt.Errorf("membutuhkan hak Administrator")
	}
	_ = EnablePrivilege("SeProfileSingleProcessPrivilege")
	_ = EnablePrivilege("SeIncreaseQuotaPrivilege")

	const systemCombinePhysicalMemoryInformation = 130
	var info memoryCombineInfoEx
	status, _, _ := procNtSetSystemInformation.Call(
		systemCombinePhysicalMemoryInformation,
		uintptr(unsafe.Pointer(&info)),
		unsafe.Sizeof(info),
	)
	if status != 0 {
		return 0, fmt.Errorf("NtSetSystemInformation(PageCombining) NTSTATUS=0x%X", status)
	}
	savedBytes := uint64(info.PagesCombined) * 4096
	return float64(savedBytes) / (1024.0 * 1024.0), nil
}

func SetCoolMode(enable bool, maxCpuPct uint32, backup *CoolModeBackup) error {
	var schemePtr *guid
	r1, _, _ := procPowerGetActiveScheme.Call(0, uintptr(unsafe.Pointer(&schemePtr)))
	if r1 != 0 || schemePtr == nil {
		return fmt.Errorf("PowerGetActiveScheme gagal (code %d)", r1)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(schemePtr)))

	if enable {
		if !backup.HasBackup {
			var bAC, bDC, tAC, tDC uint32
			_, _, _ = procPowerReadACValueIndex.Call(0, uintptr(unsafe.Pointer(schemePtr)), uintptr(unsafe.Pointer(&guidProcessorSubgroup)), uintptr(unsafe.Pointer(&guidPerfBoostMode)), uintptr(unsafe.Pointer(&bAC)))
			_, _, _ = procPowerReadDCValueIndex.Call(0, uintptr(unsafe.Pointer(schemePtr)), uintptr(unsafe.Pointer(&guidProcessorSubgroup)), uintptr(unsafe.Pointer(&guidPerfBoostMode)), uintptr(unsafe.Pointer(&bDC)))
			_, _, _ = procPowerReadACValueIndex.Call(0, uintptr(unsafe.Pointer(schemePtr)), uintptr(unsafe.Pointer(&guidProcessorSubgroup)), uintptr(unsafe.Pointer(&guidProcThrottleMax)), uintptr(unsafe.Pointer(&tAC)))
			_, _, _ = procPowerReadDCValueIndex.Call(0, uintptr(unsafe.Pointer(schemePtr)), uintptr(unsafe.Pointer(&guidProcessorSubgroup)), uintptr(unsafe.Pointer(&guidProcThrottleMax)), uintptr(unsafe.Pointer(&tDC)))
			if tAC == 0 {
				tAC = 100
			}
			if tDC == 0 {
				tDC = 100
			}
			backup.OrigBoostAC = bAC
			backup.OrigBoostDC = bDC
			backup.OrigThrottleAC = tAC
			backup.OrigThrottleDC = tDC
			backup.HasBackup = true
		}
		if maxCpuPct < 50 || maxCpuPct > 99 {
			maxCpuPct = 95
		}
		_, _, _ = procPowerWriteACValueIndex.Call(0, uintptr(unsafe.Pointer(schemePtr)), uintptr(unsafe.Pointer(&guidProcessorSubgroup)), uintptr(unsafe.Pointer(&guidPerfBoostMode)), 0)
		_, _, _ = procPowerWriteDCValueIndex.Call(0, uintptr(unsafe.Pointer(schemePtr)), uintptr(unsafe.Pointer(&guidProcessorSubgroup)), uintptr(unsafe.Pointer(&guidPerfBoostMode)), 0)
		_, _, _ = procPowerWriteACValueIndex.Call(0, uintptr(unsafe.Pointer(schemePtr)), uintptr(unsafe.Pointer(&guidProcessorSubgroup)), uintptr(unsafe.Pointer(&guidProcThrottleMax)), uintptr(maxCpuPct))
		_, _, _ = procPowerWriteDCValueIndex.Call(0, uintptr(unsafe.Pointer(schemePtr)), uintptr(unsafe.Pointer(&guidProcessorSubgroup)), uintptr(unsafe.Pointer(&guidProcThrottleMax)), uintptr(maxCpuPct))
		_, _, _ = procPowerSetActiveScheme.Call(0, uintptr(unsafe.Pointer(schemePtr)))
		backup.Active = true
		backup.MaxCpuPct = maxCpuPct
		return nil
	}

	if backup.HasBackup {
		_, _, _ = procPowerWriteACValueIndex.Call(0, uintptr(unsafe.Pointer(schemePtr)), uintptr(unsafe.Pointer(&guidProcessorSubgroup)), uintptr(unsafe.Pointer(&guidPerfBoostMode)), uintptr(backup.OrigBoostAC))
		_, _, _ = procPowerWriteDCValueIndex.Call(0, uintptr(unsafe.Pointer(schemePtr)), uintptr(unsafe.Pointer(&guidProcessorSubgroup)), uintptr(unsafe.Pointer(&guidPerfBoostMode)), uintptr(backup.OrigBoostDC))
		_, _, _ = procPowerWriteACValueIndex.Call(0, uintptr(unsafe.Pointer(schemePtr)), uintptr(unsafe.Pointer(&guidProcessorSubgroup)), uintptr(unsafe.Pointer(&guidProcThrottleMax)), uintptr(backup.OrigThrottleAC))
		_, _, _ = procPowerWriteDCValueIndex.Call(0, uintptr(unsafe.Pointer(schemePtr)), uintptr(unsafe.Pointer(&guidProcessorSubgroup)), uintptr(unsafe.Pointer(&guidProcThrottleMax)), uintptr(backup.OrigThrottleDC))
		_, _, _ = procPowerSetActiveScheme.Call(0, uintptr(unsafe.Pointer(schemePtr)))
	}
	backup.Active = false
	return nil
}

var (
	enumPIDsMu     sync.Mutex
	enumPIDsOnce   sync.Once
	enumPIDsCB     uintptr
	enumPIDsFilter map[uint32]bool
	enumPIDsResult []WindowInfo
)

func getWindowClassName(hwnd uintptr) string {
	var buf [64]uint16
	n, _, _ := procGetClassNameW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

func getWindowText(hwnd uintptr) string {
	tLen, _, _ := procGetWindowTextLengthW.Call(hwnd)
	if tLen == 0 || tLen > 4096 {
		return ""
	}
	buf := make([]uint16, tLen+1)
	procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf)
}

func enumPIDsCallback(hwnd uintptr, lparam uintptr) uintptr {
	var pid uint32
	procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if !enumPIDsFilter[pid] {
		return 1
	}
	// Skip owned/tool windows and native #32770 MessageBox error dialogs (handled separately by FindRobloxErrorDialogs)
	owner, _, _ := procGetWindow.Call(hwnd, 4) // GW_OWNER
	if owner != 0 {
		return 1
	}
	if getWindowClassName(hwnd) == "#32770" {
		return 1
	}
	title := getWindowText(hwnd)
	vis, _, _ := procIsWindowVisible.Call(hwnd)
	if title == "" && vis == 0 {
		return 1
	}
	mini, _, _ := procIsIconic.Call(hwnd)
	hung, _, _ := procIsHungAppWindow.Call(hwnd)
	var rc Rect
	procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	enumPIDsResult = append(enumPIDsResult, WindowInfo{
		HWND:      hwnd,
		PID:       pid,
		Title:     title,
		Visible:   vis != 0,
		Minimized: mini != 0,
		Hung:      hung != 0,
		X:         rc.Left,
		Y:         rc.Top,
		Width:     rc.Right - rc.Left,
		Height:    rc.Bottom - rc.Top,
	})
	return 1
}

func EnumWindowsForPIDs(pids map[uint32]bool) []WindowInfo {
	if len(pids) == 0 {
		return nil
	}
	enumPIDsMu.Lock()
	defer enumPIDsMu.Unlock()

	enumPIDsOnce.Do(func() {
		enumPIDsCB = syscall.NewCallback(enumPIDsCallback)
	})
	enumPIDsFilter = pids
	enumPIDsResult = nil
	procEnumWindows.Call(enumPIDsCB, 0)
	out := enumPIDsResult
	enumPIDsFilter = nil
	enumPIDsResult = nil
	return out
}

var (
	errDlgMu     sync.Mutex
	errDlgOnce   sync.Once
	errDlgCB     uintptr
	errDlgChildCB uintptr
	errDlgParts  []string
	errDlgResult []RobloxErrorDialog
)

func enumDialogChildCallback(hwnd uintptr, lparam uintptr) uintptr {
	cls := strings.ToLower(getWindowClassName(hwnd))
	if cls == "button" {
		return 1
	}
	txt := strings.TrimSpace(getWindowText(hwnd))
	if txt != "" {
		errDlgParts = append(errDlgParts, txt)
	}
	return 1
}

func enumRobloxErrorDialogCallback(hwnd uintptr, lparam uintptr) uintptr {
	vis, _, _ := procIsWindowVisible.Call(hwnd)
	if vis == 0 {
		return 1
	}
	if getWindowClassName(hwnd) != "#32770" {
		return 1
	}
	var pid uint32
	procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return 1
	}
	exePath := GetProcessPath(pid)
	if !IsRobloxDialogProcess(exePath) {
		return 1
	}
	title := strings.TrimSpace(getWindowText(hwnd))
	errDlgParts = nil
	procEnumChildWindows.Call(hwnd, errDlgChildCB, 0)
	body := strings.TrimSpace(strings.Join(errDlgParts, "\n"))
	errDlgParts = nil

	if isErr, code := ClassifyRobloxErrorDialog(title, body); isErr {
		errDlgResult = append(errDlgResult, RobloxErrorDialog{
			HWND:    hwnd,
			PID:     pid,
			ExeName: filepath.Base(exePath),
			Title:   title,
			Body:    body,
			Code:    code,
		})
	}
	return 1
}

// FindRobloxErrorDialogs scans visible native Windows #32770 MessageBoxes owned by Roblox
// processes (such as "Authentication Failed — Error Code: 403" or "Roblox Crash").
func FindRobloxErrorDialogs() []RobloxErrorDialog {
	errDlgMu.Lock()
	defer errDlgMu.Unlock()

	errDlgOnce.Do(func() {
		errDlgChildCB = syscall.NewCallback(enumDialogChildCallback)
		errDlgCB = syscall.NewCallback(enumRobloxErrorDialogCallback)
	})
	errDlgResult = nil
	procEnumWindows.Call(errDlgCB, 0)
	out := errDlgResult
	errDlgResult = nil
	return out
}

// DismissAndTerminateDialog closes a blocking Roblox error MessageBox via WM_CLOSE and
// terminates its owning Roblox process so no zombie PID remains stuck on screen.
func DismissAndTerminateDialog(d RobloxErrorDialog) error {
	if d.HWND != 0 {
		const wmClose = 0x0010
		const smtoAbortIfHung = 0x0002
		var result uintptr
		procSendMessageTimeoutW.Call(
			d.HWND,
			wmClose,
			0,
			0,
			smtoAbortIfHung,
			300,
			uintptr(unsafe.Pointer(&result)),
		)
	}
	if d.PID != 0 {
		time.Sleep(120 * time.Millisecond)
		_ = TerminatePID(d.PID)
	}
	return nil
}

func InitDPIAwareness() {
	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 == (HANDLE)-4
	if procSetProcessDpiAwarenessContext.Find() == nil {
		const dpiCtxPerMonitorV2 = ^uintptr(3)
		r1, _, _ := procSetProcessDpiAwarenessContext.Call(dpiCtxPerMonitorV2)
		if r1 != 0 {
			return
		}
	}
	if procSetProcessDPIAware.Find() == nil {
		procSetProcessDPIAware.Call()
	}
}

func GetDiskSpaceGB(path string) (float64, float64) {
	p := strings.TrimSpace(path)
	if p == "" {
		p = `C:\`
	}
	ptr, err := syscall.UTF16PtrFromString(p)
	if err != nil {
		return 0, 0
	}
	var freeAvail, totalBytes, totalFree uint64
	r1, _, _ := procGetDiskFreeSpaceExW.Call(
		uintptr(unsafe.Pointer(ptr)),
		uintptr(unsafe.Pointer(&freeAvail)),
		uintptr(unsafe.Pointer(&totalBytes)),
		uintptr(unsafe.Pointer(&totalFree)),
	)
	if r1 == 0 || totalBytes == 0 {
		return 0, 0
	}
	const gb = 1024.0 * 1024.0 * 1024.0
	return float64(freeAvail) / gb, float64(totalBytes) / gb
}

func GetWorkArea() Rect {
	var rc Rect
	const spiGetWorkArea = 0x0030
	r1, _, _ := procSystemParametersInfoW.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&rc)), 0)
	if r1 == 0 || rc.Right <= rc.Left || rc.Bottom <= rc.Top {
		return Rect{Left: 0, Top: 0, Right: 1920, Bottom: 1040}
	}
	return rc
}

func MoveResizeWindow(hwnd uintptr, x, y, w, h int32) error {
	hung, _, _ := procIsHungAppWindow.Call(hwnd)
	if hung != 0 {
		return fmt.Errorf("jendela sedang Not Responding")
	}
	mini, _, _ := procIsIconic.Call(hwnd)
	maxed, _, _ := procIsZoomed.Call(hwnd)
	if mini != 0 || maxed != 0 {
		// Restore minimized/maximized windows first and give Windows DWM a brief settle pause
		procShowWindowAsync.Call(hwnd, uintptr(SWRestore))
		time.Sleep(40 * time.Millisecond)
	}
	// SWP_NOZORDER | SWP_NOACTIVATE | SWP_FRAMECHANGED | SWP_NOSENDCHANGING:
	// SWP_NOSENDCHANGING (0x0400) bypasses Roblox's WM_WINDOWPOSCHANGING min-size clamp (~800x600)
	// so Micro (320x200), Ultra-Micro (240x150), and Auto-Grid resize reliably on Windows 10/11!
	const swpNoZOrder = 0x0004
	const swpNoActivate = 0x0010
	const swpFrameChanged = 0x0020
	const swpNoSendChanging = 0x0400
	r1, _, lastErr := procSetWindowPos.Call(
		hwnd,
		0,
		uintptr(int64(x)),
		uintptr(int64(y)),
		uintptr(int64(w)),
		uintptr(int64(h)),
		swpNoZOrder|swpNoActivate|swpFrameChanged|swpNoSendChanging,
	)
	if r1 == 0 {
		if errno, ok := lastErr.(syscall.Errno); ok && errno == 5 {
			return ErrWindowAccessDenied
		}
		return fmt.Errorf("SetWindowPos gagal: %v", lastErr)
	}
	return nil
}

func ShowWindowCmd(hwnd uintptr, cmd int32) {
	procShowWindowAsync.Call(hwnd, uintptr(cmd))
}

func SetWindowTitle(hwnd uintptr, title string) {
	hung, _, _ := procIsHungAppWindow.Call(hwnd)
	if hung != 0 {
		return
	}
	p, _ := syscall.UTF16PtrFromString(title)
	const wmSetText = 0x000C
	const smtoAbortIfHung = 0x0002
	var result uintptr
	procSendMessageTimeoutW.Call(
		hwnd,
		wmSetText,
		0,
		uintptr(unsafe.Pointer(p)),
		smtoAbortIfHung,
		400,
		uintptr(unsafe.Pointer(&result)),
	)
}

func FocusWindow(hwnd uintptr) {
	procShowWindowAsync.Call(hwnd, uintptr(SWRestore))
	procSetForegroundWindow.Call(hwnd)
}

func TerminatePID(pid uint32) error {
	h, err := syscall.OpenProcess(processTerminate, false, pid)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(h)
	return syscall.TerminateProcess(h, 1)
}

// CreateSingletonEvent creates a named Windows Mutex with the ROBLOX_singletonEvent name.
// Holding a Mutex (instead of an Event) with that name blocks Roblox's CreateEvent("ROBLOX_singletonEvent")
// via Windows Object Manager type mismatch (ERROR_INVALID_HANDLE), allowing unlimited instances
// without newer Roblox clients signaling and closing older ones.
func CreateSingletonEvent(name string) (handle uintptr, alreadyExists bool, err error) {
	return CreateSingletonMutex(name)
}

func CreateSingletonMutex(name string) (handle uintptr, alreadyExists bool, err error) {
	p, _ := syscall.UTF16PtrFromString(name)
	r1, _, callErr := procCreateMutexW.Call(0, 1, uintptr(unsafe.Pointer(p)))
	if r1 == 0 {
		return 0, false, callErr
	}
	if errno, ok := callErr.(syscall.Errno); ok && errno == errorAlreadyExists {
		return r1, true, nil
	}
	return r1, false, nil
}

func ReleaseAndCloseMutex(h uintptr) {
	if h != 0 {
		_, _, _ = procReleaseMutex.Call(h)
		_ = syscall.CloseHandle(syscall.Handle(h))
	}
}

// Registry helpers (DirectX UserGpuPreferences & Memory Management)

func RegSetHKCUSZ(subKey, valueName, data string) error {
	sk, _ := syscall.UTF16PtrFromString(subKey)
	var hKey uintptr
	r1, _, _ := procRegCreateKeyExW.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(sk)), 0, 0, 0, keyWrite, 0, uintptr(unsafe.Pointer(&hKey)), 0)
	if r1 != 0 {
		return fmt.Errorf("RegCreateKeyExW error %d", r1)
	}
	defer procRegCloseKey.Call(hKey)

	vn, _ := syscall.UTF16PtrFromString(valueName)
	u16, _ := syscall.UTF16FromString(data)
	r1, _, _ = procRegSetValueExW.Call(hKey, uintptr(unsafe.Pointer(vn)), 0, regSZ, uintptr(unsafe.Pointer(&u16[0])), uintptr(len(u16)*2))
	if r1 != 0 {
		return fmt.Errorf("RegSetValueExW error %d", r1)
	}
	return nil
}

func RegDeleteHKCUValue(subKey, valueName string) error {
	sk, _ := syscall.UTF16PtrFromString(subKey)
	var hKey uintptr
	r1, _, _ := procRegOpenKeyExW.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(sk)), 0, keyWrite, uintptr(unsafe.Pointer(&hKey)))
	if r1 != 0 {
		return nil
	}
	defer procRegCloseKey.Call(hKey)
	vn, _ := syscall.UTF16PtrFromString(valueName)
	_, _, _ = procRegDeleteValueW.Call(hKey, uintptr(unsafe.Pointer(vn)))
	return nil
}

func RegReadHKLMStringList(subKey, valueName string) ([]string, error) {
	sk, _ := syscall.UTF16PtrFromString(subKey)
	var hKey uintptr
	r1, _, _ := procRegOpenKeyExW.Call(hkeyLocalMachine, uintptr(unsafe.Pointer(sk)), 0, keyRead, uintptr(unsafe.Pointer(&hKey)))
	if r1 != 0 {
		return nil, fmt.Errorf("RegOpenKeyExW error %d", r1)
	}
	defer procRegCloseKey.Call(hKey)

	vn, _ := syscall.UTF16PtrFromString(valueName)
	var typ, size uint32
	r1, _, _ = procRegQueryValueExW.Call(hKey, uintptr(unsafe.Pointer(vn)), 0, uintptr(unsafe.Pointer(&typ)), 0, uintptr(unsafe.Pointer(&size)))
	if r1 != 0 || size == 0 {
		return nil, fmt.Errorf("RegQueryValueExW error %d", r1)
	}
	buf := make([]uint16, size/2+1)
	r1, _, _ = procRegQueryValueExW.Call(hKey, uintptr(unsafe.Pointer(vn)), 0, uintptr(unsafe.Pointer(&typ)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if r1 != 0 {
		return nil, fmt.Errorf("RegQueryValueExW data error %d", r1)
	}
	var res []string
	start := 0
	for i := 0; i < len(buf); i++ {
		if buf[i] == 0 {
			if i > start {
				res = append(res, syscall.UTF16ToString(buf[start:i]))
			}
			start = i + 1
		}
	}
	return res, nil
}

func RegWriteHKLMMultiSZ(subKey, valueName string, values []string) error {
	if !IsAdmin() {
		return fmt.Errorf("membutuhkan hak Administrator untuk menulis HKLM")
	}
	sk, _ := syscall.UTF16PtrFromString(subKey)
	var hKey uintptr
	r1, _, _ := procRegOpenKeyExW.Call(hkeyLocalMachine, uintptr(unsafe.Pointer(sk)), 0, keyWrite, uintptr(unsafe.Pointer(&hKey)))
	if r1 != 0 {
		return fmt.Errorf("RegOpenKeyExW HKLM error %d", r1)
	}
	defer procRegCloseKey.Call(hKey)

	var flat []uint16
	for _, v := range values {
		u, _ := syscall.UTF16FromString(v)
		flat = append(flat, u...)
	}
	flat = append(flat, 0) // double null terminator

	vn, _ := syscall.UTF16PtrFromString(valueName)
	r1, _, _ = procRegSetValueExW.Call(hKey, uintptr(unsafe.Pointer(vn)), 0, regMultiSZ, uintptr(unsafe.Pointer(&flat[0])), uintptr(len(flat)*2))
	if r1 != 0 {
		return fmt.Errorf("RegSetValueExW HKLM error %d", r1)
	}
	return nil
}

var (
	focusWinMu    sync.Mutex
	focusWinOnce  sync.Once
	focusWinCB    uintptr
	focusWinFound uintptr
)

func focusWinCallback(hwnd uintptr, lparam uintptr) uintptr {
	vis, _, _ := procIsWindowVisible.Call(hwnd)
	if vis == 0 {
		return 1
	}
	n, _, _ := procGetWindowTextLengthW.Call(hwnd)
	if n == 0 || n > 256 {
		return 1
	}
	buf := make([]uint16, n+1)
	procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), n+1)
	title := strings.TrimSpace(syscall.UTF16ToString(buf))
	if IsLocalManagerWindowTitle(title) {
		focusWinFound = hwnd
		return 0
	}
	return 1
}

// OpenDesktopApp launches the dashboard in a sleek Edge/Chrome app window (fallback to default browser).
func focusExistingManagerWindow() bool {
	focusWinMu.Lock()
	focusWinOnce.Do(func() {
		focusWinCB = syscall.NewCallback(focusWinCallback)
	})
	focusWinFound = 0
	procEnumWindows.Call(focusWinCB, 0)
	found := focusWinFound
	focusWinFound = 0
	focusWinMu.Unlock()

	if found != 0 {
		FocusWindow(found)
		return true
	}
	return false
}

// OpenInDefaultBrowser opens the local dashboard URL directly in the user's default web browser.
func OpenInDefaultBrowser(url string) {
	verb, _ := syscall.UTF16PtrFromString("open")
	target, _ := syscall.UTF16PtrFromString(url)
	_, _, _ = procShellExecuteW.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(target)), 0, 0, uintptr(SWShowNormal))
}

func OpenDesktopApp(url string) {
	if focusExistingManagerWindow() {
		return
	}
	candidates := []string{
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Google", "Chrome", "Application", "chrome.exe"),
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Google", "Chrome", "Application", "chrome.exe"),
	}
	for _, bin := range candidates {
		if _, err := os.Stat(bin); err == nil {
			cmd := exec.Command(bin, "--new-window", "--app="+url, "--window-size=1180,780")
			if err := cmd.Start(); err == nil {
				return
			}
		}
	}
	OpenInDefaultBrowser(url)
}

// OpenFolderInExplorer opens a local directory directly in Windows File Explorer.
func OpenFolderInExplorer(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	verb, _ := syscall.UTF16PtrFromString("open")
	target, _ := syscall.UTF16PtrFromString(dir)
	r1, _, callErr := procShellExecuteW.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(target)), 0, 0, uintptr(SWShowNormal))
	if r1 <= 32 {
		return fmt.Errorf("gagal membuka folder (code %d): %v", r1, callErr)
	}
	return nil
}
