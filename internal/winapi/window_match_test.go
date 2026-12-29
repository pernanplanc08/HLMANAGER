package winapi

import "testing"

func TestIsLocalManagerWindowTitle(t *testing.T) {
	cases := []struct {
		title string
		want  bool
	}{
		{"HLMANAGER Local — v3.9.0", true},
		{"HLMANAGER Local — Secure Core", true},
		{"  HLMANAGER Local — v3.9.0  ", true},
		{"HLMANAGER Cloud Hub — Multi-VPS Fleet Control", false},
		{"HLMANAGER Cloud Hub - Google Chrome", false},
		{"HLMANAGER v3.8.0 — GitHub", false},
		{"HLMANAGER Tray", false},
		{"RoScale64 v3.4.0", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsLocalManagerWindowTitle(tc.title); got != tc.want {
			t.Errorf("IsLocalManagerWindowTitle(%q) = %v, want %v", tc.title, got, tc.want)
		}
	}
}
