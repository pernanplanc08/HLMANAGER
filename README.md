# HLMANAGER (RoScale64 v2.6)

> **Download Aplikasi Siap Pakai (Windows x64):**
> Buka halaman **[GitHub Releases (Latest)](https://github.com/pernanplanc08/HLMANAGER/releases/latest)** lalu unduh langsung **`RoScale64.exe`** atau **`HLMANAGER-win64.zip`** di bagian **Assets**.
>
> **Untuk AI Agent / Developer:** Baca [AGENTS.md](./AGENTS.md) untuk peta arsitektur lengkap, daftar endpoint API, aturan kritis Win32/Kriptografi, dan perintah build/test.

---

## Fitur Utama (v2.6)

- **⚡ Status Akun Real-Time & Akurat (`OFFLINE` = Benar-Benar OFF):**
  - Tidak ada lagi status `ACTIVE` yang membingungkan: akun dengan cookie valid yang sedang tidak jalan sekarang tegas bertanda **`○ OFFLINE`**.
  - **Authenticated Batch Roblox Presence API:** Polling otomatis tiap 10 detik (chunk 50 user/batch) memakai cookie valid dari brankas + trigger instan saat Unlock/Launch/Close, mendeteksi **`ONLINE WEB`**, **`IN-GAME (EXT)`**, **`RUNNING`**, **`FARMING`**, **`BOOTING`**, **`GHOST AFK`**, **`WARNING`**, dan **`DEAD COOKIE`**.
  - Refresh dashboard **1,5 detik** + opsi **Auto-Rejoin Watchdog** (default OFF) yang otomatis meluncurkan ulang akun jika crash/disconnect >20 detik (tidak aktif untuk akun yang ditutup manual).
- **📂 Penyimpanan Transparan & Auto-Portable Mode (`.\data\`):**
  - Default menyimpan data terenkripsi di `%LOCALAPPDATA%\RoScale64\vault.enc.json` (sehingga update `.exe` tidak menghapus akun).
  - **Auto-Portable Mode:** Jika ada folder `.\data\` atau file `portable.mode` di sebelah `RoScale64.exe`, aplikasi otomatis menyimpan semua data di `.\data\`.
  - Di tab **🔒 Keamanan & Enkripsi**, tersedia tombol 1-klik **`📂 Buka Folder Data`**, **`📦 Pindah ke Portable (.\data\)`**, **`⬇ Backup (.enc.json)`**, dan **`⬆ Restore Backup`**.
- **🔒 Enkripsi Brankas Cookie Lokal (Master Passcode + AES-256-GCM):**
  - Saat dibuka, aplikasi menampilkan **Lock Screen** untuk memasukkan **Kode Enkripsi Lokal** (pertama kali buka akan diminta membuat passcode).
  - Seluruh brankas akun & grup disimpan terenkripsi menggunakan **PBKDF2-HMAC-SHA256 (310.000 iterasi + 16-byte random salt)** + **AES-256-GCM (12-byte random nonce + AAD)**, zeroing kunci di RAM saat dikunci, anti brute-force backoff, **Auto-Lock Idle**, dan konfirmasi passcode sebelum Export Cookie.
- **🔎 Pencarian Username Single & Bulk Search (Auto-Detect Multi-Line Paste):**
  - **Tempel daftar ke bawah langsung di kotak pencarian atas** -> otomatis membuka **Bulk Search** dan langsung mencari!
  - Lihat daftar **Ditemukan (`Salin Ditemukan`)** vs **Tidak Ditemukan (`Salin Daftar Missing`)**, lalu 1-klik **Filter Tabel** atau **Centang Semua Hasil**.
- **📁 Account Groups / Tim, Direct Wave-Launch & Optimizer Windows x64:**
  - Group warna + Default Place/Job ID, Multi-Instance Mutex saat startup, 25s warmup guard, Auto-Reattach PID, Deskripsi ala Horse Manager, CPU Hard-Cap, EcoQoS, E-Core Pinning, Working Set Trim, Kernel RAM Sweep (Admin), Pagefile Manager, Ultra-Micro Grid (`240×150`), Ghost AFK, Smooth Plastic, Dual-GPU Switch, dan WASAPI Mute.

---

## Build dari Source (Linux / macOS / Windows)

Membutuhkan **Go 1.24+** (Pure Go, `CGO_ENABLED=0`, tanpa dependensi eksternal):

```bash
go vet ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./...
go test -v ./...
./build.sh
```
