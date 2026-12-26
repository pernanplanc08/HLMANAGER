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

	const tpl = `-- HLMANAGER v3.4 Dynamic Telemetry Script (Profile: __PROFILE__ | 100% Lokal, Read-Only, Zero-Cookie)
if getgenv and getgenv()._HLM_TELE_V34 then return end
if getgenv then getgenv()._HLM_TELE_V34 = true end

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

local fpsSamples, fpsCount = 0, 0
RunService.RenderStepped:Connect(function(dt)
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

local function parseNumber(s)
    if type(s) ~= "string" then return nil end
    local m = s:match("([%+%-]?%d[%d,%.]*%s*[kKmMbB]?)")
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

local function parseTimerSec(s)
    local h, m, sec = s:match("^(%d+):(%d%d):(%d%d)$")
    if h and m and sec then
        return tonumber(h) * 3600 + tonumber(m) * 60 + tonumber(sec)
    end
    return nil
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

local function collectSiblingTexts(lbl)
    local out = {}
    local p = lbl.Parent
    if not p then return out end
    for _, ch in ipairs(p:GetChildren()) do
        if ch ~= lbl and (ch:IsA("TextLabel") or ch:IsA("TextButton")) and ch.Visible then
            local t = stripRich(ch.Text)
            if t ~= "" then table.insert(out, t) end
        end
    end
    if #out == 0 and p.Parent then
        for _, d in ipairs(p.Parent:GetDescendants()) do
            if d ~= lbl and (d:IsA("TextLabel") or d:IsA("TextButton")) and d.Visible then
                local t = stripRich(d.Text)
                if t ~= "" then table.insert(out, t) end
            end
        end
    end
    return out
end

-- Smart anchor-based reader for Raycity RB farm overlay GUI (works even when GUI object names are obfuscated)
local function readRaycityOverlay(plr)
    local out = {}
    local roots = collectRoots(plr)
    local overlayGui = nil

    for _, root in ipairs(roots) do
        local ok, desc = pcall(function() return root:GetDescendants() end)
        if ok and desc then
            for _, obj in ipairs(desc) do
                if obj:IsA("TextLabel") then
                    local low = string.lower(stripRich(obj.Text))
                    if low == "rain per hour" or low == "boost tickets running" or low == "aoi capsule points" then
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

    for _, obj in ipairs(desc) do
        if obj:IsA("TextLabel") and obj.Visible then
            local txt = stripRich(obj.Text)
            local low = string.lower(txt)
            if txt == "" then
                -- skip
            elseif low == "rain" then
                for _, st in ipairs(collectSiblingTexts(obj)) do
                    local n = parseNumber(st)
                    if n then out.currency = n; out.currencyLabel = "Rain"; break end
                end
            elseif low == "rain per hour" then
                local sibs = collectSiblingTexts(obj)
                for _, st in ipairs(sibs) do
                    if st:sub(1, 1) == "+" or st:sub(1, 1) == "-" then
                        local g = parseNumber(st)
                        if g then out.gained = g end
                    else
                        local r = parseNumber(st)
                        if r and not out.ratePerHour then out.ratePerHour = r end
                        local plusPart = st:match("([%+%-][%d,%.]+[kKmMbB]?)")
                        if plusPart then
                            local g = parseNumber(plusPart)
                            if g then out.gained = g end
                        end
                    end
                end
            elseif low == "exp per hour" then
                for _, st in ipairs(collectSiblingTexts(obj)) do
                    local n = parseNumber(st)
                    if n then out.expPerHour = n; break end
                end
            elseif low == "quests done" then
                for _, st in ipairs(collectSiblingTexts(obj)) do
                    local n = parseNumber(st)
                    if n then out.questsDone = math.floor(n); break end
                end
            elseif low == "current quest" then
                for _, st in ipairs(collectSiblingTexts(obj)) do
                    if string.lower(st) ~= "current quest" then
                        out.quest = st
                        break
                    end
                end
            elseif low == "boost tickets running" then
                for _, st in ipairs(collectSiblingTexts(obj)) do
                    if string.lower(st) ~= "boost tickets running" then
                        out.boostTickets = st
                        break
                    end
                end
            elseif low == "aoi capsule points" then
                local parts = {}
                for _, st in ipairs(collectSiblingTexts(obj)) do
                    if string.lower(st) ~= "aoi capsule points" then
                        table.insert(parts, st)
                    end
                end
                if #parts > 0 then out.capsulePoints = table.concat(parts, " ") end
            elseif string.sub(low, 1, 10) == "next level" then
                local eta = txt:match("[Nn]ext%s+[Ll]evel%s+(.+)")
                if eta and eta ~= "" then out.eta = eta end
            elseif low:find("lv%s+%d+") then
                local lv = low:match("lv%s+(%d+)")
                if lv then out.level = tonumber(lv) end
            else
                local sec = parseTimerSec(txt)
                if sec then
                    out.sessionSec = sec
                    for _, st in ipairs(collectSiblingTexts(obj)) do
                        local sl = string.lower(st)
                        if not parseTimerSec(st) and not sl:find("lv%s+%d+") and #st >= 3 and #st <= 64 then
                            out.activity = st
                            break
                        end
                    end
                end
            end
        end
    end
    return out
end

task.spawn(function()
    local plr = Players.LocalPlayer or Players.PlayerAdded:Wait()
    local useRaycity = (PROFILE == "raycity") or (PROFILE == "auto" and game.PlaceId == RAYCITY_PLACE_ID)

    while true do
        task.wait(10)
        local fps = fpsCount > 0 and math.floor((fpsSamples / fpsCount) + 0.5) or 0
        fpsSamples, fpsCount = 0, 0

        local payload = {
            username = plr.Name,
            userId = plr.UserId,
            fps = fps,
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
