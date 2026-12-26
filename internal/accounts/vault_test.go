package accounts

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roscale64/internal/config"
	"roscale64/internal/mutex"
	"roscale64/internal/optimizer"
)

func TestNormalizeCookie(t *testing.T) {
	sample := "_|WARNING:-DO-NOT-SHARE-THIS.--Sharing-this-will-allow-someone-to-log-in-as-you-and-to-steal-your-ROBUX-and-items.|_ABCDEF1234567890"
	c, u := NormalizeCookie("myuser:mypass:" + sample)
	if c != sample || u != "myuser" {
		t.Fatalf("got cookie=%q user=%q", c, u)
	}
	c2, _ := NormalizeCookie(".ROBLOSECURITY=" + sample + "; path=/")
	if c2 != sample {
		t.Fatalf("got cookie2=%q", c2)
	}
}

func TestVaultImportCheckAndAuthTicket(t *testing.T) {
	tmp := t.TempDir()
	store := config.NewStore(tmp)
	engine := optimizer.NewEngine(store)
	holder := mutex.NewHolder()
	vault := NewVault(tmp, store, engine, holder)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/auth":
			if strings.Contains(r.Header.Get("Cookie"), "VALIDTOKEN") {
				w.WriteHeader(200)
				_, _ = w.Write([]byte(`{"id":999111,"name":"hardlinegame14837","displayName":"Hardline"}`))
			} else {
				w.WriteHeader(401)
			}
		case "/ticket":
			if r.Header.Get("x-csrf-token") == "" {
				w.Header().Set("x-csrf-token", "csrf-123")
				w.WriteHeader(403)
				return
			}
			w.Header().Set("rbx-authentication-ticket", "TICKET-XYZ-999")
			w.WriteHeader(200)
		}
	}))
	defer ts.Close()

	vault.authCheckURL = ts.URL + "/auth"
	vault.authTicketURL = ts.URL + "/ticket"

	c1 := "_|WARNING:-DO-NOT-SHARE-THIS.--VALIDTOKEN_012345678901234567890123456789"
	c2 := "_|WARNING:-DO-NOT-SHARE-THIS.--DEADTOKEN_012345678901234567890123456789"
	res := vault.ImportCookies(c1+"\n"+c2, "Main account", "Team Alpha", false)
	if res.Added != 2 {
		t.Fatalf("expected 2 added, got %+v", res)
	}

	views, _ := vault.ListWithLiveState()
	for _, av := range views {
		_, _ = vault.CheckAccount(av.ID)
	}
	views, counts := vault.ListWithLiveState()
	if counts.Active != 1 || counts.Dead != 1 {
		t.Fatalf("expected 1 active & 1 dead, got %+v (views=%+v)", counts, views)
	}

	// Verify group CRUD, rename migration, bulk assign, and delete
	summaries := vault.ComputeGroupSummaries(views)
	if len(summaries) != 1 || summaries[0].Name != "Team Alpha" || summaries[0].Total != 2 {
		t.Fatalf("unexpected group summaries: %+v", summaries)
	}
	renamed, err := vault.CreateOrUpdateGroup(summaries[0].ID, "Main Farm", "#4ade80", "2753915549", "")
	if err != nil || renamed.Name != "Main Farm" {
		t.Fatalf("rename group failed: %+v err=%v", renamed, err)
	}
	views, _ = vault.ListWithLiveState()
	if views[0].Group != "Main Farm" {
		t.Fatalf("expected migrated group Main Farm, got %q", views[0].Group)
	}
	moved := vault.AssignAccountsGroup([]string{views[0].ID}, "Team B")
	if moved != 1 {
		t.Fatalf("expected 1 moved, got %d", moved)
	}
	if err := vault.DeleteGroup(renamed.ID); err != nil {
		t.Fatalf("delete group failed: %v", err)
	}

	ticket, err := vault.GetAuthTicket(c1)
	if err != nil || ticket != "TICKET-XYZ-999" {
		t.Fatalf("unexpected ticket=%q err=%v", ticket, err)
	}

	uri, err := BuildRobloxPlayerURI(ticket, "2753915549", "job-abc", "")
	if err != nil || !strings.Contains(uri, "gameinfo:TICKET-XYZ-999") || !strings.Contains(uri, "RequestGameJob") {
		t.Fatalf("unexpected launch URI: %s (err=%v)", uri, err)
	}
}
