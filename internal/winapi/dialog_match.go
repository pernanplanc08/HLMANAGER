package winapi

import (
	"path/filepath"
	"strings"
)

// IsRobloxDialogProcess reports whether exePath/exeName belongs to Roblox or a Roblox bootstrapper
// that can emit blocking native Windows error dialogs (such as Error Code: 403).
func IsRobloxDialogProcess(exePath string) bool {
	base := strings.ToLower(strings.TrimSpace(filepath.Base(strings.ReplaceAll(exePath, `\`, "/"))))
	switch base {
	case "robloxplayerbeta.exe",
		"robloxplayerlauncher.exe",
		"robloxcrashhandler.exe",
		"bloxstrap.exe",
		"fishstrap.exe":
		return true
	default:
		return false
	}
}

// ClassifyRobloxErrorDialog inspects the title and body text of a Windows #32770 dialog owned by
// a Roblox process and classifies known blocking error popups (Error Code 403, Crash, HttpError).
func ClassifyRobloxErrorDialog(title, body string) (isError bool, code string) {
	t := strings.ToLower(strings.TrimSpace(title))
	b := strings.ToLower(strings.TrimSpace(body))
	combined := t + "\n" + b

	// Authentication Failed / Error Code: 403 (exact popup shown during multi-instance negotiation)
	if strings.Contains(combined, "error code: 403") ||
		strings.Contains(combined, "error code:403") ||
		strings.Contains(t, "authentication failed") ||
		strings.Contains(b, "error was encountered during authentication") ||
		strings.Contains(b, "failed to authenticate") {
		return true, "403"
	}

	// Native Roblox Crash dialog ("An unexpected error occurred and Roblox needs to quit")
	if strings.Contains(t, "roblox crash") ||
		strings.Contains(b, "unexpected error occurred and roblox needs to quit") {
		return true, "crash"
	}

	// Bootstrapper / startup HTTP / critical settings failure dialogs
	if strings.Contains(b, "failed to download or apply critical settings") ||
		strings.Contains(b, "failed to connect to the game") ||
		strings.Contains(b, "httperror") ||
		strings.Contains(t, "connection error") {
		return true, "http"
	}

	return false, ""
}
