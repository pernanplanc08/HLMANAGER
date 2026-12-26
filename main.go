package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"roscale64/internal/accounts"
	"roscale64/internal/cluster"
	"roscale64/internal/config"
	"roscale64/internal/instance"
	"roscale64/internal/mutex"
	"roscale64/internal/notify"
	"roscale64/internal/optimizer"
	"roscale64/internal/rambridge"
	"roscale64/internal/server"
	"roscale64/internal/telemetry"
	"roscale64/internal/winapi"
)

func resolveAppDir() (string, bool) {
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		portableData := filepath.Join(exeDir, "data")
		portableFlag := filepath.Join(exeDir, "portable.mode")
		if info, err := os.Stat(portableData); err == nil && info.IsDir() {
			return portableData, true
		}
		if _, err := os.Stat(portableFlag); err == nil {
			return portableData, true
		}
	}
	if base := os.Getenv("LOCALAPPDATA"); base != "" {
		return filepath.Join(base, "RoScale64"), false
	}
	if exe, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(exe), "data"), true
	}
	return ".", true
}

func main() {
	portFlag := flag.Int("port", 0, "Port lokal untuk Web UI (default dari config: 17964)")
	noOpen := flag.Bool("no-open", false, "Jangan buka jendela aplikasi secara otomatis")
	replaceFlag := flag.Bool("replace", false, "Gantikan instance HLMANAGER yang sedang berjalan secara halus (tanpa menutup Roblox)")
	flag.Parse()

	appDir, isPortable := resolveAppDir()
	_ = os.MkdirAll(appDir, 0o755)

	store := config.NewStore(appDir)
	cfg := store.Get()
	port := cfg.Port
	if *portFlag > 0 {
		port = *portFlag
	}
	if port <= 0 {
		port = 17964
	}

	// Single-Instance Guard & Seamless Version Handoff (port-scoped cross-mode lock)
	existingURL, shouldExit, handedOff, _ := instance.CheckExistingOrHandoff(appDir, instance.AppVersion, port, *replaceFlag)
	if shouldExit {
		fmt.Printf("HLMANAGER sudah berjalan di %s — membuka jendela aktif...\n", existingURL)
		if !*noOpen && winapi.IsWindows() {
			winapi.OpenDesktopApp(existingURL)
		}
		return
	}

	engine := optimizer.NewEngine(store)
	holder := mutex.NewHolder()
	notifier := notify.New(store)
	tele := telemetry.NewManager(store)
	vault := accounts.NewVault(appDir, store, engine, holder)
	vault.SetPortable(isPortable)
	vault.SetTelemetry(tele)
	vault.SetNotifier(notifier)
	bridge := rambridge.NewBridge(store, engine)
	clust := cluster.NewManager(store, engine, vault, notifier)

	// Always acquire Multi-Instance Mutex at startup before any Roblox process runs!
	if st, err := holder.Enable(); err != nil {
		engine.Log("warn", "Mutex startup gagal: %v", err)
	} else {
		engine.Log("info", "Multi-Instance Mutex aktif saat startup (EventOwned=%v, Conflict=%v).", st.EventOwned, st.Conflict)
	}
	if handedOff {
		engine.Log("info", "Handoff mulus dari versi sebelumnya berhasil! Semua proses Roblox tetap berjalan & di-reattach otomatis.")
	}

	engine.StartBackgroundLoop()
	vault.StartAutoRejoinLoop()
	clust.Start()
	tele.Start(vault.AllUserIDs, vault.AnyValidCookie, func() []uint32 {
		clients := engine.ListClients()
		pids := make([]uint32, 0, len(clients))
		for _, c := range clients {
			pids = append(pids, c.PID)
		}
		return pids
	})

	modeLabel := "AppData"
	if isPortable {
		modeLabel = "Portable"
	}
	engine.Log("info", "HLMANAGER v%s aktif (Mode=%s, Cluster=%s, Dir=%s, Admin=%v, CPU=%dT).",
		instance.AppVersion, modeLabel, cfg.ClusterMode, appDir, winapi.IsAdmin(), engine.Snapshot().CpuTopology.TotalLogical)

	// Bind address: 127.0.0.1 by default; 0.0.0.0 allowed ONLY in Hub mode (server middleware enforces
	// that all UI/Vault/Admin endpoints remain strictly 127.0.0.1 localhost-only!).
	bindHost := "127.0.0.1"
	if cfg.ClusterMode == "hub" && strings.TrimSpace(cfg.ClusterBindAddr) == "0.0.0.0" {
		bindHost = "0.0.0.0"
	}
	addr := fmt.Sprintf("%s:%d", bindHost, port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		ln, err = net.Listen("tcp", fmt.Sprintf("%s:0", bindHost))
		if err != nil {
			ln, err = net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				log.Fatalf("Gagal membuka port lokal: %v", err)
			}
		}
	}
	actualPort := ln.Addr().(*net.TCPAddr).Port
	actualURL := fmt.Sprintf("http://127.0.0.1:%d", actualPort)
	handoffToken := instance.GenerateToken()

	_ = instance.WriteLock(appDir, instance.LockInfo{
		PID:       os.Getpid(),
		Port:      actualPort,
		Version:   instance.AppVersion,
		URL:       actualURL,
		Token:     handoffToken,
		StartedAt: time.Now().Format(time.RFC3339),
	})

	var httpSrv *http.Server
	cleanup := func() {
		winapi.StopTray()
		instance.RemoveLock(appDir, actualPort, handoffToken)
		clust.Stop()
		vault.StopAutoRejoinLoop()
		vault.CancelWave()
		vault.Lock()
		bridge.CancelWave()
		tele.Stop()
		holder.Disable()
		engine.Stop()
	}

	onHandoff := func() {
		engine.Log("info", "Menerima permintaan handoff versi baru — menyerahkan port secara halus (Roblox tetap hidup).")
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if httpSrv != nil {
			_ = httpSrv.Shutdown(ctx)
		}
		cleanup()
		os.Exit(0)
	}

	srv := server.New(appDir, actualURL, handoffToken, store, engine, holder, vault, tele, bridge, clust, notifier, cleanup, onHandoff)
	httpSrv = &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	// Start native Windows System Tray icon so closing the UI window keeps HLMANAGER alive & reachable!
	if winapi.IsWindows() {
		winapi.StartTray("HLMANAGER v"+instance.AppVersion, winapi.TrayCallbacks{
			OnOpen: func() { winapi.OpenDesktopApp(actualURL) },
			OnTrimRAM: func() {
				engine.TrimAllRAM()
			},
			OnToggleGhost: func() {
				snap := engine.Snapshot()
				engine.SetGhostMode(!snap.GhostModeActive)
			},
			OnLockVault: func() {
				vault.Lock()
				engine.Log("info", "Brankas dikunci melalui System Tray.")
			},
			OnQuit: func() {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = httpSrv.Shutdown(ctx)
				cleanup()
				os.Exit(0)
			},
		})
	}

	fmt.Printf("HLMANAGER v%s berjalan di %s (bind=%s:%d)\n", instance.AppVersion, actualURL, bindHost, actualPort)
	if !*noOpen && winapi.IsWindows() {
		go func() {
			time.Sleep(350 * time.Millisecond)
			winapi.OpenDesktopApp(actualURL)
		}()
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(ctx)
		cleanup()
		os.Exit(0)
	}()

	if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
		cleanup()
		log.Fatalf("HTTP server berhenti: %v", err)
	}
}
