package winapi

import "testing"

func TestIsRobloxDialogProcess(t *testing.T) {
	yes := []string{
		`C:\Users\Admin\AppData\Local\Roblox\Versions\version-abc\RobloxPlayerBeta.exe`,
		`C:\Users\Admin\AppData\Local\Roblox\Versions\version-abc\RobloxPlayerLauncher.exe`,
		`C:\Users\Admin\AppData\Local\Roblox\Versions\version-abc\RobloxCrashHandler.exe`,
		`C:\Users\Admin\AppData\Local\Bloxstrap\Bloxstrap.exe`,
		`C:\Users\Admin\AppData\Local\Fishstrap\Fishstrap.exe`,
	}
	for _, p := range yes {
		if !IsRobloxDialogProcess(p) {
			t.Errorf("expected %q to match Roblox dialog process", p)
		}
	}

	no := []string{
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		`C:\Windows\explorer.exe`,
		`C:\Tools\HLMANAGER.exe`,
		"",
	}
	for _, p := range no {
		if IsRobloxDialogProcess(p) {
			t.Errorf("expected %q NOT to match Roblox dialog process", p)
		}
	}
}

func TestClassifyRobloxErrorDialog(t *testing.T) {
	cases := []struct {
		name     string
		title    string
		body     string
		wantErr  bool
		wantCode string
	}{
		{
			name:     "exact 403 authentication failed popup",
			title:    "Authentication Failed",
			body:     "Error Code: 403\n\nAn error was encountered during authentication. Please try again.",
			wantErr:  true,
			wantCode: "403",
		},
		{
			name:     "body only 403 error code",
			title:    "Roblox",
			body:     "Error Code: 403",
			wantErr:  true,
			wantCode: "403",
		},
		{
			name:     "roblox crash dialog",
			title:    "Roblox Crash",
			body:     "An unexpected error occurred and Roblox needs to quit. We're sorry!",
			wantErr:  true,
			wantCode: "crash",
		},
		{
			name:     "bootstrapper http error",
			title:    "Roblox",
			body:     "Failed to download or apply critical settings, please check your internet connection.",
			wantErr:  true,
			wantCode: "http",
		},
		{
			name:     "harmless normal window",
			title:    "Roblox",
			body:     "Installing Roblox...",
			wantErr:  false,
			wantCode: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotErr, gotCode := ClassifyRobloxErrorDialog(tc.title, tc.body)
			if gotErr != tc.wantErr || gotCode != tc.wantCode {
				t.Fatalf("ClassifyRobloxErrorDialog(%q, %q) = (%v, %q), want (%v, %q)",
					tc.title, tc.body, gotErr, gotCode, tc.wantErr, tc.wantCode)
			}
		})
	}
}
