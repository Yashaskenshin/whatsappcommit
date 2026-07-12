package store

import (
	"strconv"
	"time"
)

const settingScanAfter = "scan_messages_after"

type Message struct {
	ID         string
	ChatJID    string
	SenderJID  string
	SenderName string
	ChatName   string
	Content    string
	Timestamp  time.Time
	IsFromMe   bool
	IsGroup    bool
	Processed  bool
}

func (db *DB) SaveMessage(m *Message) error {
	_, err := db.conn.Exec(`
		INSERT OR IGNORE INTO messages (id, chat_jid, sender_jid, sender_name, chat_name, content, timestamp, is_from_me, is_group, processed)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0)`,
		m.ID, m.ChatJID, m.SenderJID, m.SenderName, m.ChatName, m.Content,
		m.Timestamp.Unix(), boolToInt(m.IsFromMe), boolToInt(m.IsGroup),
	)
	return err
}

func (db *DB) GetScanMessagesAfter() time.Time {
	v := db.GetSetting(settingScanAfter)
	if v == "" {
		return time.Time{}
	}
	unix, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(unix, 0)
}

func (db *DB) SetScanMessagesAfter(t time.Time) error {
	return db.SetSetting(settingScanAfter, strconv.FormatInt(t.Unix(), 10))
}

// BeginFreshScan clears the extraction queue and only scans messages from now on.
// Used after logout/re-login so history sync does not re-process old chats.
func (db *DB) BeginFreshScan() error {
	now := time.Now()
	if err := db.SetScanMessagesAfter(now); err != nil {
		return err
	}
	_, err := db.conn.Exec(`UPDATE messages SET processed = 1 WHERE processed = 0 AND timestamp < ?`, now.Unix())
	return err
}

func (db *DB) MarkAllUnprocessedProcessed() error {
	_, err := db.conn.Exec(`UPDATE messages SET processed = 1 WHERE processed = 0`)
	return err
}

func (db *DB) GetUnprocessedMessages(limit int) ([]*Message, error) {
	scanAfter := db.GetScanMessagesAfter()
	query := `
		SELECT id, chat_jid, sender_jid, sender_name, chat_name, content, timestamp, is_from_me, is_group
		FROM messages WHERE processed = 0`
	args := []any{}
	if !scanAfter.IsZero() {
		query += ` AND timestamp >= ?`
		args = append(args, scanAfter.Unix())
	}
	query += ` ORDER BY timestamp DESC LIMIT ?`
	args = append(args, limit)

	rows, err := db.conn.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var msgs []*Message
	for rows.Next() {
		m := &Message{}
		var ts int64
		var fromMe, group int
		if err := rows.Scan(&m.ID, &m.ChatJID, &m.SenderJID, &m.SenderName, &m.ChatName,
			&m.Content, &ts, &fromMe, &group); err != nil {
			return nil, err
		}
		m.Timestamp = time.Unix(ts, 0)
		m.IsFromMe = fromMe == 1
		m.IsGroup = group == 1
		msgs = append(msgs, m)
	}
	return msgs, rows.Err()
}

func (db *DB) MarkMessagesProcessed(ids []string) error {
	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare("UPDATE messages SET processed = 1 WHERE id = ?")
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, id := range ids {
		if _, err := stmt.Exec(id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (db *DB) GetMessageStats() (total int, processed int, err error) {
	err = db.conn.QueryRow("SELECT COUNT(*) FROM messages").Scan(&total)
	if err != nil {
		return
	}
	err = db.conn.QueryRow("SELECT COUNT(*) FROM messages WHERE processed = 1").Scan(&processed)
	return
}

func (db *DB) GetRecentMessages(limit int) ([]*Message, error) {
	rows, err := db.conn.Query(`
		SELECT id, chat_jid, sender_jid, sender_name, chat_name, content, timestamp, is_from_me, is_group
		FROM messages ORDER BY timestamp DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var msgs []*Message
	for rows.Next() {
		m := &Message{}
		var ts int64
		var fromMe, group int
		if err := rows.Scan(&m.ID, &m.ChatJID, &m.SenderJID, &m.SenderName, &m.ChatName,
			&m.Content, &ts, &fromMe, &group); err != nil {
			return nil, err
		}
		m.Timestamp = time.Unix(ts, 0)
		m.IsFromMe = fromMe == 1
		m.IsGroup = group == 1
		msgs = append(msgs, m)
	}
	return msgs, nil
}

func (db *DB) GetChatDisplayName(chatJID string) string {
	var name string
	db.conn.QueryRow(
		"SELECT sender_name FROM messages WHERE chat_jid = ? AND is_from_me = 0 AND sender_name != '' ORDER BY timestamp DESC LIMIT 1",
		chatJID,
	).Scan(&name)
	if name != "" {
		return name
	}
	db.conn.QueryRow(
		"SELECT chat_name FROM messages WHERE chat_jid = ? AND chat_name != '' ORDER BY timestamp DESC LIMIT 1",
		chatJID,
	).Scan(&name)
	return name
}

func (db *DB) GetChatJIDsNeedingNames() ([]string, error) {
	rows, err := db.conn.Query(`
		SELECT DISTINCT chat_jid FROM (
			SELECT chat_jid FROM commitments WHERE person_name = '' OR chat_name = ''
			UNION
			SELECT chat_jid FROM messages WHERE (sender_name = '' OR chat_name = '') AND is_from_me = 0
		)
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var jids []string
	for rows.Next() {
		var jid string
		if err := rows.Scan(&jid); err != nil {
			return nil, err
		}
		if jid != "" {
			jids = append(jids, jid)
		}
	}
	return jids, rows.Err()
}

func (db *DB) ApplyChatDisplayName(chatJID, name string) error {
	if name == "" {
		return nil
	}
	_, err := db.conn.Exec(`
		UPDATE messages SET chat_name = ? WHERE chat_jid = ? AND chat_name = ''`,
		name, chatJID)
	if err != nil {
		return err
	}
	_, err = db.conn.Exec(`
		UPDATE messages SET sender_name = ? WHERE chat_jid = ? AND is_from_me = 0 AND sender_name = ''`,
		name, chatJID)
	if err != nil {
		return err
	}
	_, err = db.conn.Exec(`
		UPDATE commitments SET person_name = ?, chat_name = ?
		WHERE chat_jid = ? AND (person_name = '' OR chat_name = '')`,
		name, name, chatJID)
	return err
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
