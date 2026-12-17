package webapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/carlos-sarmiento/skills-mcp/internal/admin"
	"github.com/carlos-sarmiento/skills-mcp/internal/engine"
	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
)

// API serves /api and the UI.
type API struct {
	Admin *admin.Service
	Gate  *Gate
	UI    fs.FS // built web/dist; must contain index.html
	Log   *slog.Logger
	// Notify tells the delivery layer that the listed agents' instruction
	// renders changed, so their resource sets are rebuilt and their sessions
	// told. Wired to delivery.Notify in main. Nil is fine:
	// a mutation then simply does not notify, which is how the tests run.
	Notify func(agents []string)

	names sync.Map // principal -> display name last stored
}

// rememberName stores a person's gateway display name when it is new or has
// changed, so Activity can show names. It never fails the request.
func (a *API) rememberName(ctx context.Context, hu Human) {
	if hu.Subject == "" || hu.Name == "" {
		return
	}
	p := hu.Principal()
	if v, ok := a.names.Load(p); ok && v.(string) == hu.Name {
		return
	}
	if err := a.Admin.RememberName(ctx, p, hu.Name); err != nil {
		a.Log.Warn("remember name", "err", err)
		return
	}
	a.names.Store(p, hu.Name)
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]apiError{"error": {Code: code, Message: msg}})
}

func writeJSON(w http.ResponseWriter, v any) {
	writeJSONStatus(w, http.StatusOK, v)
}

// writeJSONStatus is writeJSON with a status, for the answers that are not
// OK: a JSON error body still needs the status the browser checks.
func writeJSONStatus(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func (a *API) fail(w http.ResponseWriter, err error) {
	switch {
	case admin.IsInvalid(err):
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), "invalid request: "))
	case admin.IsNotFound(err):
		writeError(w, http.StatusNotFound, "not_found", "Not found.")
	case errors.Is(err, instructions.ErrNotFound):
		// A segment, composition or render that does not exist.
		writeError(w, http.StatusNotFound, "not_found", "Not found.")
	case errors.Is(err, instructions.ErrInvalid):
		// Bad instruction input: a segment id or title that cannot be stored,
		// an item list that breaks a rule, a note that is too long. The reason
		// names the field, so the form can say what to fix.
		writeError(w, http.StatusBadRequest, "invalid", strings.TrimPrefix(err.Error(), "invalid instruction input: "))
	case errors.Is(err, instructions.ErrInstructionHistory):
		// An agent with composed instructions keeps its history, so it
		// stays in the list and the owner curates it instead of deleting it.
		writeError(w, http.StatusConflict, "instruction_history", strings.TrimPrefix(err.Error(), "instruction_history: "))
	case errors.Is(err, instructions.ErrReferenced):
		writeError(w, http.StatusConflict, "referenced", strings.TrimPrefix(err.Error(), "referenced: "))
	case errors.Is(err, instructions.ErrArchived):
		writeError(w, http.StatusConflict, "segment_archived", strings.TrimPrefix(err.Error(), "segment_archived: "))
	case errors.Is(err, instructions.ErrEmptyComposition):
		writeError(w, http.StatusConflict, "empty_composition", strings.TrimPrefix(err.Error(), "empty_composition: "))
	case errors.Is(err, instructions.ErrConflict):
		// Stale heads: the browser reloads the heads this dialog showed and tries again.
		writeConflict(w, err)
	case errors.Is(err, instructions.ErrLimit):
		// A size limit was broken: every offending render is listed.
		writeError(w, http.StatusUnprocessableEntity, "limit", strings.TrimPrefix(err.Error(), "limit: "))
	case errors.Is(err, instructions.ErrShrink):
		writeError(w, http.StatusConflict, "shrink", strings.TrimPrefix(err.Error(), "shrink: "))
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, "timeout", "The operation took too long; it may still finish. Reload to check.")
	default:
		a.Log.Error("api error", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "Something went wrong. Check the service logs.")
	}
}

