# HLMANAGER (RoScale64 v2.4)

Aplikasi desktop **Windows x64 native (1 file `.exe`, Pure Go, tanpa DLL eksternal)** untuk mengelola banyak akun Roblox berbasis cookie **`.ROBLOSECURITY`**, pengelompokan **Account Groups / Tim**, **Deskripsi & Telemetry real-time ala Horse Manager**, serta **mesin optimasi CPU, RAM, GPU, Window, dan Pagefile**.

> **Untuk AI Agent / Developer:** Lihat [AGENTS.md](./AGENTS.md) untuk peta arsitektur lengkap, daftar endpoint API, aturan Win32 kritis, serta perintah build & test.

---

## Fitur Utama (v2.4)

- **Brankas Cookie Terenkripsi Windows DPAPI:**
  - Impor 1 atau banyak cookie sekaligus (`_|WARNING:...`, `.ROBLOSECURITY=...`, atau `user:pass:cookie`).
  - Verifikasi cookie massal paralel (`users.roblox.com/v1/users/authenticated`).
  - **Auto-Reattach PID persisten (`runtime-bindings.json` + judul jendela + log Roblox):** tutup/update aplikasi tanpa perlu relaunch Roblox yang sedang berjalan.
- **Account Groups / Tim:**
  - Buat, edit nama/warna, dan atur **Default Place ID & Job ID** per grup.
  - Bar filter grup di atas tabel, tampilan **Collapsible Grouped Table**, tombol **`Move Group`** massal, serta **`▶ Launch Grup`** 1-klik.
- **Direct Auth-Ticket & Smart Wave-Launch:**
  - Multi-Instance Mutex otomatis saat startup (`CreateMutexW` pada `ROBLOX_singletonEvent` & `ROBLOX_singletonMutex`).
  - Peluncuran bergelombang sambil menunggu CPU tenang & Commit RAM aman, dengan *Startup Warmup Grace Period* 25 detik agar Roblox tidak freeze saat booting.
- **Deskripsi & Telemetry ala Horse Manager:**
  - Menampilkan `Note • 💰 Currency • 💰 Rate/h (+Gained) • ⭐ Level (%) • ⏳ ETA • ⚡ FPS (avg) • 🎯 Quest • ● In-Game • PID • RAM • Cap % • EcoQoS • Uptime`.
  - Mendukung **Local HTTP API (`POST http://127.0.0.1:17964/api/telemetry`)**, **Recursive JSON Folder Watcher**, pembaca log resmi `%LOCALAPPDATA%\Roblox\logs`, serta **Roblox Presence API**.
- **Optimizer Ekstrem Windows x64:**
  - **CPU:** Job Object Hard-Cap (`SetInformationJobObject`), EcoQoS (`SetProcessInformation`), Priority, E-Core Pinning (`SetProcessDefaultCpuSets`), Mode Dingin (matikan Turbo Boost).
  - **RAM:** Auto-Trim Working Set, Kernel Page Combining & Standby RAM Sweep (Admin), Pagefile Manager 4–128 GB (Admin), Anti-Freeze & Leak Watchdog.
  - **Window, Grafik, GPU & Audio:** Ultra-Micro Grid (`240×150`), Ghost / Sleep AFK Mode (`~0–5% GPU`), `GlobalBasicSettings_13.xml` preset, Smooth Plastic (backup/restore tekstur HD), Dual-GPU Switch (`iGPU`/`dGPU`), dan WASAPI per-process mute.

---

## Build dari Source (Linux / macOS / Windows)

Membutuhkan **Go 1.24+** (tanpa CGo & tanpa dependensi eksternal):

```bash
go test -v ./...
./build.sh
```

Hasil build Windows x64 akan muncul di `dist/RoScale64.exe` (GUI) dan `dist/RoScale64-console.exe` (Console).
