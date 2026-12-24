package whatsapp

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/msfoundry/commit/store"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// Inbox keywords (message yourself). Long and short forms — no AI needed.
//
//	todo: / t: / t   — personal to-do
//	owe:  / o: / o   — you're promising something
//	wait: / w: / w   — waiting on someone
//	ask:  / a: / a   — follow-up to track
//	remind: / r: / r — to-do + reminder (tomorrow, in 20 days, monday…)
//	note: / n: / n   — capture only
//	done: / d: / d   — mark matching item complete
//	tasks / today    — list inbox items

type inboxRule struct {
	prefixes    []string
	kind        string
	direction   string
	setReminder bool
}

var inboxRules = []inboxRule{
	{prefixes: []string{"todo:", "t:"}, kind: "todo", direction: "you_owe"},
	{prefixes: []string{"owe:", "o:"}, kind: "commitment", direction: "you_owe"},
	{prefixes: []string{"wait:", "w:"}, kind: "commitment", direction: "they_owe"},
	{prefixes: []string{"ask:", "a:"}, kind: "ask", direction: "you_owe"},
	{prefixes: []string{"remind:", "r:"}, kind: "todo", direction: "you_owe", setReminder: true},
	{prefixes: []string{"note:", "n:"}, kind: "note", direction: "you_owe"},
}

var remindInSuffix = regexp.MustCompile(`(?i)\s+in\s+(\d+)\s+(day|days|hour|hours|week|weeks)\s*$`)

func (c *Client) tryInboxCapture(ctx context.Context, evt *events.Message) bool {
	if !evt.Info.IsFromMe || !c.isSelfChat(evt) {
		return false
	}
	text := strings.TrimSpace(extractText(evt.Message))
	if text == "" {
		return false
	}
	return c.handleInboxText(ctx, evt.Info.Chat, text, evt.Info.Timestamp, true)
}

func (c *Client) handleInboxText(ctx context.Context, chat types.JID, text string, msgTime time.Time, reply bool) bool {
	lower := strings.ToLower(strings.TrimSpace(text))

	switch lower {
	case "tasks", "inbox":
		if reply {
			_ = c.SendMessage(ctx, chat, c.cmdInboxList())
		}
		return true
	case "today":
		if reply {
			_ = c.SendMessage(ctx, chat, c.cmdToday())
		}
		return true
	}

	for _, p := range []string{"done:", "d:"} {
		if strings.HasPrefix(lower, p) {
			query := strings.TrimSpace(text[len(p):])
			if query == "" {
				return false
			}
			if reply {
				_ = c.SendMessage(ctx, chat, c.cmdDone(query))
			}
			return true
		}
	}
	if len(lower) >= 2 && (lower[1] == ' ') {
		switch lower[0] {
		case 'd':
			query := strings.TrimSpace(text[2:])
			if query != "" && reply {
				_ = c.SendMessage(ctx, chat, c.cmdDone(query))
				return true
			}
		}
	}

	rule, body, ok := matchInboxRule(lower, text)
	if !ok || body == "" {
		return false
	}

	var remindAt *time.Time
	title := body
	if rule.setReminder {
		when, rest := parseRemindWhen(body)
		if !when.IsZero() {
			remindAt = &when
			title = rest
		}
		if title == "" {
			title = body
		}
		if remindAt == nil {
			t := defaultRemindTime()
			remindAt = &t
		}
	}

	if c.db.InboxMessageCaptured(title, msgTime) || c.db.InboxTitleExists(title) {
		return true
	}

	item := &store.Commitment{
		ChatJID:    chat.String(),
		ChatName:   "Inbox",
		PersonName: "Me",
		Title:      title,
		Context:    inboxKindLabel(rule.kind),
		Direction:  rule.direction,
		Kind:       rule.kind,
		Source:     "inbox",
		Status:     "open",
		ReminderAt: remindAt,
	}
	if !msgTime.IsZero() {
		item.CreatedAt = msgTime
	}
	if err := c.db.SaveInboxCommitment(item); err != nil {
		if reply {
			_ = c.SendMessage(ctx, chat, fmt.Sprintf("Could not save: %v", err))
		}
		return true
	}

	if reply {
		resp := fmt.Sprintf("✓ %s: %s", inboxKindLabel(rule.kind), title)
		if remindAt != nil {
			resp += fmt.Sprintf("\n⏰ Reminder: %s", remindAt.Format("Mon 2 Jan, 3:04 PM"))
		}
		_ = c.SendMessage(ctx, chat, resp)
	}
	return true
}

// typesJID removed — use types.JID directly

func matchInboxRule(lower, text string) (inboxRule, string, bool) {
	for _, rule := range inboxRules {
		for _, prefix := range rule.prefixes {
			if strings.HasPrefix(lower, prefix) {
				body := strings.TrimSpace(text[len(prefix):])
				return rule, body, true
			}
			if len(prefix) == 2 && prefix[1] == ':' {
				short := string(prefix[0]) + " "
				if strings.HasPrefix(lower, short) {
					body := strings.TrimSpace(text[2:])
					return rule, body, true
				}
			}
		}
	}
	return inboxRule{}, "", false
}

func inboxKindLabel(kind string) string {
	switch kind {
	case "todo":
		return "To-do"
	case "ask":
		return "Ask"
	case "note":
		return "Note"
	case "commitment":
		return "Owe"
	default:
		return "Saved"
	}
}

