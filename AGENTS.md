# AGENTS.md — Developer & AI Agent Guide for HLMANAGER (RoScale64)

This repository contains **HLMANAGER** (`RoScale64` v2.9), a portable Windows x64 (pure Go, `CGO_ENABLED=0`) encrypted multi-client Roblox account manager, secure TLS/HMAC Multi-VPS cluster command center, opt-in remote-accessible mobile dashboard, account group organizer, single/bulk username searcher, real-time status & telemetry dashboard, native Windows System Tray app, and Windows OS-level resource optimizer.

## Architecture Overview

```
.
├── main.go                       # Entrypoint: Port-scoped Single-Instance Guard & Handoff, Native System Tray, Auto-Portable (.\data\), Local HTTP (17964) + Dedicated Remote/Cluster HTTPS (17965) listeners, Rotating Logger, startup Mutex, Auto-Rejoin/Recycle & Cluster loops
├── build.sh                      # Cross-compile & package complete portable HLMANAGER/ folder, HLMANAGER-win64.zip, and SHA256SUMS.txt
├── .github/workflows/            # Automated GitHub Actions: windows-latest unit+smoke test, Linux race tests, optional Authenticode signing hook, Build Provenance Attestation & Windows x64 Release publisher
├── internal/
│   ├── config/                   # Persistent JSON config (roscale64-config.json), presets, Cluster TLS/HMAC/Failover, Remote Auth hashes, UpdateChannel, Roblox overrides & Notifier config
│   ├── instance/                 # Port-scoped cross-mode lock (hlmanager-active-<port>.lock & instance.lock), semver comparison, graceful handoff, SHA-256 verification & Windows atomic .exe swap with 5s Auto-Rollback
│   ├── cluster/                  # Multi-VPS Hub & Worker zero-cookie telemetry sync, ECDSA P-256 self-signed TLS + SHA-256 cert pinning (tls.go), HMAC-SHA256 + nonce replay cache for heartbeats & commands (signing.go), Backup Hub auto-failover, RecentLogs & E2E vault sync
│   ├── notify/                   # Rate-limited Discord Webhook + Telegram Bot API notifier (4 alert types: Dead Cookie, Disconnect, High RAM, VPS Offline)
│   ├── vaultcrypto/              # PBKDF2-HMAC-SHA256 (310k iter) + AES-256-GCM authenticated vault envelope + key zeroing
│   ├── winapi/                   # Pure-Go Windows x64 syscall bindings (incl. native Shell_NotifyIconW System Tray in tray_windows.go) + *_stub.go for Linux/macOS tests
│   ├── mutex/                    # Multi-instance singleton lock (CreateMutexW on ROBLOX_singletonEvent or custom override & ROBLOX_singletonMutex)
│   ├── optimizer/                # Process scanner, 25s startup warmup guard, auto-recovery, rotating redacted file logger (logs/hlmanager.log), CPU/RAM/Window/Graphics/GPU/Pagefile modules
│   ├── accounts/                 # AES-256-GCM encrypted vault, Rolling Auto-Backups, Replace Cookie, Bulk Note, Duplicate Cleaner, Exact-Prefix + Override Reattach, Persistent Auto-Rejoin, Auto-Recycle & 429/5xx backoff
│   ├── telemetry/                # Live metrics: POST /api/telemetry, recursive JSON Folder Watcher, official Roblox log parser, chunked authenticated 10s Presence API poller with 429/5xx circuit-breaker cooldown
│   ├── rambridge/                # Optional Roblox Account Manager 3.7.2 WebServer (port 7963) bridge
│   └── server/                   # Localhost-isolated HTTP REST API + opt-in Remote Session Auth (auth.go: PBKDF2, HttpOnly cookies, brute-force lockout, strict local-only guardrails) + HTTP 423 Locked guard + //go:embed web/* mobile-responsive dark-mode dashboard
```

## Key Engineering Rules & Invariants

