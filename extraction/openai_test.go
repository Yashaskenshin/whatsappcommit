package extraction

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/msfoundry/commit/store"
)

func fakeOpenAI(t *testing.T, h http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(h)
	old := openAIBaseURL
	openAIBaseURL = srv.URL
	t.Cleanup(func() { openAIBaseURL = old; srv.Close() })
}

func TestExtractJSONIgnoresBracesInStrings(t *testing.T) {
	in := `Here: {"commitments":[{"source_quote":"ok :} \"done}\""}],"resolved":[]} bye`
	want := `{"commitments":[{"source_quote":"ok :} \"done}\""}],"resolved":[]}`
	if got := extractJSON(in); got != want {
		t.Fatalf("got %s", got)
	}
}

func TestProcessBatchSendsChatInOrder(t *testing.T) {
	t.Setenv("COMMIT_OPENAI_MODEL", "")
	var req map[string]any
	fakeOpenAI(t, func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&req)
		content := `{"commitments":[{"title":"Send deck","direction":"they_owe","source_quote":"I'll send the deck","person_name":"Asha"}],"resolved":[]}`
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": content}}}})
	})
	db, err := store.Open(filepath.Join(t.TempDir(), "commit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetAPIKey("sk-test")
	now := time.Now()
	for i, text := range []string{"FIRST", "I'll send the deck", "LAST"} {
		db.SaveMessage(&store.Message{ID: text, ChatJID: "a@s.whatsapp.net", SenderName: "Asha", Content: text, Timestamp: now.Add(time.Duration(i) * time.Minute)})
	}
	if err := New(db, nil).ProcessBatch(t.Context()); err != nil {
		t.Fatal(err)
	}
	if req["model"] != DefaultModel || req["max_completion_tokens"] == nil || req["max_tokens"] != nil {
		t.Fatalf("request = %v", req)
	}
	prompt := req["messages"].([]any)[0].(map[string]any)["content"].(string)
	if strings.Index(prompt, "FIRST") > strings.Index(prompt, "LAST") {
		t.Fatal("messages reached the model newest-first")
	}
	if items, _ := db.GetCommitments("open"); len(items) != 1 || items[0].PersonName != "Asha" {
		t.Fatalf("saved %v", items)
	}
}

func TestValidateKey(t *testing.T) {
	status := http.StatusOK
	fakeOpenAI(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) })
	if err := ValidateKey(t.Context(), "k"); err != nil {
		t.Fatal(err)
	}
	status = http.StatusUnauthorized
	if err := ValidateKey(t.Context(), "k"); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("401: %v", err)
	}
	status = http.StatusNotFound
	if err := ValidateKey(t.Context(), "k"); err == nil {
		t.Fatal("404 (no model access) must be reported")
	}
}