func (c *Client) cmdInboxList() string {
	items, err := c.db.GetInboxCommitments("open")
	if err != nil {
		return fmt.Sprintf("Error: %v", err)
	}
	if len(items) == 0 {
		return "Inbox empty. Message yourself:\ntodo: … | r: … | owe: … | wait: …"
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("*%d inbox items:*\n\n", len(items)))
	for i, cm := range items {
		if i >= 15 {
			sb.WriteString(fmt.Sprintf("\n...and %d more", len(items)-15))
			break
		}
		tag := inboxKindLabel(cm.Kind)
		arrow := "→"
		if cm.Direction == "they_owe" {
			arrow = "←"
		}
		line := fmt.Sprintf("%s [%s] %s", arrow, tag, cm.Title)
		if cm.ReminderAt != nil {
			line += fmt.Sprintf(" (⏰ %s)", cm.ReminderAt.Format("2 Jan"))
		}
		sb.WriteString(line + "\n")
	}
	return sb.String()
}

func (c *Client) cmdToday() string {
	items, err := c.db.GetTodayCommitments()
	if err != nil {
		return fmt.Sprintf("Error: %v", err)
	}
	if len(items) == 0 {
		return "Nothing flagged for today. Check the dashboard or send todo: / r: items."
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("*Today (%d):*\n\n", len(items)))
	for i, cm := range items {
		if i >= 12 {
			break
		}
		src := ""
		if cm.Source == "inbox" {
			src = " [inbox]"
		}
		sb.WriteString(fmt.Sprintf("• %s%s\n", cm.Title, src))
	}
	return sb.String()
}

func defaultRemindTime() time.Time {
	now := time.Now()
	t := time.Date(now.Year(), now.Month(), now.Day(), 9, 0, 0, 0, now.Location())
	if !t.After(now) {
		t = t.Add(24 * time.Hour)
	}
	return t
}

func parseRemindWhen(text string) (time.Time, string) {
	lower := strings.ToLower(strings.TrimSpace(text))
	now := time.Now()
	loc := now.Location()

	if when, rest, ok := parseRemindSuffix(lower, text, now, loc); ok {
		return when, rest
	}

	checks := []struct {
		word string
		at   time.Time
	}{
		{"tomorrow", time.Date(now.Year(), now.Month(), now.Day()+1, 9, 0, 0, 0, loc)},
		{"today", time.Date(now.Year(), now.Month(), now.Day(), 18, 0, 0, 0, loc)},
	}
	for _, day := range []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"} {
		checks = append(checks, struct {
			word string
			at   time.Time
		}{day, nextWeekday(now, day)})
	}

	for _, c := range checks {
		if strings.HasPrefix(lower, c.word+" ") {
			rest := strings.TrimSpace(text[len(c.word):])
			return c.at, rest
		}
		if strings.HasSuffix(lower, " "+c.word) {
			rest := strings.TrimSpace(text[:len(text)-len(c.word)])
			return c.at, rest
		}
	}

	if strings.HasPrefix(lower, "in ") {
		var n int
		var unit string
		if _, err := fmt.Sscanf(lower, "in %d %s", &n, &unit); err == nil {
			rest := strings.TrimSpace(text[strings.Index(lower, unit)+len(unit):])
			return addDuration(now, n, unit), rest
		}
	}

	return time.Time{}, text
}

func parseRemindSuffix(lower, text string, now time.Time, loc *time.Location) (time.Time, string, bool) {
	m := remindInSuffix.FindStringSubmatch(lower)
	if m == nil {
		return time.Time{}, text, false
	}
	n := 0
	fmt.Sscanf(m[1], "%d", &n)
	unit := strings.ToLower(m[2])
	idx := strings.LastIndex(strings.ToLower(text), m[0])
	rest := strings.TrimSpace(text[:idx])
	when := addDuration(now, n, unit)
	when = time.Date(when.Year(), when.Month(), when.Day(), 9, 0, 0, 0, loc)
	return when, rest, true
}

func addDuration(from time.Time, n int, unit string) time.Time {
	switch {
	case strings.HasPrefix(unit, "hour"):
		return from.Add(time.Duration(n) * time.Hour)
	case strings.HasPrefix(unit, "week"):
		return from.AddDate(0, 0, n*7)
	default:
		return from.AddDate(0, 0, n)
	}
}

func nextWeekday(from time.Time, name string) time.Time {
	target := map[string]time.Weekday{
		"sunday": time.Sunday, "monday": time.Monday, "tuesday": time.Tuesday,
		"wednesday": time.Wednesday, "thursday": time.Thursday, "friday": time.Friday,
		"saturday": time.Saturday,
	}[name]
	d := (int(target-from.Weekday()) + 7) % 7
	if d == 0 {
		d = 7
	}
	return time.Date(from.Year(), from.Month(), from.Day()+d, 9, 0, 0, 0, from.Location())
}

func (c *Client) backfillInboxCapture(ctx context.Context) {
	msgs, err := c.db.GetRecentSelfMessages(7 * 24 * time.Hour)
	if err != nil {
		log.Printf("inbox backfill: %v", err)
		return
	}
	n := 0
	for _, m := range msgs {
		lower := strings.ToLower(strings.TrimSpace(m.Content))
		if lower == "tasks" || lower == "inbox" || lower == "today" {
			continue
		}
		if strings.HasPrefix(lower, "done:") || strings.HasPrefix(lower, "d:") {
			continue
		}
		if _, _, ok := matchInboxRule(lower, m.Content); !ok {
			continue
		}
		jid, err := types.ParseJID(m.ChatJID)
		if err != nil || !c.isOwnChat(jid) {
			continue // sent to someone else: not a note to self, and must never be replied to
		}
		recent := time.Since(m.Timestamp) < 15*time.Minute
		if c.handleInboxText(ctx, jid, m.Content, m.Timestamp, recent) {
			n++
		}
	}
	if n > 0 {
		log.Printf("inbox backfill: captured %d self messages", n)
	}
}