1. **Zero CGo & Stdlib-Only Go:** Keep `CGO_ENABLED=0` and zero external Go dependencies so `GOOS=windows GOARCH=amd64 go build` works offline from any OS.
2. **Never Throttle Roblox During Startup:** `optimizer/engine.go` enforces `StartupGraceSec` (default `25s`) before applying CPU Hard-Cap, EcoQoS, Idle Priority, or Working Set Trim.
3. **Never Block on Win32 Window Calls:** Always use `SendMessageTimeoutW(..., SMTO_ABORTIFHUNG, ...)`, `SWP_ASYNCWINDOWPOS`, and `ShowWindowAsync`.
4. **ROBLOX_singletonEvent Must Be a Mutex:** `CreateSingletonEvent` intentionally calls `CreateMutexW` on `ROBLOX_singletonEvent` (or user-configured `RobloxMutexName`).
5. **Security, Anti-Replay & Zero-Cookie Isolation:**
   - All cookies and groups live inside `vault.enc.json` sealed via `internal/vaultcrypto` (PBKDF2-HMAC-SHA256 310k + AES-256-GCM with AAD).
   - Never call `v.CreateRollingBackup(...)` while holding `v.mu` (use `v.createRollingBackupLocked(...)` inside locked methods such as `ChangePasscode`).
   - All `/api/accounts/*`, `/api/groups/*`, `/api/cluster/config|command|test|sync-vault`, `/api/auth/config`, and `/api/vault/backups*` routes MUST call `s.requireUnlocked(w)` (`HTTP 423 Locked`).
   - `server.Handler()` rejects all non-loopback requests except `/api/cluster/heartbeat` unless `RemoteAccessEnabled` is true with a configured password hash. Even when logged in remotely, sensitive routes (`isStrictLocalOnlyPath`: cookie export, vault backup/restore/change-passcode/migrate/open-folder, auth/config, handoff, restart-admin, updater, shutdown) MUST ALWAYS return `403 Forbidden` for non-loopback requests.
   - `sanitizedConfig(...)` MUST NEVER expose `RemotePassHash`/`RemotePassSalt` over HTTP, and MUST strip `ClusterSecret`/webhook/GitHub tokens for non-loopback callers.
   - `POST /api/cluster/heartbeat` validates HMAC-SHA256 (`X-HLM-Timestamp`, `X-HLM-Nonce`, `X-HLM-Signature`) with replay cache when `ClusterStrictHMAC` is enabled; Hub signs all `RemoteCommand` payloads and Workers verify signature + freshness + replay cache before executing.
   - `cluster.HeartbeatPayload` MUST NEVER include plaintext `.ROBLOSECURITY` cookies or passcodes; rotating log files MUST pass through `optimizer.SanitizeLogMessage`.
6. **Accurate Real-Time Status & Exact-Prefix Window Reattach:** Valid non-running accounts with `PresenceType == 0` MUST render as `OFFLINE`, `PresenceType == 1` as `ONLINE WEB`, and `PresenceType == 2` without local PID as `IN-GAME (EXT)`. Window title matching MUST use `matchWindowTitleWithPrefixes` so `farm1` never false-matches `farm10`.

## Build, Vet, and Test Commands

```bash
go vet ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./...
node --check internal/server/web/app.js
go test -race -count=1 -cover ./...
./build.sh
```

## Main HTTP API Endpoints (`127.0.0.1:17964` local HTTP / `0.0.0.0:17965` optional Remote & Cluster HTTPS)

- `GET /api/auth/status` | `POST /api/auth/login` | `logout` | `logout-all` | `config` (localhost-only)
- `GET /api/system/ping` | `diagnostics` | `POST /api/system/handoff` | `check-update` (`stable`/`beta`) | `download-update` (SHA-256 + auto-rollback) | `apply-update` | `restart-admin`
- `GET /api/vault/status` | `POST /api/vault/setup` | `unlock` | `lock` | `change-passcode` | `autolock` | `autorejoin` | `open-folder` | `migrate-portable` | `GET /api/vault/backup` | `POST /api/vault/restore` | `GET/POST /api/vault/backups*`
- `POST /api/cluster/heartbeat` (HMAC-SHA256 + anti-replay) | `POST /api/cluster/config` | `test` | `command` | `remove-node` | `sync-vault` (E2E ciphertext push)
- `POST /api/notify/config` (Discord + Telegram + 4 events) | `test`
- `GET /api/status` — Full snapshot (appVersion, isLocal, remoteAuth, security, system, sanitized config, mutex, graphics, accounts, accountCounts, groups, cluster, backups, directWave, cookieCheck, telemetry + rateLimit, logs)
- `POST /api/accounts/import` | `bulk-search` | `check` | `export` (localhost-only) | `launch` | `launch-cancel` | `assign-group` | `note` | `note-bulk` | `replace-cookie` | `remove` | `remove-dead` | `remove-duplicates`
- `POST /api/groups/save` | `delete`
- `POST /api/telemetry` | `scan-folder` | `reset`
- `POST /api/optimizer/*`, `/api/windows/*`, `/api/graphics/*`, `/api/system/pagefile`, `/api/mutex/*`
