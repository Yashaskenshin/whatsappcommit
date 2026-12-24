package store

import (
	"path/filepath"
	"testing"
	"time"
)

func openTest(t *testing.T, path string) *DB {
	t.Helper()
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestSecretsSurvivePasscodeAndStayHiddenWhileLocked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "commit.db")
	db := openTest(t, path)
	db.SetAPIKey("sk-test")
	db.SetAlertsAPIToken("tok")
	if err := db.SetPasscode("123456"); err != nil {
		t.Fatal(err)
	}
	if db.GetAPIKey() != "sk-test" || db.GetAlertsAPIToken() != "tok" {
		t.Fatalf("after passcode: key=%q token=%q", db.GetAPIKey(), db.GetAlertsAPIToken())
	}

	db = openTest(t, path) // restart
	if k, tok := db.GetAPIKey(), db.GetAlertsAPIToken(); k != "" || tok != "" {
		t.Fatalf("locked db returned key=%q token=%q", k, tok)
	}
	if !db.HasAPIKey() {
		t.Fatal("HasAPIKey must be true while locked, or WhatsApp won't reconnect at startup")
	}
	if !db.CheckPasscode("123456") || db.GetAPIKey() != "sk-test" || db.GetAlertsAPIToken() != "tok" {
		t.Fatal("secrets unreadable after unlock")
	}
}

func TestCountsMatchTheirTabs(t *testing.T) {
	db := openTest(t, filepath.Join(t.TempDir(), "commit.db"))
	old := time.Now().AddDate(0, 0, -10)
	db.SaveCommitment(&Commitment{ChatJID: "a@s.whatsapp.net", PersonName: "Asha", Title: "Send deck", Direction: "you_owe", Status: "open"})
	db.SaveInboxCommitment(&Commitment{Title: "Milk", PersonName: "Me", Direction: "you_owe"})
	for _, project := range []string{"p1", "p2"} {
		db.SaveCommitment(&Commitment{ID: project, ChatJID: "telegram-alerts", PersonName: project, Title: "Down",
			Direction: "you_owe", Status: "open", Source: "telegram", CreatedAt: old})
	}
	s, err := db.GetCommitmentStats()
	if err != nil {
		t.Fatal(err)
	}
	if s.Open != 1 || s.YouOwe != 1 || s.Inbox != 1 || s.UBCares != 2 {
		t.Fatalf("stats = %+v", s)
	}
	alerts, _ := db.GetTelegramAlerts("open")
	if g := GroupCommitments(alerts); len(g) != 2 {
		t.Fatalf("alerts grouped into %d, want one per project", len(g))
	}
	today, _ := db.GetActOnToday(5)
	for _, c := range today {
		if c.Source == "telegram" {
			t.Fatal("old alerts must not crowd out Today")
		}
	}
}

func TestInboxMessageCapturedAfterDone(t *testing.T) {
	db := openTest(t, filepath.Join(t.TempDir(), "commit.db"))
	sent := time.Now().Add(-time.Hour)
	c := &Commitment{Title: "Milk", PersonName: "Me", Direction: "you_owe", CreatedAt: sent}
	db.SaveInboxCommitment(c)
	db.UpdateCommitmentStatus(c.ID, "resolved")
	if !db.InboxMessageCaptured("Milk", sent) {
		t.Fatal("a finished item would be recreated on restart")
	}
	if db.InboxMessageCaptured("Milk", sent.Add(time.Minute)) {
		t.Fatal("a new message with the same text must still be captured")
	}
}
