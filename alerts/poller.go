package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

const (
	pageSize = 50
	maxPages = 20
	// Above this many new alerts in one page, send a single summary message:
	// WhatsApp treats bursts of messages as spam.
	maxIndividual = 10
)

var (
	ErrDisabled      = errors.New("alerts are disabled")
	ErrNotConfigured = errors.New("alerts API token is not set")
	ErrNotConnected  = errors.New("WhatsApp is not connected")
)

// Notifier delivers a message to the user's own WhatsApp chat.
type Notifier interface {
	SendToSelf(ctx context.Context, text string) error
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
	db      *store.DB
	notify  Notifier
	client  *http.Client
	runOnce sync.Once

	pollMu sync.Mutex      // one poll at a time
	sent   map[string]bool // on WhatsApp but not saved yet; guarded by pollMu

	mu       sync.Mutex // guards the status fields only, never held during I/O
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
		sent:   map[string]bool{},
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
	return p.BaseURL() != "" && p.HasToken()
}

// BaseURL is the URL in use. Environment variables win over the saved setting.
func (p *Poller) BaseURL() string {
	if u := strings.TrimRight(strings.TrimSpace(envURL()), "/"); u != "" {
		return u
	}
	return p.db.GetAlertsAPIURL()
}

func (p *Poller) HasToken() bool { return p.token() != "" }

func (p *Poller) token() string {
	if t := envToken(); t != "" {
		return t
	}
	return p.db.GetAlertsAPIToken()
}

func envURL() string   { return firstEnv("COMMIT_ALERTS_URL", "RAILWAY_ALERTS_URL") }
func envToken() string { return firstEnv("COMMIT_ALERTS_TOKEN", "RAILWAY_ALERTS_TOKEN") }

// EnvOverride reports whether environment variables override the saved settings.
func EnvOverride() bool { return envURL() != "" || envToken() != "" }

func firstEnv(names ...string) string {
	for _, n := range names {
		if v := strings.TrimSpace(os.Getenv(n)); v != "" {
			return v
		}
	}
	return ""
}

func (p *Poller) Run(ctx context.Context) {
	p.runOnce.Do(func() {
		go p.run(ctx)
	})
}

