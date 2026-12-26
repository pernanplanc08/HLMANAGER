//go:build windows

package winapi

import (
	"encoding/base64"
	"fmt"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

var (
	modCrypt32             = syscall.NewLazyDLL("crypt32.dll")
	procCryptProtectData   = modCrypt32.NewProc("CryptProtectData")
	procCryptUnprotectData = modCrypt32.NewProc("CryptUnprotectData")
)

type dataBlob struct {
	cbData uint32
	pbData *byte
}

func bytesToBlob(b []byte) dataBlob {
	if len(b) == 0 {
		return dataBlob{}
	}
	return dataBlob{
		cbData: uint32(len(b)),
		pbData: &b[0],
	}
}

func blobToBytes(b dataBlob) []byte {
	if b.cbData == 0 || b.pbData == nil {
		return nil
	}
	out := make([]byte, b.cbData)
	src := unsafe.Slice(b.pbData, b.cbData)
	copy(out, src)
	return out
}

// DPAPIEncrypt encrypts sensitive data (like .ROBLOSECURITY) bound to the current Windows user.
func DPAPIEncrypt(plain []byte) (string, error) {
	if len(plain) == 0 {
		return "", nil
	}
	inBlob := bytesToBlob(plain)
	var outBlob dataBlob
	const cryptprotectUIForbidden = 0x1
	r1, _, err := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(&inBlob)),
		0,
		0,
		0,
		0,
		cryptprotectUIForbidden,
		uintptr(unsafe.Pointer(&outBlob)),
	)
	if r1 == 0 {
		return "", fmt.Errorf("CryptProtectData gagal: %v", err)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(outBlob.pbData)))
	return "dpapi:" + base64.StdEncoding.EncodeToString(blobToBytes(outBlob)), nil
}

// DPAPIDecrypt decrypts data previously encrypted with DPAPIEncrypt.
func DPAPIDecrypt(encoded string) ([]byte, error) {
	if encoded == "" {
		return nil, nil
	}
	if len(encoded) > 6 && encoded[:6] == "dpapi:" {
		encoded = encoded[6:]
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, err
	}
	inBlob := bytesToBlob(raw)
	var outBlob dataBlob
	const cryptprotectUIForbidden = 0x1
	r1, _, callErr := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(&inBlob)),
		0,
		0,
		0,
		0,
		cryptprotectUIForbidden,
		uintptr(unsafe.Pointer(&outBlob)),
	)
	if r1 == 0 {
		return nil, fmt.Errorf("CryptUnprotectData gagal: %v", callErr)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(outBlob.pbData)))
	return blobToBytes(outBlob), nil
}

// OpenProtocolURI launches a registered Windows protocol URI such as roblox-player:...
func OpenProtocolURI(uri string) error {
	verb, _ := syscall.UTF16PtrFromString("open")
	target, _ := syscall.UTF16PtrFromString(uri)
	r1, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(target)),
		0,
		0,
		uintptr(SWShowNormal),
	)
	if r1 <= 32 {
		return fmt.Errorf("gagal membuka protokol roblox-player (code %d): %v", r1, callErr)
	}
	return nil
}

// LaunchExecutable starts a Windows executable (such as RobloxPlayerBeta.exe, Bloxstrap.exe, or Fishstrap.exe)
// directly without relying on Windows URI protocol registration (fixes ShellExecute code 31).
func LaunchExecutable(exePath string, args []string) error {
	cmd := exec.Command(exePath, args...)
	cmd.Dir = filepath.Dir(exePath)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("gagal meluncurkan langsung %s: %w", filepath.Base(exePath), err)
	}
	return nil
}
