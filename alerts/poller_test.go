package alerts

import (
	"testing"
)

func TestFormatWhatsApp(t *testing.T) {
	msg := FormatWhatsApp(Alert{
		Project:  "my-api",
		Severity: "warning",
		Title:    "CPU high",
		Text:     "CPU > 90% for 5 minutes",
	})
	want := "⚠️ [warning] my-api: CPU high\nCPU > 90% for 5 minutes"
	if msg != want {
		t.Fatalf("got %q want %q", msg, want)
	}
}

func TestFormatWhatsAppCritical(t *testing.T) {
	msg := FormatWhatsApp(Alert{
		Severity: "critical",
		Title:    "Sync stalled",
	})
	if msg != "🚨 [critical] alert: Sync stalled" {
		t.Fatalf("got %q", msg)
	}
}

func TestFormatWhatsAppDuplicateText(t *testing.T) {
	msg := FormatWhatsApp(Alert{
		Severity: "info",
		Project:  "ops",
		Title:    "All good",
		Text:     "All good",
	})
	if msg != "🔔 [info] ops: All good" {
		t.Fatalf("got %q", msg)
	}
}