func (p *Poller) run(ctx context.Context) {
	for {
		interval := time.Duration(p.db.GetAlertsPollSeconds()) * time.Second
		if _, err := p.PollOnce(ctx); err != nil && !isIdle(err) {
			log.Printf("alerts: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// isIdle reports errors that just mean there is nothing to poll with yet.
func isIdle(err error) bool {
	return errors.Is(err, ErrDisabled) || errors.Is(err, ErrNotConfigured) || errors.Is(err, ErrNotConnected)
}

// PollOnce handles one page of pending alerts and returns how many were new.
func (p *Poller) PollOnce(ctx context.Context) (int, error) {
	_, delivered, err := p.pollPage(ctx)
	return delivered, err
}

// PollAllPending drains the Railway pending queue, up to maxPages pages.
func (p *Poller) PollAllPending(ctx context.Context) (int, error) {
	total := 0
	for i := 0; i < maxPages; i++ {
		fetched, delivered, err := p.pollPage(ctx)
		total += delivered
		if err != nil {
			return total, err
		}
		if fetched < pageSize {
			break
		}
	}
	return total, nil
}

func (p *Poller) pollPage(ctx context.Context) (fetched, delivered int, err error) {
	switch {
	case !p.db.AlertsAPIEnabled():
		return 0, 0, ErrDisabled
	case !p.configured():
		return 0, 0, ErrNotConfigured
	case !p.notify.IsConnected():
		return 0, 0, ErrNotConnected
	}

	p.pollMu.Lock()
	defer p.pollMu.Unlock()

	defer func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.lastPoll = time.Now()
		p.lastN = fetched
		if err != nil {
			p.lastErr = err.Error()
			return
		}
		p.lastErr = ""
		p.lastOK = p.lastPoll
	}()

	alerts, err := p.fetchPending(ctx)
	if err != nil {
		return 0, 0, err
	}
	ackIDs, delivered, err := p.deliver(ctx, alerts)
	// Ack what did get through even if a later alert failed.
	if len(ackIDs) > 0 {
		if ackErr := p.ack(ctx, ackIDs); ackErr != nil && err == nil {
			err = ackErr
		}
	}
	return len(alerts), delivered, err
}

// deliver sends each new alert to WhatsApp and then files it in the dashboard.
// Only alerts that did both are returned for acking; the rest stay pending on
// Railway and are retried on the next poll.
func (p *Poller) deliver(ctx context.Context, alerts []Alert) (ackIDs []string, delivered int, err error) {
	var fresh []Alert
	inPage := map[string]bool{}
	for _, a := range alerts {
		switch {
		case a.ID == "" || inPage[a.ID]:
		case p.db.HasCommitment(a.ID):
			ackIDs = append(ackIDs, a.ID) // an earlier ack was lost
		default:
			fresh = append(fresh, a)
		}
		inPage[a.ID] = true
	}

	var unsent []Alert
	for _, a := range fresh {
		if !p.sent[a.ID] {
			unsent = append(unsent, a)
		}
	}
	if len(unsent) > maxIndividual {
		if err := p.notify.SendToSelf(ctx, FormatDigest(unsent)); err != nil {
			return ackIDs, 0, fmt.Errorf("send to WhatsApp: %w", err)
		}
		for _, a := range unsent {
			p.sent[a.ID] = true
		}
	}

	for _, a := range fresh {
		if !p.sent[a.ID] {
			if sendErr := p.notify.SendToSelf(ctx, FormatWhatsApp(a)); sendErr != nil {
				return ackIDs, delivered, fmt.Errorf("send to WhatsApp: %w", sendErr)
			}
			p.sent[a.ID] = true
		}
		if saveErr := saveTelegramAlert(p.db, a); saveErr != nil {
			err = fmt.Errorf("save alert %s: %w", a.ID, saveErr)
			continue
		}
		delete(p.sent, a.ID)
		ackIDs = append(ackIDs, a.ID)
		delivered++
	}
	return ackIDs, delivered, err
}

func (p *Poller) fetchPending(ctx context.Context) ([]Alert, error) {
	url := fmt.Sprintf("%s/api/alerts/pending?limit=%d", p.BaseURL(), pageSize)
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

	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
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
	url := p.BaseURL() + "/api/alerts/ack"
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

// FormatDigest lists many alerts in one message; the dashboard has the full text.
func FormatDigest(alerts []Alert) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "🔔 %d new alerts (full text in the UB Cares tab):", len(alerts))
	for _, a := range alerts {
		title := []rune(strings.Join(strings.Fields(a.Title), " "))
		if len(title) > 100 {
			title = append(title[:100], '…')
		}
		project := strings.TrimSpace(a.Project)
		if project == "" {
			project = "alert"
		}
		fmt.Fprintf(&sb, "\n%s %s: %s", severityIcon(a.Severity), project, string(title))
	}
	return sb.String()
}

// parseCreatedAt accepts ISO 8601, treating a missing zone as UTC. Zero if unparseable.
func parseCreatedAt(s string) time.Time {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, strings.TrimSpace(s)); err == nil {
			return t
		}
	}
	return time.Time{}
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
	createdAt := parseCreatedAt(a.CreatedAt) // zero falls back to now
	sourceTime := ""
	if !createdAt.IsZero() {
		sourceTime = createdAt.Local().Format("Jan 2, 3:04 PM")
	}
	return db.SaveCommitment(&store.Commitment{
		ID:         a.ID,
		ChatJID:    "telegram-alerts",
		ChatName:   project,
		PersonName: project,
		Title:      title,
		Context:    text,
		Direction:  "you_owe",
		SourceTime: sourceTime,
		CreatedAt:  createdAt,
		Status:     "open",
		Kind:       kind,
		Source:     "telegram",
		ResolvedBy: "user",
	})
}
