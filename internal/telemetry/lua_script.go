package telemetry

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// CloudGameSchema mirrors one Game Catalog entry synced from Cloud Hub v5.0 heartbeat responses.
type CloudGameSchema struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	PlaceIDs    []string `json:"placeIds"`
	PrimaryStat string   `json:"primaryStat"`
	LuaKeys     []string `json:"luaKeys"`
}

// CloudLuaSync holds dynamic game telemetry keys pushed from Cloud Hub v5.0 without rebuilding the .exe.
type CloudLuaSync struct {
	CustomLuaKeys []string          `json:"customLuaKeys"`
	GameSchemas   []CloudGameSchema `json:"gameSchemas"`
}

var (
	cloudLuaSyncMu sync.RWMutex
	cloudLuaSync   CloudLuaSync
)

// SetCloudLuaSync updates the in-memory dynamic game scan keys synced from Cloud Hub v5.0.
func SetCloudLuaSync(syncCfg CloudLuaSync) {
	cloudLuaSyncMu.Lock()
	cloudLuaSync = syncCfg
	cloudLuaSyncMu.Unlock()
}

// GetCloudLuaSync returns a copy of the latest Cloud Hub v5.0 game scan config.
func GetCloudLuaSync() CloudLuaSync {
	cloudLuaSyncMu.RLock()
	defer cloudLuaSyncMu.RUnlock()
	out := CloudLuaSync{
		CustomLuaKeys: append([]string(nil), cloudLuaSync.CustomLuaKeys...),
		GameSchemas:   append([]CloudGameSchema(nil), cloudLuaSync.GameSchemas...),
	}
	return out
}

func escapeLuaStr(s string) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", "")
	return s
}

func buildCloudLuaInjection(syncCfg CloudLuaSync) (string, string) {
	seen := map[string]bool{}
	var extraKeys []string
	for _, k := range syncCfg.CustomLuaKeys {
		ck := strings.ToLower(strings.TrimSpace(k))
		if ck == "" || seen[ck] {
			continue
		}
		seen[ck] = true
		extraKeys = append(extraKeys, fmt.Sprintf(`"%s"`, escapeLuaStr(ck)))
		if len(extraKeys) >= 64 {
			break
		}
	}

	var placeEntries []string
	for _, g := range syncCfg.GameSchemas {
		prim := escapeLuaStr(strings.ToLower(g.PrimaryStat))
		var gKeys []string
		for _, k := range g.LuaKeys {
			ck := strings.ToLower(strings.TrimSpace(k))
			if ck != "" {
				gKeys = append(gKeys, fmt.Sprintf(`"%s"`, escapeLuaStr(ck)))
			}
		}
		for _, pid := range g.PlaceIDs {
			cleanPid := strings.TrimSpace(pid)
			if cleanPid == "" {
				continue
			}
			placeEntries = append(placeEntries, fmt.Sprintf(`    ["%s"] = { name = "%s", primary = "%s", keys = { %s } }`,
				escapeLuaStr(cleanPid), escapeLuaStr(g.Name), prim, strings.Join(gKeys, ", ")))
		}
	}
	return strings.Join(extraKeys, ", "), strings.Join(placeEntries, ",\n")
}

// GenerateAutoExecLoader returns the 1-time permanent loader snippet for executor autoexec folders.
// It fetches the live dynamic script from local HLMANAGER (127.0.0.1) so profile updates take effect automatically.
func GenerateAutoExecLoader(port int) string {
	if port <= 0 {
		port = 17964
	}
	return fmt.Sprintf(`-- HLMANAGER Universal AutoExec Telemetry Loader (100%% Lokal, Zero-Cookie)
-- Simpan 1x saja di folder autoexec executor Anda (mis. Volt/autoexec/hlmanager_telemetry.lua)
task.spawn(function()
    local url = "http://127.0.0.1:%d/api/telemetry/script.lua"
    for _ = 1, 8 do
        local ok, src = pcall(function() return game:HttpGet(url) end)
        if ok and type(src) == "string" and #src > 64 then
            local fn = loadstring(src)
            if fn then pcall(fn) end
            return
        end
        task.wait(5)
    end
end)
`, port)
}

// InstallAutoExecLoader writes hlmanager_telemetry.lua into an existing executor autoexec directory.
func InstallAutoExecLoader(autoExecDir string, port int) (string, error) {
	dir := strings.TrimSpace(autoExecDir)
	if dir == "" {
		return "", fmt.Errorf("path folder autoexec wajib diisi")
	}
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return "", fmt.Errorf("folder autoexec tidak ditemukan: %s", dir)
	}
	target := filepath.Join(dir, "hlmanager_telemetry.lua")
	if err := os.WriteFile(target, []byte(GenerateAutoExecLoader(port)), 0o644); err != nil {
		return "", err
	}
	return target, nil
}

