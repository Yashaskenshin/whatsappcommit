package whatsapp

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/msfoundry/commit/store"
	"go.mau.fi/whatsmeow"
	waStore "go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
)

// Messages to other people can start with "r " or "a " too. They must not become
// inbox items, because capturing a recent one also replies into that chat.
func TestInboxBackfillIgnoresOtherChats(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "commit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	own := types.NewJID("919000000001", types.DefaultUserServer)
	lid := types.NewJID("555", types.HiddenUserServer)
	c := &Client{db: db, wa: &whatsmeow.Client{Store: &waStore.Device{ID: &own, LID: lid}}}

	sent := time.Now().Add(-time.Hour)
	for id, m := range map[string][2]string{
		"1": {"919000000002@s.whatsapp.net", "r u coming today"},
		"2": {"777@lid", "a quick question"},
		"3": {"1203@g.us", "todo: group thing"},
		"4": {own.String(), "todo: buy milk"},
		"5": {lid.String(), "note: idea"},
	} {
		if err := db.SaveMessage(&store.Message{ID: id, ChatJID: m[0], Content: m[1], Timestamp: sent, IsFromMe: true}); err != nil {
			t.Fatal(err)
		}
	}
	c.backfillInboxCapture(t.Context())

	items, _ := db.GetInboxCommitments("open")
	got := map[string]bool{}
	for _, it := range items {
		got[it.Title] = true
	}
	if len(items) != 2 || !got["buy milk"] || !got["idea"] {
		t.Fatalf("captured %v, want only the two notes to self", got)
	}
}
