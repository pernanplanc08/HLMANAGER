package optimizer

import (
	"fmt"
	"math"

	"roscale64/internal/winapi"
)

// ArrangeWindows resizes and tiles all active Roblox windows into a clean grid.
// Supported modes: "ultra_micro" (240x150), "micro" (320x200), "mini" (480x300),
// "normal" (800x600), "auto_grid" (fit all windows to screen).
func (e *Engine) ArrangeWindows(mode string) (int, error) {
	clients := e.ListClients()
	var wins []ClientInstance
	for _, c := range clients {
		if c.HWND != 0 {
			wins = append(wins, c)
		}
	}
	if len(wins) == 0 {
		return 0, fmt.Errorf("belum ada jendela Roblox aktif")
	}

	wa := winapi.GetWorkArea()
	workW := wa.Right - wa.Left
	workH := wa.Bottom - wa.Top

	var cellW, cellH int32
	switch mode {
	case "ultra_micro":
		cellW, cellH = 240, 150
	case "micro":
		cellW, cellH = 320, 200
	case "mini":
		cellW, cellH = 480, 300
	case "normal":
		cellW, cellH = 800, 600
	case "auto_grid":
		cols := int32(math.Ceil(math.Sqrt(float64(len(wins)))))
		if cols < 1 {
			cols = 1
		}
		rows := int32(math.Ceil(float64(len(wins)) / float64(cols)))
		if rows < 1 {
			rows = 1
		}
		cellW = workW / cols
		cellH = workH / rows
		if cellW < 220 {
			cellW = 220
		}
		if cellH < 140 {
			cellH = 140
		}
	default:
		cellW, cellH = 320, 200
	}

	cols := workW / cellW
	if cols < 1 {
		cols = 1
	}

	succeeded := 0
	denied := 0
	for i, c := range wins {
		col := int32(i) % cols
		row := int32(i) / cols
		x := wa.Left + col*cellW
		y := wa.Top + row*cellH
		// Wrap vertically if overflow
		if y+cellH > wa.Bottom && workH > cellH {
			y = wa.Top + (y-wa.Top)%(workH-cellH+1)
		}
		if err := winapi.MoveResizeWindow(c.HWND, x, y, cellW, cellH); err != nil {
			if err == winapi.ErrWindowAccessDenied {
				denied++
			}
			continue
		}
		succeeded++
	}

	if succeeded == 0 && denied > 0 {
		e.Log("warn", "Window Grid (%s) ditolak Windows (UIPI/Admin) pada %d jendela — jalankan HLMANAGER dengan Run as Administrator!", mode, denied)
		return 0, winapi.ErrWindowAccessDenied
	}

	e.mu.Lock()
	e.ghostModeActive = false
	e.mu.Unlock()
	if denied > 0 {
		e.Log("warn", "Window Grid (%s: %dx%d) diterapkan ke %d/%d jendela (%d ditolak UIPI — jalankan sebagai Administrator).", mode, cellW, cellH, succeeded, len(wins), denied)
	} else {
		e.Log("info", "Window Grid (%s: %dx%d) diterapkan ke %d jendela Roblox.", mode, cellW, cellH, succeeded)
	}
	return succeeded, nil
}

// SetGhostMode minimizes all Roblox windows so Windows DWM 3D occlusion drops GPU usage to ~0-5%.
func (e *Engine) SetGhostMode(enable bool) int {
	clients := e.ListClients()
	count := 0
	for _, c := range clients {
		if c.HWND == 0 {
			continue
		}
		if enable {
			winapi.ShowWindowCmd(c.HWND, winapi.SWShowMinNoAct)
		} else {
			winapi.ShowWindowCmd(c.HWND, winapi.SWRestore)
		}
		count++
	}
	e.mu.Lock()
	e.ghostModeActive = enable
	e.mu.Unlock()
	if enable {
		e.Log("info", "Ghost / Sleep AFK Mode aktif pada %d jendela (GPU 3D turun drastis).", count)
	} else {
		e.Log("info", "Semua %d jendela Roblox dibangunkan kembali.", count)
	}
	return count
}

func (e *Engine) FocusPID(pid uint32) error {
	for _, c := range e.ListClients() {
		if c.PID == pid && c.HWND != 0 {
			winapi.FocusWindow(c.HWND)
			return nil
		}
	}
	return fmt.Errorf("jendela untuk PID %d tidak ditemukan", pid)
}

func (e *Engine) RenamePIDWindow(pid uint32, title string) error {
	for _, c := range e.ListClients() {
		if c.PID == pid && c.HWND != 0 {
			winapi.SetWindowTitle(c.HWND, title)
			e.Log("info", "Judul jendela PID %d diubah menjadi %q.", pid, title)
			return nil
		}
	}
	return fmt.Errorf("jendela untuk PID %d tidak ditemukan", pid)
}

func (e *Engine) AutoRenameAllWindows() int {
	clients := e.ListClients()
	n := 0
	for i, c := range clients {
		if c.HWND == 0 {
			continue
		}
		winapi.SetWindowTitle(c.HWND, fmt.Sprintf("Roblox #%d [PID %d]", i+1, c.PID))
		n++
	}
	if n > 0 {
		e.Log("info", "Berhasil memberi label otomatis pada %d jendela Roblox.", n)
	}
	return n
}
