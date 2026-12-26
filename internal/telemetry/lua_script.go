package telemetry

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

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
// Supports profiles: "auto" (auto-detect PlaceId), "raycity" (Raycity RB smart overlay + leaderstats),
// and "universal" (generic leaderstats + custom key + FPS). Strictly read-only & zero-cookie.
func GenerateAutoExecLua(port int, profile, customCurrencyKey string) string {
	if port <= 0 {
		port = 17964
	}
	prof := strings.ToLower(strings.TrimSpace(profile))
	if prof != "raycity" && prof != "universal" {
		prof = "auto"
	}
	escKey := strings.ReplaceAll(strings.TrimSpace(customCurrencyKey), `\`, `\\`)
	escKey = strings.ReplaceAll(escKey, `"`, `\"`)

	const tpl = `-- HLMANAGER v3.4.2 Dynamic Telemetry Script (Profile: __PROFILE__ | 100% Lokal, Read-Only, Zero-Cookie)
local TELE_VER = "3.4.2"
if getgenv then
    if getgenv()._HLM_TELE_VER == TELE_VER then return end
    getgenv()._HLM_TELE_VER = TELE_VER
end

local Players = game:GetService("Players")
local RunService = game:GetService("RunService")
local HttpService = game:GetService("HttpService")
local CoreGui = game:GetService("CoreGui")

local req = (syn and syn.request) or http_request or request or (fluxus and fluxus.request)
if not req then return end

local ENDPOINT = "http://127.0.0.1:__PORT__/api/telemetry"
local PROFILE = "__PROFILE__"
local CUSTOM_KEY = "__CUSTOM_KEY__"
local RAYCITY_PLACE_ID = 117419079466193
local FALLBACK_KEYS = { "rain", "coins", "coin", "cash", "money", "gold", "gems", "beli", "yen", "points", "balance" }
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

local fpsSamples, fpsCount = 0, 0
local fpsConn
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

local function stripRich(s)
    if type(s) ~= "string" then return "" end
    local clean = s:gsub("<[^>]+>", "")
    clean = clean:gsub("%s+", " "):gsub("^%s+", ""):gsub("%s+$", "")
    return clean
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

local function readLeaderstats(plr)
    local ls = plr:FindFirstChild("leaderstats")
    if not ls then return nil, nil, nil end
    local currVal, currName, lvlVal = nil, nil, nil
    for _, ch in ipairs(ls:GetChildren()) do
        if ch:IsA("IntValue") or ch:IsA("NumberValue") then
            local low = string.lower(ch.Name)
            if low == "level" or low == "lvl" or low == "lv" then
                lvlVal = ch.Value
            elseif CUSTOM_KEY ~= "" and low == string.lower(CUSTOM_KEY) then
                currVal, currName = ch.Value, ch.Name
            elseif currVal == nil then
                for _, k in ipairs(FALLBACK_KEYS) do
                    if string.find(low, k, 1, true) then
                        currVal, currName = ch.Value, ch.Name
                        break
                    end
                end
            end
        end
    end
    return currVal, currName, lvlVal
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

    -- Collect ONLY truly visible TextLabels (never TextButtons or hidden Hub settings)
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

    -- Find activity line directly below the big session timer (e.g. "Swimming the boss - HP 82% - 3:12 left")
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

task.spawn(function()
    local plr = Players.LocalPlayer or Players.PlayerAdded:Wait()
    local useRaycity = (PROFILE == "raycity") or (PROFILE == "auto" and game.PlaceId == RAYCITY_PLACE_ID)

    while (not getgenv) or getgenv()._HLM_TELE_VER == TELE_VER do
        task.wait(10)
        if getgenv and getgenv()._HLM_TELE_VER ~= TELE_VER then break end

        local fps = fpsCount > 0 and math.floor((fpsSamples / fpsCount) + 0.5) or 0
        fpsSamples, fpsCount = 0, 0

        local payload = {
            username = plr.Name,
            userId = plr.UserId,
            fps = fps,
            scriptVer = TELE_VER,
        }

        if useRaycity then
            local rc = readRaycityOverlay(plr)
            for k, v in pairs(rc) do payload[k] = v end
        end

        if payload.currency == nil or payload.level == nil then
            local currVal, currName, lvlVal = readLeaderstats(plr)
            if payload.currency == nil and currVal ~= nil then
                payload.currency = currVal
                payload.currencyLabel = currName
            end
            if payload.level == nil and lvlVal ~= nil then
                payload.level = lvlVal
            end
        end

        pcall(function()
            req({
                Url = ENDPOINT,
                Method = "POST",
                Headers = { ["Content-Type"] = "application/json" },
                Body = HttpService:JSONEncode(payload),
            })
        end)
    end
end)
`
	return strings.NewReplacer(
		"__PORT__", fmt.Sprintf("%d", port),
		"__PROFILE__", prof,
		"__CUSTOM_KEY__", escKey,
	).Replace(tpl)
}
