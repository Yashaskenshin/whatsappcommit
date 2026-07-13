package store

import (
	"strings"
	"unicode"
)

// IsOpaqueName reports whether a display name is an unresolved WhatsApp ID (LID/phone digits).
func IsOpaqueName(name, chatJID string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return true
	}
	user, _, ok := strings.Cut(chatJID, "@")
	if !ok {
		user = chatJID
	}
	if i := strings.Index(user, ":"); i > 0 {
		user = user[:i]
	}
	if name == user {
		return true
	}
	trimmed := strings.TrimPrefix(name, "+")
	if len(trimmed) >= 10 && isAllDigits(trimmed) {
		return true
	}
	return false
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// IsInvalidDisplayName reports placeholder names from AI or missing data.
func IsInvalidDisplayName(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return true
	}
	switch strings.ToLower(name) {
	case "unknown", "someone", "user", "contact", "n/a", "na", "sir", "dude", "bro", "boss", "hey":
		return true
	}
	return false
}

// PreferName picks the better display name (full contact name over push name).
func PreferName(current, resolved string) string {
	resolved = strings.TrimSpace(resolved)
	current = strings.TrimSpace(current)
	if IsInvalidDisplayName(resolved) {
		return current
	}
	if IsInvalidDisplayName(current) || current == "" {
		return resolved
	}
	if len(resolved) > len(current) {
		lowCur := strings.ToLower(current)
		lowRes := strings.ToLower(resolved)
		if strings.HasPrefix(lowRes, lowCur) || strings.Contains(lowRes, lowCur) {
			return resolved
		}
	}
	return current
}

// PickDisplayName chooses the best human-readable label from candidates.
func PickDisplayName(chatJID, personName, chatName string) string {
	for _, n := range []string{personName, chatName} {
		if n != "" && !IsInvalidDisplayName(n) && !IsOpaqueName(n, chatJID) {
			return n
		}
	}
	return ""
}
