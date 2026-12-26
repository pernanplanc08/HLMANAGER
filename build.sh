#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")"
mkdir -p dist

echo "[1/2] Building RoScale64.exe (Windows x64, GUI mode / no console)..."
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build \
  -trimpath \
  -ldflags="-s -w -H=windowsgui" \
  -o dist/RoScale64.exe \
  .

echo "[2/2] Building RoScale64-console.exe (Windows x64, with debug console)..."
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build \
  -trimpath \
  -ldflags="-s -w" \
  -o dist/RoScale64-console.exe \
  .

ls -lh dist/RoScale64*.exe
