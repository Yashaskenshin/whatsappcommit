package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/msfoundry/commit/store"
)

type Notifier interface {
	Notify(text string)
	IsConnected() bool
}

type Alert struct {
	ID        string         `json:"id"`
	Source    string         `json:"source"`
	Project   string         `json:"project"`
	Severity  string         `json:"severity"`
	Title     string         `json:"title"`
	Text      string         `json:"text"`
	CreatedAt string         `json:"created_at"`
	Metadata  map[string]any `json:"metadata"`
}

type pendingResponse struct {
	Alerts []Alert `json:"alerts"`
}

type Poller struct {
	db       *store.DB
	notify   Notifier
	client   *http.Client
	mu       sync.Mutex
	runOnce  sync.Once
	lastPoll time.Time
	lastOK   time.Time
	lastErr  string
	lastN    int
}

func NewPoller(db *store.DB, notify Notifier) *Poller {
	return &Poller{
		db:     db,
		notify: notify,
		client: &http.Client{Timeout: 30 * time.Second},
	}
}

func (p *Poller) Status() map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := map[string]any{
		"enabled":      p.db.AlertsAPIEnabled(),
		"configured":   p.configured(),
		"last_poll":    nil,
		"last_ok":      nil,
		"last_error":   p.lastErr,
		"last_fetched": p.lastN,
	}
	if !p.lastPoll.IsZero() {
		st["last_poll"] = p.lastPoll.Format(time.RFC3339)
	}
	if !p.lastOK.IsZero() {
		st["last_ok"] = p.lastOK.Format(time.RFC3339)
	}
	return st
}

func (p *Poller) configured() bool {
	return p.baseURL() != "" && p.token() != ""
}

func (p *Poller) baseURL() string {
	if u := strings.TrimRight(strings.TrimSpace(os.Getenv("COMMIT_ALERTS_URL")), "/"); u != "" {
		return u
	}
	if u := strings.TrimRight(strings.TrimSpace(os.Getenv("RAILWAY_ALERTS_URL")), "/"); u != "" {
		return u
	}
	return p.db.GetAlertsAPIURL()
}

func (p *Poller) token() string {
	if t := os.Getenv("COMMIT_ALERTS_TOKEN"); t != "" {
		return t
	}
	if t := os.Getenv("RAILWAY_ALERTS_TOKEN"); t != "" {
		return t
	}
	return p.db.GetAlertsAPIToken()
}

func (p *Poller) Run(ctx context.Context) {
	p.runOnce.Do(func() {
		go p.run(ctx)
	})
}

func (p *Poller) run(ctx context.Context) {
	for {
		interval := time.Duration(p.db.GetAlertsPollSeconds()) * time.Second
		p.pollOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

func (p *Poller) PollOnce(ctx context.Context) error {
	return p.pollOnce(ctx)
}

// PollAllPending drains the Railway pending queue (up to maxRounds × 100 alerts).
func (p *Poller) PollAllPending(ctx context.Context, maxRounds int) (delivered int, err error) {
	if maxRounds <= 0 {
		maxRounds = 20
	}
	for round := 0; round < maxRounds; round++ {
		if e := p.pollOnce(ctx); e != nil {
			return delivered, e
		}
		p.mu.Lock()
		n := p.lastN
		p.mu.Unlock()
		if n == 0 {
			break
		}
		delivered += n
		if n < 100 {
			break
		}
	}
	return delivered, nil
}

func (p *Poller) pollOnce(ctx context.Context) error {
	p.mu.Lock()
	p.lastPoll = time.Now()
	p.mu.Unlock()

	if !p.db.AlertsAPIEnabled() || !p.configured() {
		return nil
	}
	if !p.notify.IsConnected() {
		return nil
	}

	alerts, err := p.fetchPending(ctx)
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		p.lastErr = err.Error()
		return err
	}
	p.lastErr = ""
	p.lastOK = time.Now()
	p.lastN = len(alerts)

	if len(alerts) == 0 {
		return nil
	}

	var ackIDs []string
	for _, a := range alerts {
		if a.ID == "" {
			continue
		}
		seen := p.db.HasCommitment(a.ID)
		if !seen {
			if err := saveTelegramAlert(p.db, a); err != nil {
				log.Printf("alerts: save %s: %v", a.ID, err)
				continue
			}
			p.notify.Notify(FormatWhatsApp(a))
		}
		ackIDs = append(ackIDs, a.ID)
	}

	if len(ackIDs) > 0 {
		if err := p.ack(ctx, ackIDs); err != nil {
			p.lastErr = err.Error()
			return err
		}
	}
	return nil
}

func (p *Poller) fetchPending(ctx context.Context) ([]Alert, error) {
	url := p.baseURL() + "/api/alerts/pending?limit=50"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+p.token())
	req.Header.Set("Accept", "application/json")

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, fmt.Errorf("alerts API: unauthorized (check token)")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("alerts API: GET pending returned %d: %s", resp.StatusCode, truncate(string(body), 200))
	}

	var out pendingResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("alerts API: decode pending: %w", err)
	}
	return out.Alerts, nil
}

func (p *Poller) ack(ctx context.Context, ids []string) error {
	payload, err := json.Marshal(map[string]any{"ids": ids})
	if err != nil {
		return err
	}
	url := p.baseURL() + "/api/alerts/ack"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.token())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("alerts API: POST ack returned %d: %s", resp.StatusCode, truncate(string(body), 200))
	}
	return nil
}

func CheckHealth(ctx context.Context, baseURL string) error {
	url := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/api/alerts/health"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("health returned %d: %s", resp.StatusCode, truncate(string(body), 120))
	}
	return nil
}

func FormatWhatsApp(a Alert) string {
	icon := severityIcon(a.Severity)
	project := strings.TrimSpace(a.Project)
	if project == "" {
		project = "alert"
	}
	title := strings.TrimSpace(a.Title)
	line := fmt.Sprintf("%s [%s] %s: %s", icon, strings.ToLower(a.Severity), project, title)
	text := strings.TrimSpace(a.Text)
	if text != "" && text != title {
		return line + "\n" + text
	}
	return line
}

func severityIcon(severity string) string {
	switch strings.ToLower(severity) {
	case "critical":
		return "🚨"
	case "warning":
		return "⚠️"
	default:
		return "🔔"
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func saveTelegramAlert(db *store.DB, a Alert) error {
	if a.ID == "" {
		return fmt.Errorf("alert id required")
	}
	project := strings.TrimSpace(a.Project)
	if project == "" {
		project = "Railway"
	}
	kind := "note"
	switch strings.ToLower(a.Severity) {
	case "critical":
		kind = "ask"
	case "warning":
		kind = "todo"
	}
	title := strings.TrimSpace(a.Title)
	if title == "" {
		title = "Alert"
	}
	text := strings.TrimSpace(a.Text)
	return db.SaveCommitment(&store.Commitment{
		ID:          a.ID,
		ChatJID:     "telegram-alerts",
		ChatName:    project,
		PersonName:  project,
		Title:       title,
		Context:     text,
		Direction:   "you_owe",
		SourceQuote: text,
		Status:      "open",
		Kind:        kind,
		Source:      "telegram",
		ResolvedBy:  "user",
	})
}
