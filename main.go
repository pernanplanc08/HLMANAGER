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
	"syscall"
	"time"

	"roscale64/internal/accounts"
	"roscale64/internal/config"
	"roscale64/internal/mutex"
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

	engine := optimizer.NewEngine(store)
	holder := mutex.NewHolder()
	tele := telemetry.NewManager(store)
	vault := accounts.NewVault(appDir, store, engine, holder)
	vault.SetPortable(isPortable)
	vault.SetTelemetry(tele)
	bridge := rambridge.NewBridge(store, engine)

	// Always acquire Multi-Instance Mutex at startup before any Roblox process runs!
	if st, err := holder.Enable(); err != nil {
		engine.Log("warn", "Mutex startup gagal: %v", err)
	} else {
		engine.Log("info", "Multi-Instance Mutex aktif saat startup (EventOwned=%v, Conflict=%v).", st.EventOwned, st.Conflict)
	}
	engine.StartBackgroundLoop()
	vault.StartAutoRejoinLoop()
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
	engine.Log("info", "HLMANAGER (RoScale64) v2.6 aktif (Mode=%s, Dir=%s, Admin=%v, CPU Threads=%d, Hybrid=%v).",
		modeLabel, appDir, winapi.IsAdmin(), engine.Snapshot().CpuTopology.TotalLogical, engine.Snapshot().CpuTopology.IsHybrid)

	cleanup := func() {
		vault.StopAutoRejoinLoop()
		vault.CancelWave()
		vault.Lock()
		bridge.CancelWave()
		tele.Stop()
		holder.Disable()
		engine.Stop()
	}

	// Bind localhost only (never expose to LAN)
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		// Fallback to any free localhost port if default is busy
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			log.Fatalf("Gagal membuka port lokal: %v", err)
		}
	}
	actualURL := fmt.Sprintf("http://%s", ln.Addr().String())

	srv := server.New(appDir, store, engine, holder, vault, tele, bridge, cleanup)
	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	fmt.Printf("RoScale64 berjalan di %s\n", actualURL)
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