// GenerateAutoExecLua produces the live dynamic Lua telemetry script served at GET /api/telemetry/script.lua.
// Supports profiles: "auto" (auto-detect PlaceId + Cloud Hub v5.0 Game Catalog), "raycity", and "universal".
// Strictly read-only & zero-cookie.
func GenerateAutoExecLua(port int, profile, customCurrencyKey string) string {
	if port <= 0 {
		port = 17964
	}
	prof := strings.ToLower(strings.TrimSpace(profile))
	if prof != "raycity" && prof != "universal" {
		prof = "auto"
	}
	escKey := escapeLuaStr(customCurrencyKey)
	cloudKeysLua, cloudPlaceMapLua := buildCloudLuaInjection(GetCloudLuaSync())

	const tpl = `-- HLMANAGER v5.0.0 Game-Adaptive Bidirectional Telemetry, TrackStat & Ban/Kick Hook Script (Profile: __PROFILE__ | 100% Lokal, Zero-Cookie)
local TELE_VER = "5.0.0"
if getgenv then
    if getgenv()._HLM_TELE_VER == TELE_VER then return end
    getgenv()._HLM_TELE_VER = TELE_VER
end

local Players = game:GetService("Players")
local RunService = game:GetService("RunService")
local HttpService = game:GetService("HttpService")
local CoreGui = game:GetService("CoreGui")
local GuiService = game:GetService("GuiService")
local StatsService = game:GetService("Stats")
local TeleportService = game:GetService("TeleportService")

local req = (syn and syn.request) or http_request or request or (fluxus and fluxus.request)
if not req then return end

local ENDPOINT = "http://127.0.0.1:__PORT__/api/telemetry"
local PROFILE = "__PROFILE__"
local CUSTOM_KEY = "__CUSTOM_KEY__"
local RAYCITY_PLACE_ID = 117419079466193
local CLOUD_SCAN_KEYS = { __CLOUD_SCAN_KEYS__ }
local CLOUD_PLACE_MAP = {
__CLOUD_PLACE_MAP__
}
local FALLBACK_KEYS = { "rain", "coins", "coin", "cash", "money", "gold", "gems", "gem", "beli", "yen", "bucks", "diamonds", "diamond", "points", "balance", "berries", "fragments", "tokens" }
local EXTRA_FOLDERS = { "Data", "Stats", "PlayerStats", "Currency", "Values", "Inventory", "Profile" }
local ANCHOR_SET = {
    ["rain"] = true,
    ["rain per hour"] = true,
    ["exp per hour"] = true,
    ["quests done"] = true,
    ["current quest"] = true,
    ["boost tickets running"] = true,
    ["aoi capsule points"] = true,
    ["fps"] = true,
    ["show the game"] = true,
}

local CUSTOM_KEYS = {}
local _seenCustomKey = {}
local function addCustomKey(k)
    local c = tostring(k or ""):gsub("^%s+", ""):gsub("%s+$", ""):lower()
    if c ~= "" and not _seenCustomKey[c] then
        _seenCustomKey[c] = true
        table.insert(CUSTOM_KEYS, c)
    end
end
-- 1) Game-specific PlaceID schema synced from Cloud Hub v5.0 takes highest priority!
local _curPlaceSchema = CLOUD_PLACE_MAP[tostring(game.PlaceId or 0)]
if _curPlaceSchema then
    if _curPlaceSchema.primary and _curPlaceSchema.primary ~= "" then
        addCustomKey(_curPlaceSchema.primary)
    end
    if type(_curPlaceSchema.keys) == "table" then
        for _, k in ipairs(_curPlaceSchema.keys) do addCustomKey(k) end
    end
end
-- 2) Local custom keys configured in Desktop UI
if CUSTOM_KEY ~= "" then
    for tok in string.gmatch(CUSTOM_KEY, "[^,;]+") do
        addCustomKey(tok)
    end
end
-- 3) Global Cloud Hub v5.0 Game Catalog scan keys
for _, k in ipairs(CLOUD_SCAN_KEYS) do
    addCustomKey(k)
end

local function postTelemetry(payload)
    local ok, res = pcall(function()
        return req({
            Url = ENDPOINT,
            Method = "POST",
            Headers = { ["Content-Type"] = "application/json" },
            Body = HttpService:JSONEncode(payload),
        })
    end)
    if ok and res and type(res.Body) == "string" and #res.Body > 2 then
        local dok, decoded = pcall(function() return HttpService:JSONDecode(res.Body) end)
        if dok and type(decoded) == "table" then
            return decoded
        end
    end
    return nil
end

local fpsSamples, fpsCount = 0, 0
local hbSamples, hbCount = 0, 0
local fpsConn, hbConn
fpsConn = RunService.RenderStepped:Connect(function(dt)
    if getgenv and getgenv()._HLM_TELE_VER ~= TELE_VER then
        if fpsConn then fpsConn:Disconnect() end
        return
    end
    if dt > 0 and dt < 1 then
        fpsSamples = fpsSamples + (1 / dt)
        fpsCount = fpsCount + 1
    end
end)
hbConn = RunService.Heartbeat:Connect(function(dt)
    if getgenv and getgenv()._HLM_TELE_VER ~= TELE_VER then
        if hbConn then hbConn:Disconnect() end
        return
    end
    if dt > 0 and dt < 1 then
        hbSamples = hbSamples + (1 / dt)
        hbCount = hbCount + 1
    end
end)

local function stripRich(s)
    if type(s) ~= "string" then return "" end
    local clean = s:gsub("<[^>]+>", "")
    clean = clean:gsub("%s+", " "):gsub("^%s+", ""):gsub("%s+$", "")
    return clean
end

local function isSensitiveKey(name)
    local low = string.lower(tostring(name or ""))
    return low:find("cookie", 1, true) or low:find("token", 1, true) or low:find("secret", 1, true) or low:find("pass", 1, true) or low:find("auth", 1, true)
end

local function formatStatValue(v)
    local tv = type(v)
    if tv == "number" then
        local av = math.abs(v)
        if av >= 1e9 then return string.format("%.2fB", v / 1e9) end
        if av >= 1e6 then return string.format("%.2fM", v / 1e6) end
        if av >= 1e4 then return string.format("%.1fK", v / 1e3) end
        if math.floor(v) == v then return tostring(math.floor(v)) end
        return string.format("%.1f", v)
    elseif tv == "string" then
        local c = stripRich(v)
        if #c > 32 then c = string.sub(c, 1, 32) end
        return c
    elseif tv == "boolean" then
        return v and "Yes" or "No"
    end
    return ""
end

-- Strict pure numeric token parser: matches "15.9M", "1,285,353", "+3,645,553", "5"
-- Rejects prose like "Set in Way2DXY Hub - General" or "HP 82%".
local function parsePureNumber(s)
    if type(s) ~= "string" then return nil end
    local m = s:match("^%s*([%+%-]?%d[%d,%.]*%s*[kKmMbB]?)%s*$")
    if not m then return nil end
    local mult = 1
    local last = m:sub(-1):lower()
    if last == "k" then mult = 1e3; m = m:sub(1, -2)
    elseif last == "m" then mult = 1e6; m = m:sub(1, -2)
    elseif last == "b" then mult = 1e9; m = m:sub(1, -2) end
    m = m:gsub(",", ""):gsub("%s+", "")
    local n = tonumber(m)
    if n then return n * mult end
    return nil
end

-- Parses combined "1,285,353 +3,645,553" or single "1,285,353" or "+3,645,553"
local function parseRateAndDelta(s)
    if type(s) ~= "string" then return nil, nil end
    local a, b = s:match("^%s*(%d[%d,%.]*%s*[kKmMbB]?)%s+([%+%-]%d[%d,%.]*%s*[kKmMbB]?)%s*$")
    if a and b then
        return parsePureNumber(a), parsePureNumber(b)
    end
    local signed = s:match("^%s*([%+%-]%d[%d,%.]*%s*[kKmMbB]?)%s*$")
    if signed then
        return nil, parsePureNumber(signed)
    end
    return parsePureNumber(s), nil
end

local function parseTimerSec(s)
    local h, m, sec = s:match("^(%d+):(%d%d):(%d%d)$")
    if h and m and sec then
        return tonumber(h) * 3600 + tonumber(m) * 60 + tonumber(sec)
    end
    return nil
end

-- True visibility check: every ancestor GuiObject must be Visible, ScreenGui must be Enabled,
-- and the label must have non-zero AbsoluteSize and visible text.
local function isReallyVisible(obj)
    if not obj or not obj:IsA("GuiObject") then return false end
    if obj:IsA("TextLabel") and obj.TextTransparency >= 0.95 then return false end
    local sz = obj.AbsoluteSize
    if not sz or sz.X < 2 or sz.Y < 2 then return false end
    local cur = obj
    while cur do
        if cur:IsA("GuiObject") then
            if not cur.Visible then return false end
        elseif cur:IsA("ScreenGui") then
            return cur.Enabled == true
        end
        cur = cur.Parent
    end
    return true
end

-- Universal Multi-Game TrackStat Collector:
-- 1) Reads ALL leaderstats (up to 12) into stats map + picks primary currency & level
-- 2) Falls back to Player:GetAttributes() & common stat folders (Data/Stats/Currency/Values)
local function readUniversalStats(plr)
    local statsMap = {}
    local statCount = 0
    local currVal, currName, lvlVal = nil, nil, nil

    local function considerStat(name, rawVal)
        if not name or name == "" or isSensitiveKey(name) then return end
        local low = string.lower(name)
        local numVal = nil
        if type(rawVal) == "number" then
            numVal = rawVal
        elseif type(rawVal) == "string" then
            numVal = parsePureNumber(rawVal)
        end

        if numVal ~= nil then
            if (low == "level" or low == "lvl" or low == "lv") and lvlVal == nil then
                lvlVal = math.floor(numVal)
            elseif #CUSTOM_KEYS > 0 then
                for _, ck in ipairs(CUSTOM_KEYS) do
                    if low == ck or string.find(low, ck, 1, true) then
                        currVal, currName = numVal, name
                        break
                    end
                end
            end
            if currVal == nil then
                for _, k in ipairs(FALLBACK_KEYS) do
                    if string.find(low, k, 1, true) then
                        currVal, currName = numVal, name
                        break
                    end
                end
            end
        end

        if statCount < 12 and statsMap[name] == nil then
            local formatted = formatStatValue(rawVal)
            if formatted ~= "" then
                statsMap[name] = formatted
                statCount = statCount + 1
            end
        end
    end

    local ls = plr:FindFirstChild("leaderstats")
    if ls then
        for _, ch in ipairs(ls:GetChildren()) do
            if ch:IsA("IntValue") or ch:IsA("NumberValue") or ch:IsA("StringValue") or ch:IsA("IntConstrainedValue") then
                pcall(function() considerStat(ch.Name, ch.Value) end)
            end
        end
    end

    if statCount < 3 then
        pcall(function()
            local attrs = plr:GetAttributes()
            if type(attrs) == "table" then
                for k, v in pairs(attrs) do
                    if type(v) == "number" or (type(v) == "string" and #v <= 24) then
                        considerStat(tostring(k), v)
                    end
                end
            end
        end)
    end

    if statCount < 4 then
        for _, fname in ipairs(EXTRA_FOLDERS) do
            local folder = plr:FindFirstChild(fname)
            if folder then
                for _, ch in ipairs(folder:GetChildren()) do
                    if ch:IsA("IntValue") or ch:IsA("NumberValue") or ch:IsA("StringValue") then
                        pcall(function() considerStat(ch.Name, ch.Value) end)
                    end
                end
            end
            if statCount >= 8 then break end
        end
    end

    return currVal, currName, lvlVal, statsMap, statCount
end

local function collectRoots(plr)
    local roots = {}
    if gethui then
        local ok, h = pcall(gethui)
        if ok and h then table.insert(roots, h) end
    end
    if CoreGui then table.insert(roots, CoreGui) end
    local pg = plr:FindFirstChildOfClass("PlayerGui")
    if pg then table.insert(roots, pg) end
    return roots
end

-- Collects nearby truly-visible TextLabel candidates for an anchor label,
-- preferring direct siblings and closest spatial neighbors inside the same card/row.
local function findNearbyLabels(anchor, allLabels, maxDx, maxDy)
    local direct = {}
    local spatial = {}
    for _, item in ipairs(allLabels) do
        if item.obj ~= anchor.obj and not ANCHOR_SET[item.low] then
            local dx = item.cx - anchor.cx
            local dy = item.cy - anchor.cy
            local dist2 = dx * dx + dy * dy
            if item.parent == anchor.parent then
                table.insert(direct, { item = item, dist2 = dist2, dx = dx, dy = dy })
            elseif math.abs(dx) <= (maxDx or 140) and math.abs(dy) <= (maxDy or 75) then
                table.insert(spatial, { item = item, dist2 = dist2, dx = dx, dy = dy })
            end
        end
    end
    table.sort(direct, function(a, b) return a.dist2 < b.dist2 end)
    table.sort(spatial, function(a, b) return a.dist2 < b.dist2 end)
    local merged = {}
    for _, e in ipairs(direct) do table.insert(merged, e) end
    for _, e in ipairs(spatial) do table.insert(merged, e) end
    return merged
end

-- Smart visibility-verified + spatial-proximity reader for Raycity RB farm overlay GUI
local function readRaycityOverlay(plr)
    local out = {}
    local roots = collectRoots(plr)
    local overlayGui = nil

    for _, root in ipairs(roots) do
        local ok, desc = pcall(function() return root:GetDescendants() end)
        if ok and desc then
            for _, obj in ipairs(desc) do
                if obj:IsA("TextLabel") and isReallyVisible(obj) then
                    local low = string.lower(stripRich(obj.Text))
                    if low == "rain per hour" or low == "quests done" or low == "exp per hour" or low == "boost tickets running" or low == "aoi capsule points" then
                        overlayGui = obj:FindFirstAncestorWhichIsA("ScreenGui") or obj.Parent
                        break
                    end
                end
            end
        end
        if overlayGui then break end
    end

    if not overlayGui then return out end
    local ok, desc = pcall(function() return overlayGui:GetDescendants() end)
    if not ok or not desc then return out end

    local visLabels = {}
    for _, obj in ipairs(desc) do
        if obj:IsA("TextLabel") and isReallyVisible(obj) then
            local txt = stripRich(obj.Text)
            if txt ~= "" then
                local pos = obj.AbsolutePosition
                local sz = obj.AbsoluteSize
                table.insert(visLabels, {
                    obj = obj,
                    text = txt,
                    low = string.lower(txt),
                    parent = obj.Parent,
                    cx = pos.X + sz.X * 0.5,
                    cy = pos.Y + sz.Y * 0.5,
                    w = sz.X,
                    h = sz.Y,
                })
            end
        end
    end

    local myNameLow = string.lower(plr.Name or "")
    local myDispLow = string.lower(plr.DisplayName or "")
    local exactUserLevel = nil
    local fallbackLevel = nil
    local timerItem = nil
    local lvItems = {}

    for _, item in ipairs(visLabels) do
        local low = item.low
        local txt = item.text

        if low == "rain" then
            for _, cand in ipairs(findNearbyLabels(item, visLabels, 110, 65)) do
                local n = parsePureNumber(cand.item.text)
                if n and n >= 0 then
                    out.currency = n
                    out.currencyLabel = "Rain"
                    break
                end
            end

        elseif low == "rain per hour" then
            for _, cand in ipairs(findNearbyLabels(item, visLabels, 160, 65)) do
                local rate, delta = parseRateAndDelta(cand.item.text)
                if rate and rate >= 0 and not out.ratePerHour then
                    out.ratePerHour = rate
                end
                if delta and not out.gained then
                    out.gained = delta
                end
                if out.ratePerHour and out.gained then break end
            end

        elseif low == "exp per hour" then
            for _, cand in ipairs(findNearbyLabels(item, visLabels, 150, 65)) do
                local n = parsePureNumber(cand.item.text)
                if n and n >= 0 then
                    out.expPerHour = n
                    break
                end
            end

        elseif low == "quests done" then
            for _, cand in ipairs(findNearbyLabels(item, visLabels, 110, 65)) do
                local n = parsePureNumber(cand.item.text)
                if n and n >= 0 and n < 100000 then
                    out.questsDone = math.floor(n)
                    break
                end
            end

        elseif low == "current quest" then
            for _, cand in ipairs(findNearbyLabels(item, visLabels, 160, 65)) do
                local t = cand.item.text
                if t:find("%a%a") and not string.lower(t):find("way2dxy", 1, true) then
                    out.quest = t
                    break
                end
            end

        elseif low == "boost tickets running" then
            for _, cand in ipairs(findNearbyLabels(item, visLabels, 140, 65)) do
                local t = cand.item.text
                if t:find("/") or t:find("%a%a") then
                    out.boostTickets = t
                    break
                end
            end

        elseif low == "aoi capsule points" then
            for _, cand in ipairs(findNearbyLabels(item, visLabels, 150, 65)) do
                local t = cand.item.text
                if t:find("%d") and not string.lower(t):find("way2dxy", 1, true) then
                    out.capsulePoints = t
                    break
                end
            end

        elseif string.sub(low, 1, 10) == "next level" then
            local eta = txt:match("[Nn]ext%s+[Ll]evel%s+(.+)")
            if eta and (eta:find("%d") or string.lower(eta):find("max") or string.lower(eta):find("ready")) then
                eta = eta:gsub("^[Ii][Nn]%s+", "")
                out.eta = eta
            else
                for _, cand in ipairs(findNearbyLabels(item, visLabels, 120, 50)) do
                    local t = cand.item.text
                    if t:find("%d+[hms]") or t:find("%d+:%d%d") then
                        out.eta = t
                        break
                    end
                end
            end

        elseif low:find("lv%s+%d+") then
            local lv = low:match("lv%s+(%d+)")
            if lv then
                local lvNum = tonumber(lv)
                table.insert(lvItems, { item = item, lv = lvNum })
                if (myNameLow ~= "" and low:find(myNameLow, 1, true)) or (myDispLow ~= "" and low:find(myDispLow, 1, true)) then
                    exactUserLevel = lvNum
                elseif not fallbackLevel and low:match("^[^%a]*lv%s+%d+$") then
                    fallbackLevel = lvNum
                end
            end

        else
            local sec = parseTimerSec(txt)
            if sec and (not timerItem or item.h > timerItem.h) then
                timerItem = item
                out.sessionSec = sec
            end
        end
    end

    if not exactUserLevel and timerItem then
        for _, entry in ipairs(lvItems) do
            local dy = timerItem.cy - entry.item.cy
            if dy > 0 and dy <= 60 and math.abs(entry.item.cx - timerItem.cx) <= 180 then
                exactUserLevel = entry.lv
                break
            end
        end
    end
    if exactUserLevel then
        out.level = exactUserLevel
    elseif fallbackLevel then
        out.level = fallbackLevel
    end

    if timerItem then
        local bestAct, bestDist = nil, 1e9
        for _, item in ipairs(visLabels) do
            if item.obj ~= timerItem.obj and not ANCHOR_SET[item.low] then
                local dx = math.abs(item.cx - timerItem.cx)
                local dy = item.cy - timerItem.cy
                if dy > 4 and dy <= 65 and dx <= 190 then
                    local t = item.text
                    if not parseTimerSec(t) and not item.low:find("lv%s+%d+") and t:find("%a%a") and #t >= 3 and #t <= 80 then
                        local d = dx * dx + dy * dy
                        if d < bestDist then
                            bestDist = d
                            bestAct = t
                        end
                    end
                end
            end
        end
        if bestAct then out.activity = bestAct end
    end

    return out
end

-- Real-time ErrorPrompt / Ban / Kick / Disconnect Hook (v3.9.0)
local function extractErrorCodeString(errEnum, msg)
    local ok, val = pcall(function() return errEnum and errEnum.Value end)
    if ok and type(val) == "number" and val > 0 then
        return tostring(math.floor(val))
    end
    if type(msg) == "string" then
        local c = msg:match("[Ee]rror%s+[Cc]ode%s*:%s*(%d+)")
        if c then return c end
    end
    return ""
end

local function readActiveErrorPrompt()
    local title, msg = "", ""
    pcall(function()
        local pg = CoreGui:FindFirstChild("RobloxPromptGui")
        if not pg then return end
        local overlay = pg:FindFirstChild("promptOverlay")
        if not overlay then return end
        local prompt = overlay:FindFirstChild("ErrorPrompt")
        if not prompt then return end
        for _, d in ipairs(prompt:GetDescendants()) do
            if d:IsA("TextLabel") then
                local n = string.lower(d.Name)
                local t = stripRich(d.Text)
                if t ~= "" then
                    if n == "errortitle" or n == "title" then
                        title = t
                    elseif n == "errormessage" or n == "message" then
                        msg = t
                    end
                end
            end
        end
    end)
    return title, msg
end

local function readPingMs()
    local ms = 0
    pcall(function()
        local net = StatsService and StatsService:FindFirstChild("Network")
        local items = net and net:FindFirstChild("ServerStatsItem")
        local dp = items and items:FindFirstChild("Data Ping")
        if dp and dp.GetValue then
            ms = math.floor(dp:GetValue() + 0.5)
        end
    end)
    return ms
end

task.spawn(function()
    local plr = Players.LocalPlayer or Players.PlayerAdded:Wait()
    local useRaycity = (PROFILE == "raycity") or (PROFILE == "auto" and game.PlaceId == RAYCITY_PLACE_ID)

    local lastErrSentSig = ""
    local lastErrSentAt = 0
    local function reportErrorPrompt(codeStr, titleStr, msgStr)
        local c = tostring(codeStr or "")
        local t = stripRich(tostring(titleStr or ""))
        local m = stripRich(tostring(msgStr or ""))
        if c == "" and t == "" and m == "" then return end
        local sig = c .. "|" .. t .. "|" .. m
        local now = os.clock()
        if sig == lastErrSentSig and (now - lastErrSentAt) < 15 then return end
        lastErrSentSig = sig
        lastErrSentAt = now
        postTelemetry({
            eventType = "error_prompt",
            username = plr.Name,
            userId = plr.UserId,
            placeId = tostring(game.PlaceId or ""),
            jobId = tostring(game.JobId or ""),
            luaErrorCode = c,
            luaErrorTitle = t,
            luaErrorMessage = m,
            scriptVer = TELE_VER,
        })
    end

    -- Hook 1: GuiService.ErrorMessageChanged (fires instantaneously on Kick / Ban / Disconnect)
    pcall(function()
        local errConn
        errConn = GuiService.ErrorMessageChanged:Connect(function()
            if getgenv and getgenv()._HLM_TELE_VER ~= TELE_VER then
                if errConn then errConn:Disconnect() end
                return
            end
            task.defer(function()
                local gMsg = ""
                local gCode = nil
                pcall(function() gMsg = GuiService:GetErrorMessage() end)
                pcall(function() gCode = GuiService:GetErrorCode() end)
                local pTitle, pMsg = readActiveErrorPrompt()
                local finalMsg = (pMsg ~= "" and pMsg) or gMsg
                local codeStr = extractErrorCodeString(gCode, finalMsg)
                if codeStr ~= "" or finalMsg ~= "" then
                    reportErrorPrompt(codeStr, pTitle, finalMsg)
                end
            end)
        end)
    end)

    -- Hook 2: RobloxPromptGui.promptOverlay ChildAdded (catches custom ErrorPrompt modals)
    task.spawn(function()
        pcall(function()
            local pg = CoreGui:WaitForChild("RobloxPromptGui", 15)
            local overlay = pg and pg:WaitForChild("promptOverlay", 15)
            if not overlay then return end
            local ovConn
            ovConn = overlay.ChildAdded:Connect(function(ch)
                if getgenv and getgenv()._HLM_TELE_VER ~= TELE_VER then
                    if ovConn then ovConn:Disconnect() end
                    return
                end
                if ch and ch.Name == "ErrorPrompt" then
                    task.wait(0.25)
                    local pTitle, pMsg = readActiveErrorPrompt()
                    local gCode = nil
                    pcall(function() gCode = GuiService:GetErrorCode() end)
                    local codeStr = extractErrorCodeString(gCode, pMsg)
                    reportErrorPrompt(codeStr, pTitle, pMsg)
                end
            end)
        end)
    end)

    -- AFK / Stuck & Infinite Loading detectors + Bidirectional v4.0 Command Executor
    local lastPos = nil
    local lastMovedAt = os.clock()
    local lastCurrVal = nil
    local joinStartedAt = os.clock()
    local hasEverLoaded = false
    local render3dDisabled = false

    local function doServerHop()
        local hopped = false
        pcall(function()
            local url = "https://games.roblox.com/v1/games/" .. tostring(game.PlaceId) .. "/servers/Public?sortOrder=Asc&limit=25"
            local r = req({ Url = url, Method = "GET" })
            if r and type(r.Body) == "string" then
                local parsed = HttpService:JSONDecode(r.Body)
                if parsed and type(parsed.data) == "table" then
                    for _, sv in ipairs(parsed.data) do
                        if sv.id and sv.id ~= game.JobId and (sv.playing or 0) < (sv.maxPlayers or 100) then
                            TeleportService:TeleportToPlaceInstance(game.PlaceId, sv.id, plr)
                            hopped = true
                            break
                        end
                    end
                end
            end
        end)
        if not hopped then
            pcall(function() TeleportService:Teleport(game.PlaceId, plr) end)
        end
    end

    local function executeLuaCommands(cmds)
        if type(cmds) ~= "table" then return end
        for _, c in ipairs(cmds) do
            local act = type(c) == "table" and tostring(c.action or "") or ""
            if act == "render_off" then
                local ok = pcall(function() RunService:Set3dRenderingEnabled(false) end)
                if ok then render3dDisabled = true end
            elseif act == "render_on" then
                local ok = pcall(function() RunService:Set3dRenderingEnabled(true) end)
                if ok then render3dDisabled = false end
            elseif act == "rejoin_same" then
                pcall(function()
                    if game.JobId and game.JobId ~= "" then
                        TeleportService:TeleportToPlaceInstance(game.PlaceId, game.JobId, plr)
                    else
                        TeleportService:Teleport(game.PlaceId, plr)
                    end
                end)
            elseif act == "server_hop" then
                doServerHop()
            elseif act == "rejoin_place" then
                local pid = tonumber(c.placeId) or game.PlaceId
                pcall(function() TeleportService:Teleport(pid, plr) end)
            end
        end
    end

    while (not getgenv) or getgenv()._HLM_TELE_VER == TELE_VER do
        task.wait(10)
        if getgenv and getgenv()._HLM_TELE_VER ~= TELE_VER then break end

        -- If an ErrorPrompt is currently on screen, report it instead of healthy heartbeat
        local pTitle, pMsg = readActiveErrorPrompt()
        if pMsg ~= "" then
            local gCode = nil
            pcall(function() gCode = GuiService:GetErrorCode() end)
            reportErrorPrompt(extractErrorCodeString(gCode, pMsg), pTitle, pMsg)
            continue
        end

        local fps = 0
        if fpsCount > 0 then
            fps = math.floor((fpsSamples / fpsCount) + 0.5)
        elseif hbCount > 0 then
            fps = math.floor((hbSamples / hbCount) + 0.5)
        end
        fpsSamples, fpsCount = 0, 0
        hbSamples, hbCount = 0, 0

        local isGameLoaded = false
        pcall(function() isGameLoaded = game:IsLoaded() end)
        if not hasEverLoaded then
            local okLoaded = false
            pcall(function()
                if isGameLoaded and plr.Character ~= nil then okLoaded = true end
            end)
            if okLoaded then hasEverLoaded = true end
        end

        local payload = {
            eventType = "heartbeat",
            username = plr.Name,
            userId = plr.UserId,
            placeId = tostring(game.PlaceId or ""),
            jobId = tostring(game.JobId or ""),
            fps = fps,
            pingMs = readPingMs(),
            serverPlayers = #Players:GetPlayers(),
            render3dDisabled = render3dDisabled,
            loadingStuck = false,
            scriptVer = TELE_VER,
        }

        local currVal, currName, lvlVal, statsMap, statCount = readUniversalStats(plr)

        if useRaycity then
            local rc = readRaycityOverlay(plr)
            for k, v in pairs(rc) do payload[k] = v end
            if rc.currency ~= nil then
                statsMap[rc.currencyLabel or "Rain"] = formatStatValue(rc.currency)
                statCount = statCount + 1
            end
            if rc.ratePerHour ~= nil then
                statsMap["Rate/h"] = formatStatValue(rc.ratePerHour)
                statCount = statCount + 1
            end
            if rc.level ~= nil then
                statsMap["Lv"] = tostring(rc.level)
                statCount = statCount + 1
            end
            if rc.questsDone ~= nil then
                statsMap["Quests"] = tostring(rc.questsDone)
                statCount = statCount + 1
            end
        end

        if payload.currency == nil and currVal ~= nil then
            payload.currency = currVal
            payload.currencyLabel = currName
        end
        if payload.level == nil and lvlVal ~= nil then
            payload.level = lvlVal
        end
        if statCount > 0 then
            payload.stats = statsMap
        end

        -- Non-character/menu/garage games count as loaded once game:IsLoaded() AND live stats/currency arrive
        if not hasEverLoaded and isGameLoaded and (statCount > 0 or payload.currency ~= nil or payload.level ~= nil) then
            hasEverLoaded = true
        end
        payload.loadingStuck = (not hasEverLoaded) and ((os.clock() - joinStartedAt) >= 120)

        -- Evaluate AFK / Stuck (position unchanged <1.5 studs for >=5m AND currency didn't increase)
        local nowClk = os.clock()
        local currMoved = false
        if payload.currency ~= nil then
            if lastCurrVal ~= nil and payload.currency ~= lastCurrVal then
                currMoved = true
            end
            lastCurrVal = payload.currency
        end
        pcall(function()
            local ch = plr.Character
            local hrp = ch and ch:FindFirstChild("HumanoidRootPart")
            if hrp then
                local pos = hrp.Position
                if lastPos == nil or (pos - lastPos).Magnitude >= 1.5 then
                    lastPos = pos
                    lastMovedAt = nowClk
                end
            end
        end)
        if currMoved then
            lastMovedAt = nowClk
        end
        payload.afkStuck = (lastPos ~= nil) and ((nowClk - lastMovedAt) >= 300)

        local reply = postTelemetry(payload)
        if reply and type(reply.commands) == "table" and #reply.commands > 0 then
            executeLuaCommands(reply.commands)
        end
    end
end)
`
	return strings.NewReplacer(
		"__PORT__", fmt.Sprintf("%d", port),
		"__PROFILE__", prof,
		"__CUSTOM_KEY__", escKey,
		"__CLOUD_SCAN_KEYS__", cloudKeysLua,
		"__CLOUD_PLACE_MAP__", cloudPlaceMapLua,
	).Replace(tpl)
}
