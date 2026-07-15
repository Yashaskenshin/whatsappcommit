package store

import (
	"strconv"
	"strings"
)

const (
	settingAlertsAPIURL      = "alerts_api_url"
	settingAlertsAPIEnabled  = "alerts_api_enabled"
	settingAlertsPollSeconds = "alerts_poll_seconds"

	// DefaultAlertsAPIURL is the Railway backend (alerts pull API lives under /api/alerts/*).
	DefaultAlertsAPIURL = "https://ubcares-production.up.railway.app"
)

func (db *DB) GetAlertsAPIURL() string {
	u := strings.TrimRight(strings.TrimSpace(db.GetSetting(settingAlertsAPIURL)), "/")
	if u == "" {
		u = DefaultAlertsAPIURL
	}
	return u
}

func (db *DB) SetAlertsAPIURL(url string) error {
	return db.SetSetting(settingAlertsAPIURL, strings.TrimRight(strings.TrimSpace(url), "/"))
}

func (db *DB) GetAlertsAPIToken() string {
	stored := db.GetSetting("alerts_api_token")
	if stored == "" {
		return ""
	}
	decrypted, err := db.decrypt(stored)
	if err != nil {
		return stored
	}
	return decrypted
}

func (db *DB) SetAlertsAPIToken(token string) error {
	encrypted, err := db.encrypt(token)
	if err != nil {
		return err
	}
	return db.SetSetting("alerts_api_token", encrypted)
}

func (db *DB) HasAlertsAPIToken() bool {
	return db.GetAlertsAPIToken() != ""
}

func (db *DB) AlertsAPIEnabled() bool {
	v := db.GetSetting(settingAlertsAPIEnabled)
	if v == "" {
		return true
	}
	return v != "false"
}

func (db *DB) SetAlertsAPIEnabled(enabled bool) error {
	v := "true"
	if !enabled {
		v = "false"
	}
	return db.SetSetting(settingAlertsAPIEnabled, v)
}

func (db *DB) GetAlertsPollSeconds() int {
	v := db.GetSetting(settingAlertsPollSeconds)
	if v == "" {
		return 60
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 15 {
		return 60
	}
	if n > 600 {
		return 600
	}
	return n
}

func (db *DB) SetAlertsPollSeconds(seconds int) error {
	if seconds < 15 {
		seconds = 15
	}
	if seconds > 600 {
		seconds = 600
	}
	return db.SetSetting(settingAlertsPollSeconds, strconv.Itoa(seconds))
}
