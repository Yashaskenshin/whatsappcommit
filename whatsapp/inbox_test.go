package whatsapp

import (
	"testing"
	"time"
)

func TestMatchInboxRule_SpacePrefix(t *testing.T) {
	rule, body, ok := matchInboxRule("r hair cut in 20 days", "R hair cut in 20 days")
	if !ok {
		t.Fatal("expected match")
	}
	if !rule.setReminder {
		t.Fatal("expected remind rule")
	}
	if body != "hair cut in 20 days" {
		t.Fatalf("body = %q", body)
	}
}

func TestParseRemindWhen_InDaysSuffix(t *testing.T) {
	when, title := parseRemindWhen("hair cut in 20 days")
	if title != "hair cut" {
		t.Fatalf("title = %q", title)
	}
	if when.IsZero() {
		t.Fatal("expected reminder time")
	}
	expected := time.Now().AddDate(0, 0, 20)
	if when.Year() != expected.Year() || when.Month() != expected.Month() || when.Day() != expected.Day() {
		t.Fatalf("when = %v, want ~ %v", when, expected)
	}
}
