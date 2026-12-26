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
  HLMANAGER (RoScale64) v2.8 — Bulletproof Portable Edition
================================================================

STRUKTUR FOLDER:
  HLMANAGER.exe          -> Aplikasi utama (klik 2x untuk buka)
  HLMANAGER-console.exe  -> Versi dengan console log (untuk debug)
  portable.mode          -> Penanda agar semua data disimpan rapi di .\data\
  data\                  -> Lokasi brankas terenkripsi (vault.enc.json) & config
  backups\               -> Auto-backup rolling terenkripsi (maks. 10 versi)

FITUR UTAMA v2.8:
  - System Tray Icon Windows: Tutup jendela dashboard tidak mematikan aplikasi;
    klik kanan ikon HLMANAGER di System Tray (dekat jam) untuk Buka Dashboard,
    Trim RAM, Ghost AFK, Kunci Brankas, atau Keluar Total.
  - 1-Click Update Otomatis (SHA-256) & Anti Bentrok Cross-Mode:
    Update langsung dari tab [Multi-VPS & Update] atau buka .exe versi baru —
    otomatis verifikasi checksum SHA-256 & handoff halus tanpa menutup Roblox.
  - Auto-Rejoin Permanen + Auto-Recycle Anti-Memory-Leak:
    Target Place/Job disimpan permanen & client RAM bocor bisa di-restart otomatis.
  - Notifikasi Real-Time Discord & Telegram Bot:
    Alert Dead Cookie, Disconnect/Kicked, Commit RAM >= 90%, dan VPS Offline.
  - Multi-VPS Pro:
    Remote Bulk Launch, Remote Log Viewer, Cross-VPS Bulk Search, dan
    E2E Encrypted Vault Sync (hanya ciphertext vault.enc.json AES-256-GCM).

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
