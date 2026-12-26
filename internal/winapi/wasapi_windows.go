//go:build windows

package winapi

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

var (
	modOle32             = syscall.NewLazyDLL("ole32.dll")
	procCoInitializeEx   = modOle32.NewProc("CoInitializeEx")
	procCoUninitialize   = modOle32.NewProc("CoUninitialize")
	procCoCreateInstance = modOle32.NewProc("CoCreateInstance")

	clsidMMDeviceEnumerator = guid{0xBCDE0395, 0xE52F, 0x467C, [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}}
	iidIMMDeviceEnumerator  = guid{0xA95664D2, 0x9614, 0x4F35, [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}}
	iidIAudioSessionMgr2    = guid{0x77AA99A0, 0x1BD6, 0x484F, [8]byte{0x8B, 0xC7, 0x2C, 0x65, 0x4C, 0x9A, 0x9B, 0x6F}}
	iidIAudioSessionCtrl2   = guid{0xBFB7FF88, 0x7239, 0x4FC9, [8]byte{0x8F, 0xA2, 0x07, 0xC9, 0x50, 0xBE, 0x9C, 0x6D}}
	iidISimpleAudioVolume   = guid{0x87CE5498, 0x68D6, 0x44E5, [8]byte{0x92, 0x15, 0x6D, 0xA4, 0x7E, 0xF8, 0x83, 0xD8}}
)

type comObj struct {
	vtbl *[32]uintptr
}

func comRelease(obj *comObj) {
	if obj != nil && obj.vtbl != nil {
		syscall.SyscallN(obj.vtbl[2], uintptr(unsafe.Pointer(obj)))
	}
}

// SetAudioMuteForPIDs mutes or unmutes Windows WASAPI audio sessions belonging to the given PIDs.
func SetAudioMuteForPIDs(pids map[uint32]bool, mute bool) (int, error) {
	if len(pids) == 0 {
		return 0, nil
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	const coinitMultithreaded = 0x0
	hr, _, _ := procCoInitializeEx.Call(0, coinitMultithreaded)
	// S_OK (0) or S_FALSE (1) means we must call CoUninitialize; RPC_E_CHANGED_MODE (0x80010106) means already initialized.
	if hr == 0 || hr == 1 {
		defer procCoUninitialize.Call()
	}

	var enumerator *comObj
	const clsctxAll = 0x17
	hr, _, _ = procCoCreateInstance.Call(
		uintptr(unsafe.Pointer(&clsidMMDeviceEnumerator)),
		0,
		clsctxAll,
		uintptr(unsafe.Pointer(&iidIMMDeviceEnumerator)),
		uintptr(unsafe.Pointer(&enumerator)),
	)
	if int32(hr) < 0 || enumerator == nil {
		return 0, fmt.Errorf("CoCreateInstance(MMDeviceEnumerator) hr=0x%X", hr)
	}
	defer comRelease(enumerator)

	// IMMDeviceEnumerator::GetDefaultAudioEndpoint (vtbl[4]), eRender=0, eMultimedia=1
	var device *comObj
	hr, _, _ = syscall.SyscallN(
		enumerator.vtbl[4],
		uintptr(unsafe.Pointer(enumerator)),
		0,
		1,
		uintptr(unsafe.Pointer(&device)),
	)
	if int32(hr) < 0 || device == nil {
		return 0, fmt.Errorf("GetDefaultAudioEndpoint hr=0x%X", hr)
	}
	defer comRelease(device)

	// IMMDevice::Activate (vtbl[3]) -> IAudioSessionManager2
	var mgr *comObj
	hr, _, _ = syscall.SyscallN(
		device.vtbl[3],
		uintptr(unsafe.Pointer(device)),
		uintptr(unsafe.Pointer(&iidIAudioSessionMgr2)),
		clsctxAll,
		0,
		uintptr(unsafe.Pointer(&mgr)),
	)
	if int32(hr) < 0 || mgr == nil {
		return 0, fmt.Errorf("IMMDevice::Activate(IAudioSessionManager2) hr=0x%X", hr)
	}
	defer comRelease(mgr)

	// IAudioSessionManager2::GetSessionEnumerator (vtbl[5])
	var sessEnum *comObj
	hr, _, _ = syscall.SyscallN(
		mgr.vtbl[5],
		uintptr(unsafe.Pointer(mgr)),
		uintptr(unsafe.Pointer(&sessEnum)),
	)
	if int32(hr) < 0 || sessEnum == nil {
		return 0, fmt.Errorf("GetSessionEnumerator hr=0x%X", hr)
	}
	defer comRelease(sessEnum)

	// IAudioSessionEnumerator::GetCount (vtbl[3])
	var count int32
	hr, _, _ = syscall.SyscallN(
		sessEnum.vtbl[3],
		uintptr(unsafe.Pointer(sessEnum)),
		uintptr(unsafe.Pointer(&count)),
	)
	if int32(hr) < 0 {
		return 0, fmt.Errorf("GetCount hr=0x%X", hr)
	}

	bMute := uintptr(0)
	if mute {
		bMute = 1
	}

	updated := 0
	for i := int32(0); i < count; i++ {
		var ctrl *comObj
		hr, _, _ = syscall.SyscallN(
			sessEnum.vtbl[4],
			uintptr(unsafe.Pointer(sessEnum)),
			uintptr(i),
			uintptr(unsafe.Pointer(&ctrl)),
		)
		if int32(hr) < 0 || ctrl == nil {
			continue
		}

		// QueryInterface -> IAudioSessionControl2
		var ctrl2 *comObj
		hr, _, _ = syscall.SyscallN(
			ctrl.vtbl[0],
			uintptr(unsafe.Pointer(ctrl)),
			uintptr(unsafe.Pointer(&iidIAudioSessionCtrl2)),
			uintptr(unsafe.Pointer(&ctrl2)),
		)
		if int32(hr) >= 0 && ctrl2 != nil {
			var pid uint32
			// IAudioSessionControl2::GetProcessId (vtbl[14])
			hrPid, _, _ := syscall.SyscallN(
				ctrl2.vtbl[14],
				uintptr(unsafe.Pointer(ctrl2)),
				uintptr(unsafe.Pointer(&pid)),
			)
			if int32(hrPid) >= 0 && pids[pid] {
				var vol *comObj
				hrVol, _, _ := syscall.SyscallN(
					ctrl.vtbl[0],
					uintptr(unsafe.Pointer(ctrl)),
					uintptr(unsafe.Pointer(&iidISimpleAudioVolume)),
					uintptr(unsafe.Pointer(&vol)),
				)
				if int32(hrVol) >= 0 && vol != nil {
					// ISimpleAudioVolume::SetMute (vtbl[5])
					hrMute, _, _ := syscall.SyscallN(
						vol.vtbl[5],
						uintptr(unsafe.Pointer(vol)),
						bMute,
						0,
					)
					if int32(hrMute) >= 0 {
						updated++
					}
					comRelease(vol)
				}
			}
			comRelease(ctrl2)
		}
		comRelease(ctrl)
	}
	return updated, nil
}
