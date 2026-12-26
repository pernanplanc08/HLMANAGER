# AGENTS.md — Developer & AI Agent Guide for HLMANAGER (RoScale64)

This repository contains **HLMANAGER** (`RoScale64` v2.8), a portable Windows x64 (pure Go, `CGO_ENABLED=0`) encrypted multi-client Roblox account manager, Multi-VPS cluster command center, account group organizer, single/bulk username searcher, real-time status & telemetry dashboard, native Windows System Tray app, and Windows OS-level resource optimizer.

## Architecture Overview

```
.
├── main.go                       # Entrypoint: Cross-Mode Single-Instance Guard & Version Handoff, Native System Tray, Auto-Portable (.\data\), HTTP server, startup Mutex, Auto-Rejoin/Recycle & Cluster loops
├── build.sh                      # Cross-compile & package complete portable HLMANAGER/ folder, HLMANAGER-win64.zip, and SHA256SUMS.txt
├── .github/workflows/            # Automated GitHub Actions Windows x64 Release builder on v* tags (publishes zip, exes & SHA256SUMS.txt)
├── internal/
│   ├── config/                   # Persistent JSON config (roscale64-config.json), presets, Cluster, Discord+Telegram Notifier, AutoRecycleOnLeak & Updater config
│   ├── instance/                 # Cross-mode global + local lock (hlmanager-active.lock & instance.lock), semver comparison, graceful /api/system/handoff, SHA-256 verification & Windows atomic .exe swap
│   ├── cluster/                  # Multi-VPS Hub & Worker zero-cookie telemetry sync, RecentLogs (25 lines), offline node detection, remote command queue & E2E ciphertext-only vault sync
│   ├── notify/                   # Rate-limited Discord Webhook + Telegram Bot API notifier (4 alert types: Dead Cookie, Disconnect, High RAM, VPS Offline)
│   ├── vaultcrypto/              # PBKDF2-HMAC-SHA256 (310k iter) + AES-256-GCM authenticated vault envelope + key zeroing
│   ├── winapi/                   # Pure-Go Windows x64 syscall bindings (incl. native Shell_NotifyIconW System Tray in tray_windows.go) + *_stub.go for Linux/macOS tests
│   ├── mutex/                    # Multi-instance singleton lock (CreateMutexW on ROBLOX_singletonEvent & ROBLOX_singletonMutex)
│   ├── optimizer/                # Process scanner, 25s startup warmup guard, auto-recovery, CPU/RAM/Window/Graphics/GPU/Pagefile modules
│   ├── accounts/                 # AES-256-GCM encrypted vault, Rolling Auto-Backups (incl. pre-passcode-change), Replace Cookie, Bulk Note, Duplicate Cleaner, Exact-Prefix Reattach, Persistent Auto-Rejoin & Auto-Recycle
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
   - Never call `v.CreateRollingBackup(...)` while holding `v.mu` (use `v.createRollingBackupLocked(...)` inside locked methods such as `ChangePasscode`).
   - All `/api/accounts/*`, `/api/groups/*`, `/api/cluster/config|command|test|sync-vault`, and `/api/vault/backups*` routes MUST call `s.requireUnlocked(w)` (`HTTP 423 Locked`).
   - Even when Hub mode binds `0.0.0.0`, `server.Handler()` middleware MUST reject every non-loopback request except `POST /api/cluster/heartbeat`, which requires constant-time `Bearer <ClusterSecret>` auth.
   - `cluster.HeartbeatPayload` MUST NEVER include plaintext `.ROBLOSECURITY` cookies or passcodes; E2E Vault Sync (`sync_vault`) transmits only the already-AES-256-GCM-sealed `vault.enc.json` ciphertext.
6. **Accurate Real-Time Status & Exact-Prefix Window Reattach:** Valid non-running accounts with `PresenceType == 0` MUST render as `OFFLINE`, `PresenceType == 1` as `ONLINE WEB`, and `PresenceType == 2` without local PID as `IN-GAME (EXT)`. Window title matching MUST use `matchWindowTitleExact` so `farm1` never false-matches `farm10`.

## Build, Vet, and Test Commands

```bash
go vet ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./...
node --check internal/server/web/app.js
go test -v ./...
./build.sh
```

## Main HTTP API Endpoints (`127.0.0.1:17964`)

- `GET /api/system/ping` | `POST /api/system/handoff` | `check-update` | `download-update` (SHA-256 verified) | `apply-update` | `restart-admin`
- `GET /api/vault/status` | `POST /api/vault/setup` | `unlock` | `lock` | `change-passcode` | `autolock` | `autorejoin` | `open-folder` | `migrate-portable` | `GET /api/vault/backup` | `POST /api/vault/restore` | `GET/POST /api/vault/backups*`
- `POST /api/cluster/heartbeat` (Bearer Secret, only remote-accessible route) | `POST /api/cluster/config` | `test` | `command` | `remove-node` | `sync-vault` (E2E ciphertext push)
- `POST /api/notify/config` (Discord + Telegram + 4 events) | `test`
- `GET /api/status` — Full snapshot (appVersion, security, system, config, mutex, graphics, accounts, accountCounts, groups, cluster, backups, directWave, cookieCheck, telemetry, logs)
- `POST /api/accounts/import` | `bulk-search` | `check` | `export` | `launch` | `launch-cancel` | `assign-group` | `note` | `note-bulk` | `replace-cookie` | `remove` | `remove-dead` | `remove-duplicates`
- `POST /api/groups/save` | `delete`
- `POST /api/telemetry` | `scan-folder` | `reset`
- `POST /api/optimizer/*`, `/api/windows/*`, `/api/graphics/*`, `/api/system/pagefile`, `/api/mutex/*`
