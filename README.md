# HLMANAGER (RoScale64 v2.7)

> **Download Paket Utuh Portable (Windows x64):**
> Buka halaman **[GitHub Releases (Latest)](https://github.com/pernanplanc08/HLMANAGER/releases/latest)** lalu unduh **`HLMANAGER-win64.zip`** (berisi folder utuh `HLMANAGER/` siap ekstrak dengan `HLMANAGER.exe`, `portable.mode`, `data/`, `backups/`, dan `BACA-DULU.txt`) atau **`HLMANAGER.exe`** langsung untuk seamless update.
>
> **Untuk AI Agent / Developer:** Baca [AGENTS.md](./AGENTS.md) untuk peta arsitektur lengkap, daftar endpoint API, aturan kritis Win32/Kriptografi/Cluster, dan perintah build/test.

---

## Fitur Utama (v2.7)

- **📦 Paket Utuh Portable (`HLMANAGER/`) & Auto-Backup Rolling (`backups/`):**
  - Ekstrak 1 folder `HLMANAGER/` ke drive mana saja atau VPS: data terenkripsi otomatis tersimpan di `.\data\vault.enc.json` dan snapshot backup otomatis di `.\backups\` (maks. 10 versi terbaru sebelum hapus akun / restore / ganti cookie / update).
- **🔄 Single-Instance Guard & Seamless Update (Anti Bentrok 2 Aplikasi):**
  - Membuka `HLMANAGER.exe` versi yang sama tidak lagi membuat proses dobel — langsung memfokuskan jendela aktif.
  - Membuka versi lebih baru (atau pakai tombol **Update Offline (.exe)** di tab *Multi-VPS & Update*) otomatis melakukan **graceful handoff** tanpa menutup Roblox yang sedang berjalan, lalu langsung auto-reattach semua PID!
- **🌐 Multi-VPS / Multi-PC Cluster Sync (Zero-Cookie Network):**
  - Jalankan 1 mesin sebagai **Master Hub** dan VPS/PC lain sebagai **Worker Node** (lewat IP VPS, LAN, Tailscale, atau ZeroTier) memakai **Cluster Secret Token**.
  - Pantau status seluruh VPS (**ONLINE / VPS OFFLINE**, CPU, RAM, Commit, & semua akun) dalam 1 dashboard dan kirim **Remote Command** (`Remote Launch`, `Remote Tutup`, `Remote Trim RAM`, `Remote Ghost AFK`, `Remote Cek Cookie`) **tanpa pernah mengirim cookie `.ROBLOSECURITY` lewat jaringan**. Dashboard & Vault tetap terkunci ketat hanya untuk `127.0.0.1`.
- **🔎 Bulk Search v2 + Floating Bulk Action Bar + Replace Cookie 1-Klik:**
  - **Sticky Filter Banner** mencolok di atas tabel & indikator aktif di topbar (`🔎 Bulk (N) ×`) agar langsung terlihat saat filter Bulk aktif dan bisa dihapus 1 klik (atau tekan `Esc`).
  - Live counter username unik, daftar hasil interaktif dengan status real-time, tombol `Cari & Filter Tabel`, **Floating Bulk Action Bar** saat akun dicentang (`Launch`, `Cek`, `Pindah Grup`, `Ubah Note Massal`, `Export`, `Hapus`), serta **Ganti Cookie** tanpa menghapus Note/Grup.
- **⚡ Status Real-Time (`OFFLINE` / `ONLINE`), Webhook Discord & Optimizer Windows x64:**
  - Authenticated batch Presence API (10s), refresh UI 1,5s, Auto-Rejoin Watchdog opsional, notifikasi Discord Webhook opsional, AES-256-GCM + PBKDF2-SHA256 (310k), Account Groups, Multi-Instance Mutex, CPU Hard-Cap, EcoQoS, Trim RAM, Kernel Sweep, Pagefile Manager, dan Ghost AFK.

---

## Build dari Source (Linux / macOS / Windows)

Membutuhkan **Go 1.24+** (Pure Go, `CGO_ENABLED=0`, tanpa dependensi eksternal):

```bash
go vet ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./...
go test -v ./...
./build.sh
```
