# HLMANAGER (RoScale64 v2.9 — Secure Core & Remote Ready Edition)

> **Download Paket Utuh Portable (Windows x64):**
> Buka halaman **[GitHub Releases (Latest)](https://github.com/pernanplanc08/HLMANAGER/releases/latest)** lalu unduh **`HLMANAGER-win64.zip`** (berisi folder utuh `HLMANAGER/` siap ekstrak dengan `HLMANAGER.exe`, `portable.mode`, `data/`, `backups/`, dan `BACA-DULU.txt`), **`SHA256SUMS.txt`**, atau gunakan **1-Click Online Auto-Update (SHA-256 + Auto-Rollback)** langsung dari dalam HLMANAGER.
>
> **Untuk AI Agent / Developer:** Baca [AGENTS.md](./AGENTS.md) untuk peta arsitektur lengkap, daftar endpoint API, aturan kritis Win32/Kriptografi/Cluster, dan perintah build/test.

---

## Fitur Utama (v2.9)

- **🔐 Cluster Security (Built-in TLS + Cert Pinning + HMAC-SHA256 Anti-Replay + Failover):**
  - Listener HTTPS terpisah (`RemotePort`, default `17965`) memakai sertifikat ECDSA P-256 auto-generated (`cluster-cert.pem`) dengan **SHA-256 Certificate Fingerprint Pinning** untuk mencegah MITM, sementara desktop lokal tetap mulus di `http://127.0.0.1:17964`.
  - Seluruh heartbeat & `RemoteCommand` ditandatangani **HMAC-SHA256 + Timestamp (±90 dtk) + Nonce Replay Cache** untuk memblokir *replay attack* & pemalsuan perintah.
  - Mendukung **Backup / Failover Hub URL** di Worker: otomatis pindah ke Hub cadangan jika Hub utama gagal >3x berturut-turut dan kembali saat Hub utama pulih.
- **📱 Opt-in Remote Dashboard Access (HP / Laptop via Tailscale/VPN) & Mobile-Responsive UI:**
  - Buka dashboard dari HP/laptop lewat HTTPS dengan **Login Sesi (`HttpOnly`, `SameSite=Strict`)** + password terpisah dari passcode Brankas + **anti brute-force** (blokir 60 dtk setelah 5x gagal).
  - Endpoint sensitif (`/api/accounts/export`, `/api/vault/change-passcode`, `/api/vault/backup|restore`, `/api/auth/config`, `/api/shutdown`, dll.) tetap **STRICT LOCALHOST-ONLY (`403 Forbidden`)** walau sudah login remote.
  - Layout responsive mobile (`<=768px`) dengan tombol ramah sentuh dan tabel scrollable mulus.
- **🛡 Ketahanan Roblox API, Diagnostik Kompatibilitas & Rotating Redacted Logger:**
  - Exponential backoff + circuit-breaker cooldown untuk rate limit Roblox (`HTTP 429`/`5xx`) pada Presence API & cookie checker.
  - Override konfigurasi `RobloxMutexName` & `RobloxWindowPrefixes` + endpoint `GET /api/system/diagnostics` untuk pemeriksaan kompatibilitas 1-klik.
  - File log rotasi otomatis (`data/logs/hlmanager.log`, max 2 MB × 3 file) dengan sensor otomatis untuk `.ROBLOSECURITY`, `Bearer`, token, dan passcode.
- **⬆ Updater SHA-256 dengan Auto-Rollback & Channel Stable/Beta:**
  - Skrip update swap menunggu 5 detik untuk memastikan versi baru menyala; jika langsung crash, otomatis *rollback* ke `.old`.
  - Mendukung pemilihan channel `stable` atau `beta` (prerelease).
- **🖥 Fitur Inti Portable & Multi-VPS:**
  - Native Windows System Tray Icon, Cross-Mode Port-Scoped Single-Instance Lock & Handoff, Auto-Rejoin permanen, Auto-Recycle Anti-Memory-Leak, Notifikasi Discord + Telegram (4 Event), dan E2E Encrypted Vault Sync.

---

## Build & Verifikasi dari Source

Membutuhkan **Go 1.24+** (Pure Go, `CGO_ENABLED=0`, tanpa dependensi eksternal):

```bash
go vet ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./...
node --check internal/server/web/app.js
go test -race -count=1 -cover ./...
./build.sh
```
