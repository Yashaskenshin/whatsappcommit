package server

import (
	"context"
	"fmt"
	"strings"

	"github.com/msfoundry/commit/extraction"
	"github.com/msfoundry/commit/store"
)

func generateNudgeMessage(ctx context.Context, apiKey string, c *store.Commitment) (string, error) {
	prompt := fmt.Sprintf(`Write a short, natural WhatsApp follow-up message (1-2 sentences max) for this situation:

- %s promised to: %s
- Context: %s
- Original quote: "%s"
- This was %s ago

The message should be polite, casual, and natural — like something a real person would type on WhatsApp. Don't be formal or robotic. Don't use greetings like "Hi" or "Hey there". Just a friendly nudge about the thing.

Return ONLY the message text, nothing else.`, c.PersonName, c.Title, c.Context, c.SourceQuote, c.SourceTime)

	msg, err := extraction.Complete(ctx, apiKey, prompt, 2048)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(msg), nil
}
