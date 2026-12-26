//go:build !windows

package winapi

import (
	"encoding/base64"
	"fmt"
	"strings"
)

func DPAPIEncrypt(plain []byte) (string, error) {
	return "stub:" + base64.StdEncoding.EncodeToString(plain), nil
}

func DPAPIDecrypt(encoded string) ([]byte, error) {
	encoded = strings.TrimPrefix(encoded, "stub:")
	encoded = strings.TrimPrefix(encoded, "dpapi:")
	return base64.StdEncoding.DecodeString(encoded)
}

func OpenProtocolURI(uri string) error {
	return fmt.Errorf("peluncuran protokol roblox-player hanya tersedia di Windows")
}

func LaunchExecutable(exePath string, args []string) error {
	return fmt.Errorf("peluncuran langsung Roblox hanya tersedia di Windows")
}
