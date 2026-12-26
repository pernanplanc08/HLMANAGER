# AGENTS.md — Developer & AI Agent Guide for HLMANAGER (RoScale64)

This repository contains **HLMANAGER** (`RoScale64` v2.4), a portable single-binary Windows x64 (pure Go, `CGO_ENABLED=0`) multi-client Roblox account manager, account group organizer, live telemetry dashboard, and Windows OS-level resource optimizer.

## Architecture Overview

```
.
├── main.go                       # Entrypoint: localhost HTTP server (127.0.0.1:17964), startup Mutex, Edge/Chrome --app launcher
├── build.sh                      # Cross-compile script for Windows x64 GUI & Console .exe (from Linux/macOS/Windows)
├── internal/
│   ├── config/                   # Persistent JSON config (%LOCALAPPDATA%\RoScale64\roscale64-config.json) & presets
│   ├── winapi/                   # Pure-Go Windows x64 syscall bindings (zero CGo):
│   │   ├── types.go              # OS-agnostic structs & Win32 constants
│   │   ├── winapi_windows.go     # Job Objects (CPU Hard-Cap), EcoQoS, CpuSets (E-Core), WorkingSet Trim, Kernel Page Combining/Standby Sweep, Power Plan Cool Mode, Async Window APIs, Mutex, Registry
│   │   ├── dpapi_windows.go      # Windows DPAPI CryptProtectData / CryptUnprotectData + roblox-player: ShellExecuteW
│   │   ├── wasapi_windows.go     # Pure-Go COM vtable WASAPI per-process audio mute
│   │   └── *_stub.go             # Non-Windows stubs so `go test ./...` runs cleanly on Linux/macOS
│   ├── mutex/                    # Multi-instance singleton lock (CreateMutexW on ROBLOX_singletonEvent & ROBLOX_singletonMutex)
│   ├── optimizer/                # Process scanner, 25s startup warmup guard, auto-recovery, CPU/RAM/Window/Graphics/GPU/Pagefile modules
│   ├── accounts/                 # DPAPI-encrypted .ROBLOSECURITY vault, concurrent cookie checker, Auth-Ticket Direct Wave-Launch, persistent PID bindings (auto-reattach), and Account Groups (groups.go)
│   ├── telemetry/                # Horse-Manager-style live metrics: POST /api/telemetry, recursive JSON Folder Watcher, official Roblox log parser, and Roblox Presence API poller
│   ├── rambridge/                # Optional Roblox Account Manager 3.7.2 WebServer (port 7963) bridge
│   └── server/                   # Local HTTP REST API + //go:embed web/* dark-mode dashboard (index.html, style.css, app.js)
```

## Key Engineering Rules & Invariants

1. **Zero CGo & Stdlib-Only Go:** Keep `CGO_ENABLED=0` and avoid unnecessary external Go dependencies so `GOOS=windows GOARCH=amd64 go build` works offline from any OS.
2. **Never Throttle Roblox During Startup:** `optimizer/engine.go` enforces `StartupGraceSec` (default `25s`) before applying CPU Hard-Cap, EcoQoS, Idle Priority, or Working Set Trim. Throttling immediately after `RobloxPlayerBeta.exe` spawns causes Hyperion/D3D11 to freeze (`NOT RESPONDING`).
3. **Never Block on Win32 Window Calls:** Always use `SendMessageTimeoutW(..., SMTO_ABORTIFHUNG, ...)`, `SWP_ASYNCWINDOWPOS`, and `ShowWindowAsync` in `winapi_windows.go` so busy/loading Roblox windows never deadlock Wave-Launch goroutines.
4. **ROBLOX_singletonEvent Must Be a Mutex:** `CreateSingletonEvent` intentionally creates a Windows **Mutex** (`CreateMutexW`) named `ROBLOX_singletonEvent` so modern Roblox's `CreateEvent("ROBLOX_singletonEvent")` receives `ERROR_INVALID_HANDLE` and allows unlimited concurrent instances without killing earlier ones.
5. **Security & Privacy:** Never log or commit `.ROBLOSECURITY` cookies. Always encrypt stored cookies via `winapi.DPAPIEncrypt` and bind the HTTP server strictly to `127.0.0.1`.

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

- `GET /api/status` — Full live telemetry snapshot (system, config, mutex, graphics, accounts, groups, wave, cookieCheck, telemetry, logs)
- `POST /api/accounts/import` — Import single/bulk cookies (`{cookies, note, group, verify}`)
- `POST /api/accounts/check` — Concurrent cookie check (`{ids}`)
- `POST /api/accounts/launch` / `launch-cancel` — Direct Auth-Ticket Smart Wave-Launch
- `POST /api/accounts/assign-group` — Move selected account IDs to a group (`{ids, group}`)
- `POST /api/groups/save` / `delete` — Group CRUD with color & default `PlaceId`/`JobId`
- `POST /api/telemetry` — Push live in-game metrics (`username`, `currency`, `ratePerHour`, `gained`, `level`, `levelPct`, `eta`, `fps`, `avgFps`, `quest`, `description`)
- `POST /api/telemetry/scan-folder` — Configure recursive JSON Folder Watcher
- `POST /api/optimizer/*`, `/api/windows/*`, `/api/graphics/*`, `/api/system/pagefile`, `/api/mutex/*`
