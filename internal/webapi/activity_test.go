package webapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/carlos-sarmiento/skills-mcp/internal/admin"
	"github.com/carlos-sarmiento/skills-mcp/internal/store"
)

func TestActivityPagesAndFilters(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		st.Audit(ctx, "agent:felix", "assign", map[string]any{"agent": "oli", "n": i})
	}
	st.Audit(ctx, "human:carlos-sub", "sync", map[string]string{"source": "kit"})
	api := &API{Admin: &admin.Service{Store: st}, Gate: gate(), UI: fstest.MapFS{"index.html": {Data: []byte("<html>")}}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	srv := api.Handler()

	type page struct {
		Activity   []admin.Activity `json:"activity"`
		NextBefore *int64           `json:"next_before"`
	}
	get := func(path string) (int, page) {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req("GET", path, nil))
		var p page
		json.Unmarshal(w.Body.Bytes(), &p)
		return w.Code, p
	}

	code, p := get("/api/activity?limit=2")
	if code != 200 || len(p.Activity) != 2 || p.NextBefore == nil || *p.NextBefore != p.Activity[1].ID {
		t.Fatalf("first page = %d %+v", code, p)
	}
	_, p2 := get("/api/activity?limit=2&before=" + itoa(*p.NextBefore))
	if len(p2.Activity) != 2 || p2.Activity[0].ID >= *p.NextBefore || p2.NextBefore == nil {
		t.Fatalf("second page = %+v", p2)
	}
	if _, last := get("/api/activity?limit=2&before=" + itoa(*p2.NextBefore)); len(last.Activity) != 0 || last.NextBefore != nil {
		t.Fatalf("past the end = %+v", last)
	}
	if _, f := get("/api/activity?action=sync"); len(f.Activity) != 1 || f.Activity[0].Principal != "human:carlos-sub" || f.NextBefore != nil {
		t.Fatalf("action filter = %+v", f)
	}
	if _, f := get("/api/activity?principal=agent:felix&q=oli"); len(f.Activity) != 3 {
		t.Fatalf("principal + text = %+v", f)
	}
	if code, _ := get("/api/activity?before=abc"); code != 400 {
		t.Fatalf("bad before = %d", code)
	}
}

func TestActivityNames(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	st.Audit(ctx, "human:carlos-sub", "sync", map[string]string{"source": "kit"})
	st.Audit(ctx, "human:other-sub", "sync", map[string]string{"source": "kit"})
	st.Audit(ctx, "agent:felix", "assign", map[string]string{"agent": "oli"})
	api := &API{Admin: &admin.Service{Store: st}, Gate: gate(), UI: fstest.MapFS{"index.html": {Data: []byte("<html>")}}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	srv := api.Handler()
	names := func(mut func(*http.Request)) map[string]string {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req("GET", "/api/activity", mut))
		var p struct {
			Names map[string]string `json:"names"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || w.Code != 200 {
			t.Fatalf("activity = %d %s", w.Code, w.Body)
		}
		return p.Names
	}
	// Any request by a person records the name the gateway gave them.
	if got := names(nil); got["human:carlos-sub"] != "Carlos G" || len(got) != 1 {
		t.Fatalf("names = %v", got)
	}
	// Another person's later visit adds their name; a rename is picked up.
	names(func(r *http.Request) {
		r.Header.Set("Remote-User", "other-sub")
		r.Header.Set("Remote-Name", "Ana")
	})
	got := names(func(r *http.Request) { r.Header.Set("Remote-Name", "Carlos") })
	if got["human:other-sub"] != "Ana" || got["human:carlos-sub"] != "Carlos" || len(got) != 2 {
		t.Fatalf("names after visits = %v", got)
	}
	// A request without a name keeps the stored one.
	if got := names(func(r *http.Request) { r.Header.Del("Remote-Name") }); got["human:carlos-sub"] != "Carlos" {
		t.Fatalf("names without header = %v", got)
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
