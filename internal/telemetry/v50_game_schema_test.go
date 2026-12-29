package telemetry

import (
	"strings"
	"testing"
)

func TestV50CloudLuaSyncInjection(t *testing.T) {
	defer SetCloudLuaSync(CloudLuaSync{})

	SetCloudLuaSync(CloudLuaSync{
		CustomLuaKeys: []string{"beli", "fragments", "mythic"},
		GameSchemas: []CloudGameSchema{
			{
				ID:          "bloxfruits",
				Name:        "Blox Fruits",
				PlaceIDs:    []string{"2753915549", "7449423635"},
				PrimaryStat: "Beli",
				LuaKeys:     []string{"beli", "fragments", "bounty"},
			},
		},
	})

	lua := GenerateAutoExecLua(17964, "auto", "rain")
	if !strings.Contains(lua, `local TELE_VER = "5.0.0"`) {
		t.Fatalf("expected TELE_VER 5.0.0 in generated Lua script")
	}
	if !strings.Contains(lua, `local CLOUD_SCAN_KEYS = { "beli", "fragments", "mythic" }`) {
		t.Fatalf("expected CLOUD_SCAN_KEYS injection in generated Lua script")
	}
	if !strings.Contains(lua, `["2753915549"] = { name = "Blox Fruits", primary = "beli", keys = { "beli", "fragments", "bounty" } }`) {
		t.Fatalf("expected Blox Fruits PlaceID schema in CLOUD_PLACE_MAP")
	}
	if !strings.Contains(lua, `CLOUD_PLACE_MAP[tostring(game.PlaceId or 0)]`) {
		t.Fatalf("expected PlaceID priority lookup in generated Lua script")
	}
}
