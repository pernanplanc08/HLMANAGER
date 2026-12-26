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
  HLMANAGER (RoScale64) v2.7 — Paket Portable Utuh (Windows x64)
================================================================

STRUKTUR FOLDER:
  HLMANAGER.exe          -> Aplikasi utama (klik 2x untuk buka)
  HLMANAGER-console.exe  -> Versi dengan console log (untuk debug)
  portable.mode          -> Penanda agar semua data disimpan rapi di .\data\
  data\                  -> Lokasi brankas terenkripsi (vault.enc.json) & config
  backups\               -> Auto-backup rolling terenkripsi (maks. 10 versi)

CARA PAKAI:
  1. Ekstrak seluruh folder HLMANAGER ini ke mana saja (misal D:\HLMANAGER).
  2. Klik 2x HLMANAGER.exe, buat/masukkan Kode Enkripsi Lokal.
  3. Semua cookie disimpan terenkripsi AES-256-GCM di .\data\vault.enc.json.

CARA UPDATE TANPA MENUTUP ROBLOX:
  - Cara 1 (Dari dalam aplikasi): Buka tab [Multi-VPS & Update] -> klik
    [Update Offline (Pilih .exe Baru)] -> pilih HLMANAGER.exe versi baru.
  - Cara 2 (Langsung): Jalankan HLMANAGER.exe versi baru di folder yang sama;
    versi baru otomatis melakukan handoff halus dari versi lama tanpa menutup Roblox!

MULTI-VPS / MULTI-PC SYNC (ZERO-COOKIE):
  1. Di PC Utama / Master: buka tab [Multi-VPS & Update] -> pilih Mode [Master Hub],
     Bind [0.0.0.0], klik [Generate Token], lalu [Simpan Cluster] & restart 1x.
  2. Di tiap VPS lain: pilih Mode [Worker Node], isi Nama VPS (mis. VPS-SG-01),
     masukkan URL Hub (mis. http://IP-HUB:17964 atau IP Tailscale) & tempel Token,
     lalu klik [Simpan Cluster] & [Tes Koneksi Hub].
  * Cookie .ROBLOSECURITY TIDAK PERNAH dikirim lewat jaringan; Dashboard & Vault
    tetap terkunci ketat hanya untuk localhost (127.0.0.1).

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

ls -lh dist/HLMANAGER.exe dist/RoScale64.exe dist/HLMANAGER-console.exe dist/HLMANAGER-win64.zip
