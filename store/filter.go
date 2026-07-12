package store

import (
	"strings"
	"time"
)

const (
	ExtractionFilterAll       = "all"
	ExtractionFilterDMsOnly     = "dms_only"
	ExtractionFilterAllowlist   = "allowlist"
	settingExtractionFilter     = "extraction_filter"
	settingAllowlistIncludeDMs  = "allowlist_include_dms"
)

func (db *DB) GetExtractionFilter() string {
	v := db.GetSetting(settingExtractionFilter)
	if v == ExtractionFilterDMsOnly || v == ExtractionFilterAllowlist {
		return v
	}
	return ExtractionFilterAll
}

func (db *DB) SetExtractionFilter(mode string) error {
	switch mode {
	case ExtractionFilterAll, ExtractionFilterDMsOnly, ExtractionFilterAllowlist:
	default:
		mode = ExtractionFilterAll
	}
	return db.SetSetting(settingExtractionFilter, mode)
}

func (db *DB) GetAllowlistIncludeDMs() bool {
	return db.GetSetting(settingAllowlistIncludeDMs) != "false"
}

func (db *DB) SetAllowlistIncludeDMs(include bool) error {
	v := "true"
	if !include {
		v = "false"
	}
	return db.SetSetting(settingAllowlistIncludeDMs, v)
}

// ShouldProcessChat returns whether incoming messages from this chat should be stored and scanned.
func (db *DB) ShouldProcessChat(chatJID string, isGroup bool) bool {
	if db.IsChatMuted(chatJID) {
		return false
	}
	switch db.GetExtractionFilter() {
	case ExtractionFilterDMsOnly:
		return !isGroup
	case ExtractionFilterAllowlist:
		if !isGroup && db.GetAllowlistIncludeDMs() {
			return true
		}
		return db.IsTrackedChat(chatJID)
	default:
		return true
	}
}

type TrackedChat struct {
	ChatJID  string `json:"chat_jid"`
	ChatName string `json:"chat_name"`
	IsGroup  bool   `json:"is_group"`
}

func (db *DB) ToggleTrackedChat(chatJID, chatName string, isGroup bool) (bool, error) {
	var exists int
	db.conn.QueryRow("SELECT COUNT(*) FROM tracked_chats WHERE chat_jid = ?", chatJID).Scan(&exists)
	if exists > 0 {
		_, err := db.conn.Exec("DELETE FROM tracked_chats WHERE chat_jid = ?", chatJID)
		return false, err
	}
	_, err := db.conn.Exec(
		"INSERT INTO tracked_chats (chat_jid, chat_name, is_group, created_at) VALUES (?, ?, ?, ?)",
		chatJID, chatName, boolToInt(isGroup), time.Now().Unix(),
	)
	return true, err
}

func (db *DB) IsTrackedChat(chatJID string) bool {
	var count int
	db.conn.QueryRow("SELECT COUNT(*) FROM tracked_chats WHERE chat_jid = ?", chatJID).Scan(&count)
	return count > 0
}

func (db *DB) GetTrackedChatJIDs() (map[string]bool, error) {
	rows, err := db.conn.Query("SELECT chat_jid FROM tracked_chats")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := make(map[string]bool)
	for rows.Next() {
		var jid string
		if err := rows.Scan(&jid); err != nil {
			return nil, err
		}
		m[jid] = true
	}
	return m, rows.Err()
}

func (db *DB) ListTrackedChats() ([]*TrackedChat, error) {
	rows, err := db.conn.Query(
		"SELECT chat_jid, chat_name, is_group FROM tracked_chats ORDER BY chat_name COLLATE NOCASE",
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*TrackedChat
	for rows.Next() {
		t := &TrackedChat{}
		var isGroup int
		if err := rows.Scan(&t.ChatJID, &t.ChatName, &isGroup); err != nil {
			return nil, err
		}
		t.IsGroup = isGroup == 1
		out = append(out, t)
	}
	return out, rows.Err()
}

type KnownChat struct {
	ChatJID      string `json:"chat_jid"`
	ChatName     string `json:"chat_name"`
	IsGroup      bool   `json:"is_group"`
	MessageCount int    `json:"message_count"`
	Tracked      bool   `json:"tracked"`
	Muted        bool   `json:"muted"`
}

// ListKnownChats returns chats seen in stored messages (for picking groups to track).
func (db *DB) ListKnownChats(limit int) ([]*KnownChat, error) {
	if limit <= 0 {
		limit = 80
	}
	rows, err := db.conn.Query(`
		SELECT chat_jid,
		       MAX(chat_name) AS chat_name,
		       MAX(is_group) AS is_group,
		       COUNT(*) AS cnt
		FROM messages
		GROUP BY chat_jid
		ORDER BY MAX(timestamp) DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	tracked, _ := db.GetTrackedChatJIDs()
	muted, _ := db.GetMutedChatJIDs()

	var out []*KnownChat
	for rows.Next() {
		k := &KnownChat{}
		var isGroup int
		if err := rows.Scan(&k.ChatJID, &k.ChatName, &isGroup, &k.MessageCount); err != nil {
			return nil, err
		}
		k.IsGroup = isGroup == 1
		if k.ChatName == "" {
			k.ChatName = k.ChatJID
		}
		if tracked != nil {
			k.Tracked = tracked[k.ChatJID]
		}
		if muted != nil {
			k.Muted = muted[k.ChatJID]
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// MuteAllKnownGroups mutes every group chat seen in messages or commitments.
func (db *DB) MuteAllKnownGroups() (int, error) {
	rows, err := db.conn.Query(`
		SELECT DISTINCT chat_jid, chat_name FROM (
			SELECT chat_jid, chat_name FROM messages WHERE is_group = 1
			UNION
			SELECT chat_jid, chat_name FROM commitments WHERE is_group = 1
		)
	`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	n := 0
	now := time.Now().Unix()
	for rows.Next() {
		var jid, name string
		if err := rows.Scan(&jid, &name); err != nil {
			return n, err
		}
		if jid == "" || strings.HasSuffix(jid, "@broadcast") {
			continue
		}
		if db.IsChatMuted(jid) {
			continue
		}
		_, err := db.conn.Exec(
			"INSERT INTO muted_chats (chat_jid, chat_name, created_at) VALUES (?, ?, ?)",
			jid, name, now,
		)
		if err == nil {
			n++
		}
	}
	return n, rows.Err()
}
