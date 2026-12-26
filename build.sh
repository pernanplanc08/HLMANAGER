#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")"
rm -rf dist/HLMANAGER dist/HLMANAGER-win64.zip
mkdir -p dist/HLMANAGER/data dist/HLMANAGER/backups

echo "[1/3] Building HLMANAGER.exe (Windows x64, GUI mode / no console)..."
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build \
  -trimpath \
  -ldflags="-s -w -H=windowsgui" \
  -o dist/HLMANAGER.exe \
  .

cp dist/HLMANAGER.exe dist/RoScale64.exe

echo "[2/3] Building HLMANAGER-console.exe (Windows x64, with debug console)..."
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build \
  -trimpath \
  -ldflags="-s -w" \
  -o dist/HLMANAGER-console.exe \
  .

echo "[3/3] Packaging complete portable folder dist/HLMANAGER/ & dist/HLMANAGER-win64.zip..."
cp dist/HLMANAGER.exe dist/HLMANAGER/HLMANAGER.exe
cp dist/HLMANAGER-console.exe dist/HLMANAGER/HLMANAGER-console.exe
printf "HLMANAGER Portable Mode active — data stored in .\\data\\ and rolling backups in .\\backups\\\r\n" > dist/HLMANAGER/portable.mode
touch dist/HLMANAGER/data/.keep dist/HLMANAGER/backups/.keep

cat > dist/HLMANAGER/BACA-DULU.txt << 'EOF'
================================================================
  HLMANAGER (RoScale64) v2.9 — Secure Core & Remote Ready
================================================================

STRUKTUR FOLDER:
  HLMANAGER.exe          -> Aplikasi utama (klik 2x untuk buka)
  HLMANAGER-console.exe  -> Versi dengan console log (untuk debug)
  portable.mode          -> Penanda agar semua data disimpan rapi di .\data\
  data\                  -> Lokasi brankas terenkripsi (vault.enc.json), cert TLS & config
  data\logs\             -> File log rotasi otomatis (maks. 2 MB x 3, cookie/secret disensor)
  backups\               -> Auto-backup rolling terenkripsi (maks. 10 versi)

FITUR UTAMA v2.9:
  - Keamanan Cluster TLS + HMAC-SHA256 Anti-Replay + Failover Hub:
    Koneksi antar-VPS terenkripsi HTTPS (auto-cert ECDSA P-256 + SHA-256 Pin),
    semua heartbeat & perintah jarak jauh bertanda tangan HMAC + anti-replay nonce,
    plus dukungan URL Hub Cadangan (auto-failover jika Hub utama down >3x).
  - Akses Dashboard Remote dari HP / Laptop (Opt-in via Tailscale/VPN):
    Buka dashboard dari HP lewat HTTPS (port 17965) + Login sesi anti brute-force
    & tampilan Mobile-Responsive. Endpoint sensitif (export cookie, ganti passcode,
    shutdown) tetap terkunci STRICT LOCALHOST-ONLY (127.0.0.1).
  - Seamless Update SHA-256 + Auto-Rollback & Channel Stable/Beta:
    Jika versi baru gagal menyala setelah update, skrip swap otomatis mengembalikan
    versi sebelumnya tanpa menutup Roblox.
  - Ketahanan Roblox API & Diagnostik Kompatibilitas:
    Adaptive backoff & circuit-breaker saat Roblox rate-limit (HTTP 429), override
    nama Mutex/prefix window, dan tombol Diagnostik Kompatibilitas 1-klik.
  - System Tray Icon Windows, Auto-Rejoin Permanen, Auto-Recycle Memory Leak,
    Notifikasi Discord + Telegram (4 Event), dan Multi-VPS Pro.

SHORTCUT KEYBOARD:
  Ctrl+F        : Cari username (tempel multi-baris otomatis buka Bulk Search)
  Ctrl+Shift+F  : Buka Bulk Username Search
  Ctrl+L        : Kunci Brankas sekarang
  Esc           : Tutup modal / hapus filter Bulk Search aktif
EOF

if command -v zip >/dev/null 2>&1; then
  (cd dist && zip -rq HLMANAGER-win64.zip HLMANAGER)
else
  python3 -c '
import os, zipfile
with zipfile.ZipFile("dist/HLMANAGER-win64.zip", "w", zipfile.ZIP_DEFLATED) as zf:
    for root, _, files in os.walk("dist/HLMANAGER"):
        for f in files:
            full = os.path.join(root, f)
            zf.write(full, os.path.relpath(full, "dist"))
'
fi

(cd dist && sha256sum HLMANAGER.exe RoScale64.exe HLMANAGER-console.exe HLMANAGER-win64.zip > SHA256SUMS.txt)
cat dist/SHA256SUMS.txt
ls -lh dist/HLMANAGER.exe dist/RoScale64.exe dist/HLMANAGER-console.exe dist/HLMANAGER-win64.zip dist/SHA256SUMS.txt
