# AGENTS.md — Developer & AI Agent Guide for HLMANAGER (RoScale64)

This repository contains **HLMANAGER** (`RoScale64` v2.7), a portable Windows x64 (pure Go, `CGO_ENABLED=0`) encrypted multi-client Roblox account manager, Multi-VPS cluster command center, account group organizer, single/bulk username searcher, real-time status & telemetry dashboard, and Windows OS-level resource optimizer.

## Architecture Overview

```
.
├── main.go                       # Entrypoint: Single-Instance Guard & Version Handoff, Auto-Portable (.\data\), HTTP server, startup Mutex, Auto-Rejoin & Cluster loops
├── build.sh                      # Cross-compile & package complete portable HLMANAGER/ folder + HLMANAGER-win64.zip
├── .github/workflows/            # Automated GitHub Actions Windows x64 Release builder on v* tags
├── internal/
│   ├── config/                   # Persistent JSON config (roscale64-config.json), presets, Cluster, Webhook & Updater config
│   ├── instance/                 # Single-instance lock (instance.lock), semver comparison, graceful /api/system/handoff, Windows atomic .exe self-update swap
│   ├── cluster/                  # Multi-VPS Hub & Worker zero-cookie telemetry sync, offline node detection, remote command queue
│   ├── notify/                   # Rate-limited Discord-compatible Webhook alert notifier
│   ├── vaultcrypto/              # PBKDF2-HMAC-SHA256 (310k iter) + AES-256-GCM authenticated vault envelope + key zeroing
│   ├── winapi/                   # Pure-Go Windows x64 syscall bindings (zero CGo) + *_stub.go for Linux/macOS tests
│   ├── mutex/                    # Multi-instance singleton lock (CreateMutexW on ROBLOX_singletonEvent & ROBLOX_singletonMutex)
│   ├── optimizer/                # Process scanner, 25s startup warmup guard, auto-recovery, CPU/RAM/Window/Graphics/GPU/Pagefile modules
│   ├── accounts/                 # AES-256-GCM encrypted vault, Rolling Auto-Backups (backups/), Replace Cookie, Bulk Note, Bulk Search, Direct Wave-Launch, Auto-Rejoin Watchdog
│   ├── telemetry/                # Live metrics: POST /api/telemetry, recursive JSON Folder Watcher, official Roblox log parser, chunked authenticated 10s Presence API poller
│   ├── rambridge/                # Optional Roblox Account Manager 3.7.2 WebServer (port 7963) bridge
│   └── server/                   # Localhost-isolated HTTP REST API + HTTP 423 Locked guard + //go:embed web/* dark-mode dashboard
```

## Key Engineering Rules & Invariants

1. **Zero CGo & Stdlib-Only Go:** Keep `CGO_ENABLED=0` and zero external Go dependencies so `GOOS=windows GOARCH=amd64 go build` works offline from any OS.
2. **Never Throttle Roblox During Startup:** `optimizer/engine.go` enforces `StartupGraceSec` (default `25s`) before applying CPU Hard-Cap, EcoQoS, Idle Priority, or Working Set Trim.
3. **Never Block on Win32 Window Calls:** Always use `SendMessageTimeoutW(..., SMTO_ABORTIFHUNG, ...)`, `SWP_ASYNCWINDOWPOS`, and `ShowWindowAsync`.
4. **ROBLOX_singletonEvent Must Be a Mutex:** `CreateSingletonEvent` intentionally calls `CreateMutexW` on `ROBLOX_singletonEvent`.
5. **Security & Zero-Cookie Cluster Isolation:**
   - All cookies and groups live inside `vault.enc.json` sealed via `internal/vaultcrypto` (PBKDF2-HMAC-SHA256 310k + AES-256-GCM with AAD).
   - All `/api/accounts/*`, `/api/groups/*`, `/api/cluster/config|command|test`, and `/api/vault/backups*` routes MUST call `s.requireUnlocked(w)` (`HTTP 423 Locked`).
   - Even when Hub mode binds `0.0.0.0`, `server.Handler()` middleware MUST reject every non-loopback request except `POST /api/cluster/heartbeat`, which requires constant-time `Bearer <ClusterSecret>` auth.
   - `cluster.HeartbeatPayload` MUST NEVER include `.ROBLOSECURITY` cookies or passcodes.
6. **Accurate Real-Time Status:** Valid non-running accounts with `PresenceType == 0` MUST render as `OFFLINE`, `PresenceType == 1` as `ONLINE WEB`, and `PresenceType == 2` without local PID as `IN-GAME (EXT)`.

## Build, Vet, and Test Commands

```bash
go vet ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./...
node --check internal/server/web/app.js
go test -v ./...
./build.sh
```

## Main HTTP API Endpoints (`127.0.0.1:17964`)

- `GET /api/system/ping` | `POST /api/system/handoff` | `check-update` | `apply-update` | `restart-admin`
- `GET /api/vault/status` | `POST /api/vault/setup` | `unlock` | `lock` | `change-passcode` | `autolock` | `autorejoin` | `open-folder` | `migrate-portable` | `GET /api/vault/backup` | `POST /api/vault/restore` | `GET/POST /api/vault/backups*`
- `POST /api/cluster/heartbeat` (Bearer Secret, only remote-accessible route) | `POST /api/cluster/config` | `test` | `command` | `remove-node`
- `POST /api/notify/config` | `test`
- `GET /api/status` — Full snapshot (appVersion, security, system, config, mutex, graphics, accounts, accountCounts, groups, cluster, backups, directWave, cookieCheck, telemetry, logs)
- `POST /api/accounts/import` | `bulk-search` | `check` | `export` | `launch` | `launch-cancel` | `assign-group` | `note` | `note-bulk` | `replace-cookie` | `remove` | `remove-dead`
- `POST /api/groups/save` | `delete`
- `POST /api/telemetry` | `scan-folder` | `reset`
- `POST /api/optimizer/*`, `/api/windows/*`, `/api/graphics/*`, `/api/system/pagefile`, `/api/mutex/*`
