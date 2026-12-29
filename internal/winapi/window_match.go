package winapi

import "strings"

// LocalManagerWindowPrefix is the unique document title prefix rendered by the local
// HLMANAGER desktop dashboard so EnumWindows never accidentally focuses a browser tab
// displaying HLMANAGER Cloud Hub or GitHub Releases.
const LocalManagerWindowPrefix = "HLMANAGER Local"

// IsLocalManagerWindowTitle returns true only for a genuine local HLMANAGER UI window.
func IsLocalManagerWindowTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return false
	}
	return strings.HasPrefix(t, LocalManagerWindowPrefix)
}
