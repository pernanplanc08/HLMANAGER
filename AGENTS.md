# AGENTS.md — Developer & AI Agent Guide for HLMANAGER (RoScale64)

This repository contains **HLMANAGER** (`RoScale64` v2.6), a portable single-binary Windows x64 (pure Go, `CGO_ENABLED=0`) encrypted multi-client Roblox account manager, account group organizer, single/bulk username searcher, real-time status & telemetry dashboard, and Windows OS-level resource optimizer.

## Architecture Overview

```
.
├── main.go                       # Entrypoint: Auto-Portable (.\data\ / portable.mode) or %LOCALAPPDATA%\RoScale64, localhost HTTP (127.0.0.1:17964), startup Mutex, Auto-Rejoin Watchdog
├── build.sh                      # Cross-compile script for Windows x64 GUI & Console .exe (from Linux/macOS/Windows)
├── .github/workflows/            # Automated GitHub Actions Windows x64 Release builder on v* tags
├── internal/
│   ├── config/                   # Persistent JSON config (roscale64-config.json) & presets (incl. AutoRejoinEnabled)
│   ├── vaultcrypto/              # PBKDF2-HMAC-SHA256 (310k iter) + AES-256-GCM authenticated vault envelope + key zeroing
│   ├── winapi/                   # Pure-Go Windows x64 syscall bindings (zero CGo):
│   │   ├── types.go              # OS-agnostic structs & Win32 constants
│   │   ├── winapi_windows.go     # Job Objects (CPU Hard-Cap), EcoQoS, CpuSets (E-Core), WorkingSet Trim, Kernel Page Combining/Standby Sweep, Power Plan Cool Mode, Async Window APIs, Explorer OpenFolder, Mutex, Registry
│   │   ├── dpapi_windows.go      # Legacy DPAPI decryption for v2.4 migration + roblox-player: ShellExecuteW
│   │   ├── wasapi_windows.go     # Pure-Go COM vtable WASAPI per-process audio mute
│   │   └── *_stub.go             # Non-Windows stubs so `go test ./...` runs cleanly on Linux/macOS
│   ├── mutex/                    # Multi-instance singleton lock (CreateMutexW on ROBLOX_singletonEvent & ROBLOX_singletonMutex)
│   ├── optimizer/                # Process scanner, 25s startup warmup guard, auto-recovery, CPU/RAM/Window/Graphics/GPU/Pagefile modules
│   ├── accounts/                 # AES-256-GCM encrypted vault (security.go, vault.go, groups.go), Lock/Unlock, Backup/Restore, Portable Migration, Bulk Search, Direct Wave-Launch, Auto-Rejoin Watchdog, persistent PID auto-reattach
│   ├── telemetry/                # Horse-Manager-style live metrics: POST /api/telemetry, recursive JSON Folder Watcher, official Roblox log parser, and chunked authenticated 10s Roblox Presence API poller
│   ├── rambridge/                # Optional Roblox Account Manager 3.7.2 WebServer (port 7963) bridge
│   └── server/                   # Local HTTP REST API (with HTTP 423 Locked guard) + //go:embed web/* dark-mode dashboard (1.5s live polling)
```

## Key Engineering Rules & Invariants

1. **Zero CGo & Stdlib-Only Go:** Keep `CGO_ENABLED=0` and avoid unnecessary external Go dependencies so `GOOS=windows GOARCH=amd64 go build` works offline from any OS.
2. **Never Throttle Roblox During Startup:** `optimizer/engine.go` enforces `StartupGraceSec` (default `25s`) before applying CPU Hard-Cap, EcoQoS, Idle Priority, or Working Set Trim. Throttling immediately after `RobloxPlayerBeta.exe` spawns causes Hyperion/D3D11 to freeze (`NOT RESPONDING`).
3. **Never Block on Win32 Window Calls:** Always use `SendMessageTimeoutW(..., SMTO_ABORTIFHUNG, ...)`, `SWP_ASYNCWINDOWPOS`, and `ShowWindowAsync` in `winapi_windows.go` so busy/loading Roblox windows never deadlock Wave-Launch goroutines.
4. **ROBLOX_singletonEvent Must Be a Mutex:** `CreateSingletonEvent` intentionally creates a Windows **Mutex** (`CreateMutexW`) named `ROBLOX_singletonEvent` so modern Roblox's `CreateEvent("ROBLOX_singletonEvent")` receives `ERROR_INVALID_HANDLE` and allows unlimited concurrent instances without killing earlier ones.
5. **Security & Vault Encryption:** All cookies and groups live inside `vault.enc.json` sealed via `internal/vaultcrypto` (PBKDF2-HMAC-SHA256 310k + AES-256-GCM with AAD). All `/api/accounts/*` and `/api/groups/*` endpoints MUST call `s.requireUnlocked(w)` (`HTTP 423 Locked`). `/api/accounts/export` MUST verify the user's passcode via `vault.VerifyPasscode(...)`. Always bind HTTP strictly to `127.0.0.1`.
6. **Accurate Real-Time Status:** Valid non-running accounts with `PresenceType == 0` MUST render as `OFFLINE` (never ambiguous `ACTIVE`), `PresenceType == 1` as `ONLINE WEB`, and `PresenceType == 2` without local PID as `IN-GAME (EXT)`. Presence polls every 10s in 50-ID authenticated batches and triggers immediately on Unlock/Launch/Close/Check.

## Build, Vet, and Test Commands

```bash
# Static checks (both host OS and Windows x64 target)
go vet ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./...

# Frontend JS syntax check
node --check internal/server/web/app.js

# Run unit tests (works on Linux/macOS/Windows)
go test -v ./...

# Build Windows x64 executables (dist/RoScale64.exe & dist/RoScale64-console.exe)
./build.sh
```

## Main HTTP API Endpoints (`127.0.0.1:17964`)

- `GET /api/vault/status` | `POST /api/vault/setup` | `unlock` | `lock` | `change-passcode` | `autolock` | `autorejoin` | `open-folder` | `migrate-portable` | `GET /api/vault/backup` | `POST /api/vault/restore`
- `GET /api/status` — Full live telemetry snapshot (security, system, config, mutex, graphics, accounts, groups, wave, cookieCheck, telemetry, logs)
- `POST /api/accounts/import` — Import single/bulk cookies (`{cookies, note, group, verify}`)
- `POST /api/accounts/bulk-search` — Bulk username search (`{usernames, mode: "exact"|"contains"}`)
- `POST /api/accounts/check` — Concurrent cookie check (`{ids}`)
- `POST /api/accounts/export` — Export cookies (requires `{passcode}`)
- `POST /api/accounts/launch` / `launch-cancel` — Direct Auth-Ticket Smart Wave-Launch
- `POST /api/accounts/assign-group` — Move selected account IDs to a group (`{ids, group}`)
- `POST /api/groups/save` / `delete` — Group CRUD with color & default `PlaceId`/`JobId`
- `POST /api/telemetry` — Push live in-game metrics
- `POST /api/telemetry/scan-folder` — Configure recursive JSON Folder Watcher
- `POST /api/optimizer/*`, `/api/windows/*`, `/api/graphics/*`, `/api/system/pagefile`, `/api/mutex/*`
