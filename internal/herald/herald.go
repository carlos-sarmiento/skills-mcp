// Package herald publishes skills-mcp's events to Herald as a provider:
// the catalog every minute and flag events through a durable outbox.
package herald

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/carlos-sarmiento/skills-mcp/internal/store"
)

// Catalog is the provider catalog (one category, one event type).
var Catalog = map[string]any{
	"description": "Agent skill sources tracked by skills-mcp",
	"categories": []any{map[string]any{
		"name":        "sources",
		"description": "Git repositories skills-mcp serves skills from",
		"key_types": []any{map[string]any{
			"name": "source_id", "description": "skills-mcp source ID", "example": "anthropic-skills",
		}},
		"event_types": []any{map[string]any{
			"name": "flagged", "description": "A new commit of a GitHub source was flagged by the safety scan; none of its skills are served until approved",
		}, map[string]any{
			"name": "invalid_skills", "description": "Skills in a source commit failed validation (broken front matter, unreadable or unservable files); those skills are not served, the rest of the source is",
		}},
	}},
}

// Event is one Herald event envelope.
type Event struct {
	EventID    string         `json:"event_id"`
	Category   string         `json:"category"`
	EventType  string         `json:"event_type"`
	Key        Key            `json:"key"`
	OccurredAt string         `json:"occurred_at"`
	Message    string         `json:"message"`
	Data       map[string]any `json:"data"`
}

// Key is the event key.
type Key struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// Flagged builds the event for a flagged commit.
func Flagged(sourceID, repoURL, sha string, skills []string, reasons map[string][]string, at time.Time) Event {
	msg := fmt.Sprintf("skills-mcp stopped serving %s: the safety scan flagged %s at commit %s. Review and approve it in https://skills.example.com.", sourceID, strings.Join(skills, ", "), short(sha))
	if len(msg) > 1900 {
		msg = msg[:1900] + "…"
	}
	return Event{
		EventID: "flagged-" + sourceID + "-" + sha, Category: "sources", EventType: "flagged",
		Key: Key{Type: "source_id", Value: sourceID}, OccurredAt: at.UTC().Format(time.RFC3339),
		Message: msg,
		Data:    map[string]any{"repo": repoURL, "commit": sha, "skills": skills, "reasons": reasons},
	}
}

// Invalid builds the event for a commit with skills that failed validation.
func Invalid(sourceID, repoURL, sha string, invalid []store.InvalidSkill, at time.Time) Event {
	names := make([]string, 0, len(invalid))
	reasons := map[string][]string{}
	for _, i := range invalid {
		label := i.Dir
		if i.Name != "" {
			label = i.Name
		}
		names = append(names, label)
		reasons[label] = i.Problems
	}
	msg := fmt.Sprintf("skills-mcp is not serving %d broken skill(s) from %s at commit %s: %s. The rest of the source serves normally. Fix them in the repository; details in https://skills.example.com.", len(invalid), sourceID, short(sha), strings.Join(names, ", "))
	if len(msg) > 1900 {
		msg = msg[:1900] + "…"
	}
	return Event{
		EventID: "invalid-" + sourceID + "-" + sha, Category: "sources", EventType: "invalid_skills",
		Key: Key{Type: "source_id", Value: sourceID}, OccurredAt: at.UTC().Format(time.RFC3339),
		Message: msg,
		Data:    map[string]any{"repo": repoURL, "commit": sha, "skills": names, "reasons": reasons},
	}
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

// Client talks to Herald's provider API.
type Client struct {
	BaseURL, Token string
	HTTP           *http.Client
	Store          *store.Store
	Log            *slog.Logger
}

func (c *Client) do(ctx context.Context, method, path string, body any) (int, error) {
	b, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+path, bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	if resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("herald %s %s: HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return resp.StatusCode, nil
}

// Enqueue stores an event in the outbox.
func (c *Client) Enqueue(ctx context.Context, e Event) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return c.Store.Enqueue(ctx, e.EventID, string(b))
}

// Run registers the catalog every minute and delivers the outbox every
// 15 seconds until ctx ends.
func (c *Client) Run(ctx context.Context) {
	reg := time.NewTicker(time.Minute)
	out := time.NewTicker(15 * time.Second)
	defer reg.Stop()
	defer out.Stop()
	registered := c.register(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-reg.C:
			registered = c.register(ctx)
		case <-out.C:
			if registered {
				c.Flush(ctx)
			}
		}
	}
}

func (c *Client) register(ctx context.Context) bool {
	if _, err := c.do(ctx, http.MethodPut, "/v1/provider/catalog", Catalog); err != nil {
		c.Log.Warn("herald catalog registration failed", "err", err)
		return false
	}
	return true
}

// Flush delivers due outbox events once.
func (c *Client) Flush(ctx context.Context) {
	due, err := c.Store.DueOutbox(ctx)
	if err != nil {
		c.Log.Error("herald outbox read", "err", err)
		return
	}
	for _, o := range due {
		status, err := c.do(ctx, http.MethodPost, "/v1/events", json.RawMessage(o.Body))
		if err == nil || status == http.StatusConflict {
			// 409 means the same event ID was already accepted with another
			// body; resending cannot help.
			if err != nil {
				c.Log.Error("herald event conflict", "event", o.EventID, "err", err)
			}
			c.Store.OutboxSent(ctx, o.EventID)
			continue
		}
		backoff := time.Duration(1<<min(o.Attempts, 8)) * 30 * time.Second
		c.Log.Warn("herald event delivery failed", "event", o.EventID, "attempt", o.Attempts+1, "err", err)
		c.Store.OutboxRetry(ctx, o.EventID, err.Error(), time.Now().Add(backoff))
	}
}
