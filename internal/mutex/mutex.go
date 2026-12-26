package mutex

import (
	"fmt"
	"sync"

	"roscale64/internal/winapi"
)

const (
	EventName = "ROBLOX_singletonEvent"
	MutexName = "ROBLOX_singletonMutex"
)

type Status struct {
	Active         bool   `json:"active"`
	EventHeld      bool   `json:"eventHeld"`
	EventOwned     bool   `json:"eventOwned"`
	LegacyHeld     bool   `json:"legacyHeld"`
	LegacyOwned    bool   `json:"legacyOwned"`
	Conflict       bool   `json:"conflict"`
	ConflictReason string `json:"conflictReason,omitempty"`
}

type Holder struct {
	mu           sync.Mutex
	eventHandle  uintptr
	eventOwned   bool
	legacyHandle uintptr
	legacyOwned  bool
	conflict     bool
	conflictMsg  string
}

func NewHolder() *Holder {
	return &Holder{}
}

func (h *Holder) Enable() (Status, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.eventHandle != 0 || h.legacyHandle != 0 {
		return h.statusLocked(), nil
	}

	evH, evExists, err := winapi.CreateSingletonEvent(EventName)
	if err != nil {
		h.conflict = true
		h.conflictMsg = fmt.Sprintf("Objek %s sedang dipakai proses Roblox yang sudah terbuka (%v). Klik 'Close All' dulu lalu klik badge Mutex untuk mengaktifkan ulang.", EventName, err)
		return h.statusLocked(), fmt.Errorf("%s", h.conflictMsg)
	}
	h.eventHandle = evH
	h.eventOwned = !evExists

	muH, muExists, muErr := winapi.CreateSingletonMutex(MutexName)
	if muErr == nil {
		h.legacyHandle = muH
		h.legacyOwned = !muExists
	}

	h.conflict = evExists || muExists
	if h.conflict {
		h.conflictMsg = "Objek singleton sudah dipegang launcher/Roblox lain. Jika multi-client gagal, klik Close All lalu klik ulang Mutex."
	} else {
		h.conflictMsg = ""
	}
	return h.statusLocked(), nil
}

func (h *Holder) Disable() Status {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.eventHandle != 0 {
		winapi.ReleaseAndCloseMutex(h.eventHandle)
		h.eventHandle = 0
		h.eventOwned = false
	}
	if h.legacyHandle != 0 {
		winapi.ReleaseAndCloseMutex(h.legacyHandle)
		h.legacyHandle = 0
		h.legacyOwned = false
	}
	h.conflict = false
	h.conflictMsg = ""
	return h.statusLocked()
}

func (h *Holder) Status() Status {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.statusLocked()
}

func (h *Holder) statusLocked() Status {
	return Status{
		Active:         h.eventHandle != 0 || h.legacyHandle != 0,
		EventHeld:      h.eventHandle != 0,
		EventOwned:     h.eventOwned,
		LegacyHeld:     h.legacyHandle != 0,
		LegacyOwned:    h.legacyOwned,
		Conflict:       h.conflict,
		ConflictReason: h.conflictMsg,
	}
}