// writeConflict answers a stale-head conflict with the heads that are current now, in the shape
// docs/browser-api.md documents: {"error":"conflict","composition_rev":n,"segments":{id:m}}.
func writeConflict(w http.ResponseWriter, err error) {
	var c *instructions.ConflictError
	if !errors.As(err, &c) {
		writeError(w, http.StatusConflict, "conflict", err.Error())
		return
	}
	segments := c.Segments
	if segments == nil {
		segments = map[string]int{}
	}
	// The browser reloads the heads this dialog showed and tries again,
	// so the heads travel in the body and the status says 409.
	writeJSONStatus(w, http.StatusConflict, map[string]any{"error": "conflict", "composition_rev": c.CompRev, "segments": segments})
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%w: the request body is not valid JSON for this operation", engine.ErrInvalid)
	}
	return nil
}

type (
	approveBody struct {
		Commit string `json:"commit"`
	}
	agentBody struct {
		ID string `json:"id"`
	}
	skillsBody struct {
		Skills []string `json:"skills"`
	}
)

// Handler returns the browser handler (everything except /mcp*, health and
// Nebartva callbacks).
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	h := func(pattern string, fn func(w http.ResponseWriter, r *http.Request, by string)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			hu := humanOf(r.Context())
			a.rememberName(r.Context(), hu)
			fn(w, r, hu.Principal())
		})
	}
	h("GET /api/session", func(w http.ResponseWriter, r *http.Request, _ string) {
		hu := humanOf(r.Context())
		writeJSON(w, map[string]string{"subject": hu.Subject, "name": hu.Name, "csrf": a.Gate.Token(hu)})
	})
	h("GET /api/sources", func(w http.ResponseWriter, r *http.Request, _ string) {
		v, err := a.Admin.Sources(r.Context())
		if err != nil {
			a.fail(w, err)
			return
		}
		writeJSON(w, map[string]any{"sources": v})
	})
	h("POST /api/sources", func(w http.ResponseWriter, r *http.Request, by string) {
		var in admin.SourceInput
		if err := decode(r, &in); err != nil {
			a.fail(w, err)
			return
		}
		if err := a.Admin.AddSource(r.Context(), by, in); err != nil {
			a.fail(w, err)
			return
		}
		a.source(w, r, in.ID)
	})
	h("GET /api/sources/{id}", func(w http.ResponseWriter, r *http.Request, _ string) { a.source(w, r, r.PathValue("id")) })
	h("PUT /api/sources/{id}", func(w http.ResponseWriter, r *http.Request, by string) {
		var in admin.SourceInput
		if err := decode(r, &in); err != nil {
			a.fail(w, err)
			return
		}
		in.ID = r.PathValue("id")
		if err := a.Admin.UpdateSource(r.Context(), by, in); err != nil {
			a.fail(w, err)
			return
		}
		a.source(w, r, in.ID)
	})
	h("DELETE /api/sources/{id}", func(w http.ResponseWriter, r *http.Request, by string) {
		if err := a.Admin.RemoveSource(r.Context(), by, r.PathValue("id")); err != nil {
			a.fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	h("POST /api/sources/{id}/refresh", func(w http.ResponseWriter, r *http.Request, by string) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
		defer cancel()
		v, err := a.Admin.Refresh(ctx, by, r.PathValue("id"))
		if err != nil {
			a.fail(w, err)
			return
		}
		writeJSON(w, map[string]any{"source": v})
	})
	h("POST /api/refresh", func(w http.ResponseWriter, r *http.Request, by string) {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
		defer cancel()
		v, err := a.Admin.RefreshAll(ctx, by)
		if err != nil {
			a.fail(w, err)
			return
		}
		writeJSON(w, map[string]any{"sources": v})
	})
	h("POST /api/sources/{id}/approve", func(w http.ResponseWriter, r *http.Request, by string) {
		var in approveBody
		if err := decode(r, &in); err != nil {
			a.fail(w, err)
			return
		}
		if err := a.Admin.Approve(r.Context(), by, r.PathValue("id"), in.Commit); err != nil {
			a.fail(w, err)
			return
		}
		a.source(w, r, r.PathValue("id"))
	})
	h("POST /api/sources/{id}/rescan", func(w http.ResponseWriter, r *http.Request, by string) {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
		defer cancel()
		if err := a.Admin.Rescan(ctx, by, r.PathValue("id")); err != nil {
			a.fail(w, err)
			return
		}
		a.source(w, r, r.PathValue("id"))
	})
	h("GET /api/matrix", func(w http.ResponseWriter, r *http.Request, _ string) {
		m, err := a.Admin.Matrix(r.Context())
		if err != nil {
			a.fail(w, err)
			return
		}
		writeJSON(w, m)
	})
	h("GET /api/skills/{source}/{name}/file", func(w http.ResponseWriter, r *http.Request, _ string) {
		f, err := a.Admin.ReadFile(r.Context(), r.PathValue("source")+"/"+r.PathValue("name"), r.URL.Query().Get("path"))
		if err != nil {
			a.fail(w, err)
			return
		}
		writeJSON(w, f)
	})
	h("GET /api/agents", func(w http.ResponseWriter, r *http.Request, _ string) {
		v, err := a.Admin.Agents(r.Context())
		if err != nil {
			a.fail(w, err)
			return
		}
		writeJSON(w, map[string]any{"agents": v})
	})
	h("POST /api/agents", func(w http.ResponseWriter, r *http.Request, by string) {
		var in agentBody
		if err := decode(r, &in); err != nil {
			a.fail(w, err)
			return
		}
		if err := a.Admin.AddAgent(r.Context(), by, in.ID); err != nil {
			a.fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	h("DELETE /api/agents/{id}", func(w http.ResponseWriter, r *http.Request, by string) {
		if err := a.Admin.RemoveAgent(r.Context(), by, r.PathValue("id")); err != nil {
			a.fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	h("POST /api/agents/{id}/assign", func(w http.ResponseWriter, r *http.Request, by string) {
		var in skillsBody
		if err := decode(r, &in); err != nil {
			a.fail(w, err)
			return
		}
		if err := a.Admin.Assign(r.Context(), by, r.PathValue("id"), in.Skills); err != nil {
			a.fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	h("POST /api/agents/{id}/unassign", func(w http.ResponseWriter, r *http.Request, by string) {
		var in skillsBody
		if err := decode(r, &in); err != nil {
			a.fail(w, err)
			return
		}
		if err := a.Admin.Unassign(r.Context(), by, r.PathValue("id"), in.Skills); err != nil {
			a.fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	h("GET /api/activity", func(w http.ResponseWriter, r *http.Request, _ string) {
		qs := r.URL.Query()
		n, _ := strconv.Atoi(qs.Get("limit"))
		var before int64
		if b := qs.Get("before"); b != "" {
			var err error
			if before, err = strconv.ParseInt(b, 10, 64); err != nil || before <= 0 {
				writeError(w, http.StatusBadRequest, "invalid", "before must be a record ID.")
				return
			}
		}
		q := admin.ActivityQuery{Limit: n, Before: before, Action: qs.Get("action"), Principal: qs.Get("principal"), Text: qs.Get("q")}
		v, err := a.Admin.QueryActivity(r.Context(), q)
		if err != nil {
			a.fail(w, err)
			return
		}
		// next_before is set when the page is full, so there may be older
		// records; pass it back as before= to get them.
		names, err := a.Admin.Names(r.Context(), v)
		if err != nil {
			a.fail(w, err)
			return
		}
		out := map[string]any{"activity": v, "names": names}
		limit := n
		if limit <= 0 || limit > 500 {
			limit = 100
		}
		if len(v) == limit {
			out["next_before"] = v[len(v)-1].ID
		}
		writeJSON(w, out)
	})
	a.registerInstructionRoutes(mux)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "Unknown API route.")
	})
	mux.Handle("/", a.static())
	return a.Gate.Wrap(mux)
}

func (a *API) source(w http.ResponseWriter, r *http.Request, id string) {
	v, err := a.Admin.Source(r.Context(), id)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, map[string]any{"source": v})
}

// static serves the built UI; unknown paths get index.html (client routing).
func (a *API) static() http.Handler {
	files := http.FileServerFS(a.UI)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Method not allowed.")
			return
		}
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p != "" {
			if st, err := fs.Stat(a.UI, p); err == nil && !st.IsDir() {
				if strings.HasPrefix(p, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				files.ServeHTTP(w, r)
				return
			}
		}
		raw, err := fs.ReadFile(a.UI, "index.html")
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "ui_missing", "The UI is not built.")
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(raw)
	})
}
