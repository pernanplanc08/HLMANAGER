package accounts

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// GroupRecord defines a user-created account group with color and optional default game target.
type GroupRecord struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Color          string `json:"color"`
	DefaultPlaceID string `json:"defaultPlaceId,omitempty"`
	DefaultJobID   string `json:"defaultJobId,omitempty"`
}

// GroupSummary enriches a GroupRecord with live counts for UI pills & group headers.
type GroupSummary struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Color          string `json:"color"`
	DefaultPlaceID string `json:"defaultPlaceId,omitempty"`
	DefaultJobID   string `json:"defaultJobId,omitempty"`
	Total          int    `json:"total"`
	Running        int    `json:"running"`
	Active         int    `json:"active"`
	Warning        int    `json:"warning"`
	Dead           int    `json:"dead"`
}

var defaultGroupColors = []string{
	"#38bdf8", // cyan
	"#4ade80", // green
	"#c084fc", // purple
	"#fbbf24", // amber
	"#f472b6", // pink
	"#818cf8", // indigo
	"#fb923c", // orange
	"#2dd4bf", // teal
}

func (v *Vault) loadGroups() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	b, err := os.ReadFile(v.groupsPath)
	if err != nil {
		return err
	}
	var loaded []GroupRecord
	if err := json.Unmarshal(b, &loaded); err != nil {
		return err
	}
	v.groups = loaded
	return nil
}

func (v *Vault) saveGroupsLocked() error {
	if v.groupsPath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(v.groupsPath), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v.groups, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(v.groupsPath, b, 0o644)
}

func (v *Vault) ensureGroupExistsLocked(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	for _, g := range v.groups {
		if strings.EqualFold(g.Name, name) {
			return
		}
	}
	color := defaultGroupColors[len(v.groups)%len(defaultGroupColors)]
	v.groups = append(v.groups, GroupRecord{
		ID:    newID(),
		Name:  name,
		Color: color,
	})
	_ = v.saveGroupsLocked()
}

// CreateOrUpdateGroup creates a new group or updates an existing one by ID (renaming also migrates accounts).
func (v *Vault) CreateOrUpdateGroup(id, name, color, placeID, jobID string) (GroupRecord, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return GroupRecord{}, fmt.Errorf("nama grup tidak boleh kosong")
	}
	color = strings.TrimSpace(color)
	if color == "" {
		color = defaultGroupColors[0]
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	// Update existing by ID
	if id != "" {
		for i := range v.groups {
			if v.groups[i].ID == id {
				// Prevent duplicate name with a different group
				for j, other := range v.groups {
					if j != i && strings.EqualFold(other.Name, name) {
						return GroupRecord{}, fmt.Errorf("grup dengan nama %q sudah ada", name)
					}
				}
				oldName := v.groups[i].Name
				v.groups[i].Name = name
				v.groups[i].Color = color
				v.groups[i].DefaultPlaceID = strings.TrimSpace(placeID)
				v.groups[i].DefaultJobID = strings.TrimSpace(jobID)
				if !strings.EqualFold(oldName, name) || oldName != name {
					for k := range v.records {
						if strings.EqualFold(v.records[k].Group, oldName) {
							v.records[k].Group = name
						}
					}
					_ = v.saveLocked()
				}
				_ = v.saveGroupsLocked()
				v.engine.Log("info", "Grup %q diperbarui.", name)
				return v.groups[i], nil
			}
		}
		return GroupRecord{}, fmt.Errorf("grup tidak ditemukan")
	}

	// Create new
	for _, g := range v.groups {
		if strings.EqualFold(g.Name, name) {
			return GroupRecord{}, fmt.Errorf("grup %q sudah ada", name)
		}
	}
	rec := GroupRecord{
		ID:             newID(),
		Name:           name,
		Color:          color,
		DefaultPlaceID: strings.TrimSpace(placeID),
		DefaultJobID:   strings.TrimSpace(jobID),
	}
	v.groups = append(v.groups, rec)
	_ = v.saveGroupsLocked()
	v.engine.Log("info", "Grup baru %q dibuat.", name)
	return rec, nil
}

// DeleteGroup removes the group definition and moves its member accounts back to Ungrouped (never deletes accounts).
func (v *Vault) DeleteGroup(id string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	idx := -1
	var removedName string
	for i, g := range v.groups {
		if g.ID == id {
			idx = i
			removedName = g.Name
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("grup tidak ditemukan")
	}
	v.groups = append(v.groups[:idx], v.groups[idx+1:]...)
	for i := range v.records {
		if strings.EqualFold(v.records[i].Group, removedName) {
			v.records[i].Group = ""
		}
	}
	_ = v.saveLocked()
	_ = v.saveGroupsLocked()
	v.engine.Log("warn", "Grup %q dihapus (akun di dalamnya dipindahkan ke Tanpa Grup).", removedName)
	return nil
}

// AssignAccountsGroup moves the selected account IDs into targetGroup (empty string = Ungrouped).
func (v *Vault) AssignAccountsGroup(ids []string, targetGroup string) int {
	if len(ids) == 0 {
		return 0
	}
	targetGroup = strings.TrimSpace(targetGroup)
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	// Canonicalize group name case if it already exists
	if targetGroup != "" {
		matched := false
		for _, g := range v.groups {
			if strings.EqualFold(g.Name, targetGroup) {
				targetGroup = g.Name
				matched = true
				break
			}
		}
		if !matched {
			v.ensureGroupExistsLocked(targetGroup)
		}
	}

	updated := 0
	for i := range v.records {
		if want[v.records[i].ID] {
			v.records[i].Group = targetGroup
			updated++
		}
	}
	if updated > 0 {
		_ = v.saveLocked()
		lbl := targetGroup
		if lbl == "" {
			lbl = "Tanpa Grup"
		}
		v.engine.Log("info", "%d akun dipindahkan ke grup %q.", updated, lbl)
	}
	return updated
}

// ComputeGroupSummaries aggregates live account counts per group for UI pills and headers.
func (v *Vault) ComputeGroupSummaries(views []AccountView) []GroupSummary {
	v.mu.Lock()
	groupsCopy := append([]GroupRecord(nil), v.groups...)
	v.mu.Unlock()

	byName := make(map[string]*GroupSummary, len(groupsCopy))
	out := make([]GroupSummary, 0, len(groupsCopy)+1)
	for _, g := range groupsCopy {
		out = append(out, GroupSummary{
			ID:             g.ID,
			Name:           g.Name,
			Color:          g.Color,
			DefaultPlaceID: g.DefaultPlaceID,
			DefaultJobID:   g.DefaultJobID,
		})
	}
	for i := range out {
		byName[strings.ToLower(out[i].Name)] = &out[i]
	}

	var extra []*GroupSummary
	for _, av := range views {
		gName := strings.TrimSpace(av.Group)
		if gName == "" {
			continue
		}
		key := strings.ToLower(gName)
		gs := byName[key]
		if gs == nil {
			gs = &GroupSummary{
				ID:    "auto-" + key,
				Name:  gName,
				Color: defaultGroupColors[(len(out)+len(extra))%len(defaultGroupColors)],
			}
			byName[key] = gs
			extra = append(extra, gs)
		}
		gs.Total++
		switch av.Status {
		case "running", "sleep":
			gs.Running++
		case "active":
			gs.Active++
		case "warning":
			gs.Warning++
		case "dead":
			gs.Dead++
		}
	}
	for _, ex := range extra {
		out = append(out, *ex)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}
