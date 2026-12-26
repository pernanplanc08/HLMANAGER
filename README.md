# HLMANAGER (RoScale64 v2.5)

> **Download Aplikasi Siap Pakai (Windows x64):**
> Buka halaman **[GitHub Releases (Latest)](https://github.com/pernanplanc08/HLMANAGER/releases/latest)** lalu unduh langsung **`RoScale64.exe`** atau **`HLMANAGER-win64.zip`** di bagian **Assets**.
>
> **Untuk AI Agent / Developer:** Baca [AGENTS.md](./AGENTS.md) untuk peta arsitektur lengkap, daftar endpoint API, aturan kritis Win32/Kriptografi, dan perintah build/test.

---

## Fitur Utama (v2.5)

- **🔒 Enkripsi Brankas Cookie Lokal (Master Passcode + AES-256-GCM):**
  - Saat dibuka, aplikasi menampilkan **Lock Screen** untuk memasukkan **Kode Enkripsi Lokal** (pertama kali buka akan diminta membuat passcode).
  - Seluruh brankas akun & grup disimpan terenkripsi dalam `%LOCALAPPDATA%\RoScale64\vault.enc.json` menggunakan **PBKDF2-HMAC-SHA256 (310.000 iterasi + 16-byte random salt)** + **AES-256-GCM (12-byte random nonce + AAD)**.
  - **Migrasi Otomatis dari v2.4:** Brankas lama (`accounts-vault.json`) otomatis dimigrasi aman ke `vault.enc.json` lalu file lama ditimpa nol & dihapus.
  - **Proteksi Runtime:** Kunci AES di-zeroing dari RAM saat dikunci (`🔒 Lock`), anti brute-force backoff, **Auto-Lock Idle**, **Ubah Passcode**, dan **konfirmasi passcode sebelum Export Cookie**.
- **🔎 Pencarian Username Single & Bulk Search:**
  - **Single Search:** Cari real-time berdasarkan `username`, `displayName`, `userId`, `note`, `group`, maupun `PID`.
  - **Bulk Search:** Tempel puluhan/ratusan username sekaligus (baris baru, koma, spasi, atau `username:pass`), pilih **Exact Match** atau **Contains**, lihat jumlah **Ditemukan vs Tidak Ditemukan** (bisa salin daftar *missing*), lalu 1-klik **Filter Tabel** atau **Centang Semua Hasil** untuk langsung Launch / Move Group / Check / Export.
- **📁 Account Groups / Tim:**
  - Buat, ubah nama/warna, dan setel **Default Place ID & Job ID** per grup.
  - Bar tab filter grup, tampilan **Collapsible Grouped Table**, pindah grup massal (**`Move Group`**), serta **`▶ Launch Grup`** 1-klik.
- **⚡ Direct Auth-Ticket Wave-Launch & Auto-Reattach:**
  - Multi-Instance Mutex otomatis saat startup (`CreateMutexW` pada `ROBLOX_singletonEvent` & `ROBLOX_singletonMutex`), 25s startup warmup guard agar tidak freeze, dan auto-reattach PID tanpa relaunch.
- **📊 Deskripsi & Telemetry ala Horse Manager + Optimizer Windows x64:**
  - Mendukung `POST /api/telemetry`, Recursive JSON Folder Watcher, log resmi Roblox, Presence API, serta CPU Hard-Cap, EcoQoS, E-Core Pinning, Working Set Trim, Kernel Page Combining/Standby Sweep (Admin), Pagefile Manager, Ultra-Micro Grid (`240×150`), Ghost AFK Mode, Smooth Plastic, Dual-GPU Switch, dan WASAPI Mute.

---

## Build dari Source (Linux / macOS / Windows)

Membutuhkan **Go 1.24+** (Pure Go, `CGO_ENABLED=0`, tanpa dependensi eksternal):

```bash
go vet ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./...
go test -v ./...
./build.sh
```
