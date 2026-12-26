package optimizer

import (
	"strings"
	"testing"
)

func TestReplaceXMLTagValue(t *testing.T) {
	sample := `<roblox><Item class="UserGameSettings"><Properties><int name="FramerateCap">60</int><int name="SavedQualityLevel">7</int><float name="MasterVolume">1</float></Properties></Item></roblox>`
	out := replaceXMLTagValue(sample, "FramerateCap", "15")
	out = replaceXMLTagValue(out, "SavedQualityLevel", "1")
	out = replaceXMLTagValue(out, "MasterVolume", "0")

	if !strings.Contains(out, `name="FramerateCap">15</int>`) {
		t.Fatalf("FramerateCap not updated: %s", out)
	}
	if !strings.Contains(out, `name="SavedQualityLevel">1</int>`) {
		t.Fatalf("SavedQualityLevel not updated: %s", out)
	}
	if !strings.Contains(out, `name="MasterVolume">0</float>`) {
		t.Fatalf("MasterVolume not updated: %s", out)
	}
	if got := extractXMLInt(out, "FramerateCap"); got != 15 {
		t.Fatalf("extractXMLInt FramerateCap = %d, want 15", got)
	}
}
