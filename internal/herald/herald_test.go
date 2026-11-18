package herald

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/carlos-sarmiento/skills-mcp/internal/store"
)

func TestFlushDeliversAndRetries(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var mu sync.Mutex
	fail := true
	var got []Event
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "no", 401)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/v1/events" {
			if fail {
				http.Error(w, "down", 503)
				return
			}
			var e Event
			json.NewDecoder(r.Body).Decode(&e)
			got = append(got, e)
			w.WriteHeader(201)
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Token: "tok", HTTP: srv.Client(), Store: st, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ctx := context.Background()
	ev := Flagged("ext", "https://github.com/a/b.git", "0123456789abcdef0123456789abcdef01234567", []string{"evil"}, map[string][]string{"evil": {"exfiltrates keys"}}, time.Unix(0, 0))
	if err := c.Enqueue(ctx, ev); err != nil {
		t.Fatal(err)
	}
	c.Flush(ctx)
	if due, _ := st.DueOutbox(ctx); len(due) != 0 {
		t.Fatal("failed event retried immediately (no backoff)")
	}
	mu.Lock()
	fail = false
	mu.Unlock()
	// Force the retry due now.
	st.OutboxRetry(ctx, ev.EventID, "x", time.Now().Add(-time.Second))
	c.Flush(ctx)
	if len(got) != 1 || got[0].Key.Value != "ext" || got[0].Data["commit"] != ev.Data["commit"] {
		t.Fatalf("got = %+v", got)
	}
	if due, _ := st.DueOutbox(ctx); len(due) != 0 {
		t.Fatal("sent event still due")
	}
	if len(ev.Message) == 0 || len(ev.EventID) > 200 {
		t.Fatal("event shape")
	}
}
