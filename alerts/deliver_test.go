package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/msfoundry/commit/store"
)

type fakeWhatsApp struct {
	sent    []string
	failing bool
	offline bool
}

func (f *fakeWhatsApp) IsConnected() bool { return !f.offline }
func (f *fakeWhatsApp) SendToSelf(_ context.Context, text string) error {
	if f.failing {
		return errors.New("send failed")
	}
	f.sent = append(f.sent, text)
	return nil
}

// fakeRailway implements the pending/ack contract from context.md.
type fakeRailway struct {
	mu      sync.Mutex
	pending []Alert
	failAck bool
}

func (f *fakeRailway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer secret" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch r.URL.Path {
	case "/api/alerts/pending":
		var limit int
		fmt.Sscan(r.URL.Query().Get("limit"), &limit)
		json.NewEncoder(w).Encode(map[string]any{"alerts": f.pending[:min(limit, len(f.pending))]})
	case "/api/alerts/ack":
		if f.failAck {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		var body struct{ IDs []string }
		json.NewDecoder(r.Body).Decode(&body)
		acked := map[string]bool{}
		for _, id := range body.IDs {
			acked[id] = true
		}
		var left []Alert
		for _, a := range f.pending {
			if !acked[a.ID] {
				left = append(left, a)
			}
		}
		f.pending = left
		json.NewEncoder(w).Encode(map[string]any{"acked": len(body.IDs)})
	}
}

func setup(t *testing.T, n int) (*Poller, *fakeWhatsApp, *fakeRailway, *store.DB) {
	t.Helper()
	for _, v := range []string{"COMMIT_ALERTS_URL", "RAILWAY_ALERTS_URL", "COMMIT_ALERTS_TOKEN", "RAILWAY_ALERTS_TOKEN"} {
		t.Setenv(v, "")
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "commit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	rw := &fakeRailway{}
	for i := range n {
		rw.pending = append(rw.pending, Alert{
			ID: fmt.Sprintf("id-%03d", i), Project: "ubcares", Severity: "warning",
			Title: fmt.Sprintf("Alert %d", i), CreatedAt: "2026-07-13T07:30:00Z",
		})
	}
	srv := httptest.NewServer(rw)
	t.Cleanup(srv.Close)
	db.SetAlertsAPIURL(srv.URL)
	db.SetAlertsAPIToken("secret")
	wa := &fakeWhatsApp{}
	return NewPoller(db, wa), wa, rw, db
}

func saved(t *testing.T, db *store.DB) []*store.Commitment {
	t.Helper()
	items, err := db.GetTelegramAlerts("open")
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func TestPollDeliversSavesAndAcks(t *testing.T) {
	p, wa, rw, db := setup(t, 3)
	n, err := p.PollOnce(t.Context())
	if err != nil || n != 3 || len(wa.sent) != 3 || len(rw.pending) != 0 {
		t.Fatalf("n=%d err=%v sent=%d pending=%d", n, err, len(wa.sent), len(rw.pending))
	}
	items := saved(t, db)
	if len(items) != 3 {
		t.Fatalf("saved %d", len(items))
	}
	if want := time.Date(2026, 7, 13, 7, 30, 0, 0, time.UTC); !items[0].CreatedAt.Equal(want) {
		t.Fatalf("created_at = %v, want the alert's own time %v", items[0].CreatedAt, want)
	}
}

func TestFailedSendIsNotAckedAndIsRetried(t *testing.T) {
	p, wa, rw, db := setup(t, 2)
	wa.failing = true
	if n, err := p.PollOnce(t.Context()); err == nil || n != 0 {
		t.Fatalf("n=%d err=%v, want an error", n, err)
	}
	if len(rw.pending) != 2 || len(saved(t, db)) != 0 {
		t.Fatal("alert was dropped although WhatsApp never got it")
	}
	wa.failing = false
	if n, err := p.PollOnce(t.Context()); err != nil || n != 2 || len(wa.sent) != 2 {
		t.Fatalf("retry: n=%d err=%v sent=%d", n, err, len(wa.sent))
	}
}

func TestLostAckDoesNotResend(t *testing.T) {
	p, wa, rw, _ := setup(t, 1)
	rw.failAck = true
	if _, err := p.PollOnce(t.Context()); err == nil {
		t.Fatal("want ack error")
	}
	rw.failAck = false
	if n, err := p.PollOnce(t.Context()); err != nil || n != 0 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if len(wa.sent) != 1 || len(rw.pending) != 0 {
		t.Fatalf("sent=%d pending=%d", len(wa.sent), len(rw.pending))
	}
}

func TestPullAllDrainsEveryPageWithoutABurst(t *testing.T) {
	p, wa, rw, db := setup(t, 120)
	n, err := p.PollAllPending(t.Context())
	if err != nil || n != 120 || len(rw.pending) != 0 || len(saved(t, db)) != 120 {
		t.Fatalf("n=%d err=%v pending=%d saved=%d", n, err, len(rw.pending), len(saved(t, db)))
	}
	if len(wa.sent) != 3 || !strings.Contains(wa.sent[0], "50 new alerts") {
		t.Fatalf("got %d messages, want 3 summaries", len(wa.sent))
	}
}

func TestIdleReasonsAreReported(t *testing.T) {
	p, wa, _, db := setup(t, 1)
	wa.offline = true
	if _, err := p.PollOnce(t.Context()); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("err = %v", err)
	}
	db.SetAlertsAPIToken("")
	if _, err := p.PollOnce(t.Context()); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("err = %v", err)
	}
	db.SetAlertsAPIEnabled(false)
	if _, err := p.PollOnce(t.Context()); !errors.Is(err, ErrDisabled) {
		t.Fatalf("err = %v", err)
	}
}
