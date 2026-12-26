# HLMANAGER (RoScale64 v2.8 — Bulletproof Edition)

> **Download Paket Utuh Portable (Windows x64):**
> Buka halaman **[GitHub Releases (Latest)](https://github.com/pernanplanc08/HLMANAGER/releases/latest)** lalu unduh **`HLMANAGER-win64.zip`** (berisi folder utuh `HLMANAGER/` siap ekstrak dengan `HLMANAGER.exe`, `portable.mode`, `data/`, `backups/`, dan `BACA-DULU.txt`), **`SHA256SUMS.txt`**, atau gunakan **1-Click Online Auto-Update** langsung dari dalam HLMANAGER.
>
> **Untuk AI Agent / Developer:** Baca [AGENTS.md](./AGENTS.md) untuk peta arsitektur lengkap, daftar endpoint API, aturan kritis Win32/Kriptografi/Cluster, dan perintah build/test.

---

## Fitur Utama (v2.8)

- **🖥 Native Windows System Tray Icon (Pure Go):**
  - Menutup jendela dashboard (`X`) tidak lagi mematikan HLMANAGER — aplikasi tetap hidup di System Tray (dekat jam) dengan menu klik kanan cepat: *Buka Dashboard*, *Trim All RAM*, *Toggle Ghost AFK*, *Kunci Brankas*, dan *Keluar Total*.
- **🔄 Cross-Mode Single-Instance Lock, 1-Click Online Update & Verifikasi SHA-256:**
  - Pointer lock global (`%TEMP%\hlmanager-active.lock`) memastikan migrasi dari AppData (`RoScale64.exe`) ke Portable (`HLMANAGER.exe`) tidak pernah bentrok port `17964`.
  - Tombol **⬇ Download & Update Otomatis (SHA-256)** di tab *Multi-VPS & Update* mengunduh rilis terbaru GitHub, memverifikasi checksum `SHA256SUMS.txt` & header PE, membuat backup otomatis, lalu *atomic-swap* & *handoff* tanpa menutup Roblox.
- **🌐 Multi-VPS Pro (Zero-Cookie + E2E Vault Sync + Remote Bulk Launch + Remote Logs):**
  - KPI card dinamis otomatis mengikuti node yang sedang dipilih (*Lokal*, *VPS tertentu*, atau *🌐 Semua Mesin*).
  - Centang banyak akun pada VPS Worker untuk **Remote Bulk Launch**, pantau **Live Log Remote VPS** (25 baris terbaru), cari username lintas seluruh VPS dengan **Cross-VPS Bulk Search** (`ONLINE` / `OFFLINE` / `DEAD` + tag mesin), dan kirim brankas antar VPS secara aman lewat **E2E Encrypted Vault Sync** (hanya ciphertext `vault.enc.json` AES-256-GCM).
- **🛡 Auto-Rejoin Permanen + Auto-Recycle Anti-Memory-Leak + Exact Auto-Reattach:**
  - Target `PlaceID`/`JobID`/`PrivateCode` tersimpan permanen di `runtime-bindings.json` sehingga Auto-Rejoin tetap jalan setelah restart/update.
  - Opsi **Auto-Recycle Anti-Memory-Leak** otomatis me-restart client yang RAM-nya melewati `Leak Limit MB`.
  - Perbaikan matching judul jendela exact-prefix agar `farm1` tidak pernah salah menempel ke `farm10`.
- **🔔 Notifikasi Real-Time Discord & Telegram Bot (4 Event):**
  - Mendukung Discord Webhook dan Telegram Bot API sekaligus (rate-limited 5 menit per event) untuk: **Dead Cookie**, **Disconnect/Kicked**, **Commit RAM >= 90%**, dan **VPS Offline**.
- **✨ UI Polish & Keamanan Brankas:**
  - Modal dark-mode untuk **Ganti Cookie** & **Ubah Note** (single/bulk), **Sorting Kolom Tabel** (Username, Status, RAM, Uptime, Currency/jam), **Rolling Backup** otomatis sebelum ganti passcode, dan **Hapus Akun Duplikat** 1-klik.

---

## Build dari Source (Linux / macOS / Windows)

Membutuhkan **Go 1.24+** (Pure Go, `CGO_ENABLED=0`, tanpa dependensi eksternal):

```bash
go vet ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./...
node --check internal/server/web/app.js
go test -v ./...
./build.sh
```
