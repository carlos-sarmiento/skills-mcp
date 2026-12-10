// Command skills-mcp serves agent skills from git repositories over MCP.
package main

import (
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	nr "github.com/carlos-sarmiento/nebartva/go/nebartvaresource"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/carlos-sarmiento/skills-mcp/internal/admin"
	"github.com/carlos-sarmiento/skills-mcp/internal/auth"
	"github.com/carlos-sarmiento/skills-mcp/internal/config"
	"github.com/carlos-sarmiento/skills-mcp/internal/delivery"
	"github.com/carlos-sarmiento/skills-mcp/internal/engine"
	"github.com/carlos-sarmiento/skills-mcp/internal/gitsync"
	"github.com/carlos-sarmiento/skills-mcp/internal/herald"
	"github.com/carlos-sarmiento/skills-mcp/internal/scan"
	"github.com/carlos-sarmiento/skills-mcp/internal/secret"
	"github.com/carlos-sarmiento/skills-mcp/internal/store"
	"github.com/carlos-sarmiento/skills-mcp/internal/webapi"
	"github.com/carlos-sarmiento/skills-mcp/web"
)

var version = "dev"

func main() {
	configPath := flag.String("config", "", "path to the Kalip-rendered config file")
	flag.Parse()
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	if err := run(*configPath, log); err != nil {
		log.Error("skills-mcp stopped", "err", err)
		os.Exit(1)
	}
}

func run(configPath string, log *slog.Logger) error {
	if configPath == "" {
		return errors.New("-config is required")
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(cfg.DataDir, "skills-mcp.db"))
	if err != nil {
		return err
	}
	defer st.Close()
	g, err := gitsync.New(cfg.CacheDir, 2*time.Minute)
	if err != nil {
		return err
	}
	box, err := secret.New(cfg.TokenKey)
	if err != nil {
		return err
	}
	csrfKey, _ := base64.StdEncoding.DecodeString(cfg.CSRFKey)
	hc := &herald.Client{BaseURL: cfg.Herald.BaseURL, Token: cfg.Herald.Token, HTTP: &http.Client{Timeout: 15 * time.Second}, Store: st, Log: log}

	eng := &engine.Engine{
		Store: st, Git: g, Box: box, Log: log,
		Scanner:   scan.New(cfg.Scan.BaseURL, cfg.Scan.APIKey, cfg.Scan.Model, cfg.Scan.Timeout.Duration),
		ScanModel: cfg.Scan.Model, Publisher: hc, InternalHosts: cfg.InternalHosts,
		PollEvery: map[string]time.Duration{engine.KindInternal: cfg.Poll.Internal.Duration, engine.KindGitHub: cfg.Poll.GitHub.Duration},
	}
	deliv := delivery.New(eng, auth.Agent, version, log)
	deliv.Granted = auth.GrantedSkill
	eng.OnChange = deliv.Notify
	svc := &admin.Service{Engine: eng, Store: st}

	authorizer := nr.NewAuthorizer(cfg.Nebartva)
	policy, err := auth.ValidationPolicy(func(ctx context.Context, key string) (string, bool, error) {
		sv, ok, err := eng.Servable(ctx, key)
		if errors.Is(err, engine.ErrInvalid) {
			return "", false, nil
		}
		return sv.Skill.Description, ok, err
	})
	if err != nil {
		return err
	}
	adminSrv := admin.NewServer(svc, func(ctx context.Context) string {
		v, ok := nr.VerifiedFrom(ctx)
		if !ok {
			return "agent:unknown"
		}
		return "agent:" + v.AgentID()
	}, version)
	adminHTTP := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return adminSrv }, &mcp.StreamableHTTPOptions{Logger: log, DisableLocalhostProtection: true})

	ui, err := fs.Sub(web.Dist, "dist")
	if err != nil {
		return err
	}
	browser := &webapi.API{Admin: svc, UI: ui, Log: log, Notify: deliv.Notify, Gate: &webapi.Gate{
		Issuer: cfg.Browser.Issuer, Origin: cfg.CanonicalOrigin(),
		Proxies: cfg.TrustedProxies(), AllowedGroups: cfg.Browser.AllowedGroups, CSRFKey: csrfKey,
		InstructionAdmins: instructionAdmins(cfg.Browser.InstructionAdmins),
	}}

	mux := http.NewServeMux()
	mcpMounts(mux, authorizer, deliv, adminHTTP)
	nr.RegisterCallbacks(mux, cfg.Nebartva, policy, nil)
	health := func(w http.ResponseWriter, r *http.Request) {
		if err := st.Ping(r.Context()); err != nil {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok\n"))
	}
	mux.HandleFunc("GET /healthz", health)
	mux.HandleFunc("GET /readyz", health)
	mux.Handle("/", browser.Handler())

	eng.Start(ctx)
	go hc.Run(ctx)

	srv := &http.Server{Addr: cfg.Listen, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("skills-mcp started", "version", version, "listen", cfg.Listen)
	select {
	case <-ctx.Done():
	case err = <-errc:
		err = fmt.Errorf("http: %w", err)
	}
	shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	srv.Shutdown(shut)
	return err
}

// acceptStreamable lets clients that send no Accept header use the
// streamable transport (the SDK insists on both types).
// instructionAdmins maps the config allow list (D25) onto the gate's type.
func instructionAdmins(in []config.InstructionAdmin) []webapi.InstructionAdmin {
	out := make([]webapi.InstructionAdmin, 0, len(in))
	for _, a := range in {
		out = append(out, webapi.InstructionAdmin{Issuer: a.Issuer, Subject: a.Subject})
	}
	return out
}

func acceptStreamable(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if a := strings.TrimSpace(r.Header.Get("Accept")); a == "" || a == "*/*" {
			r.Header.Set("Accept", "application/json, text/event-stream")
		}
		next.ServeHTTP(w, r)
	})
}

// mcpMounts registers the three MCP surfaces on mux, each behind the
// Nebartva middleware. Every surface names its own path in the discovery
// options, so the package's 1.4.0 service-identity refusal covers all three
// and not only the default /mcp (see auth.DiscoveryOptions).
//
// Each surface's streamable handler is built exactly once here. A streamable
// MCP transport is stateful (it owns the session map that turns an
// Mcp-Session-Id into a live session), so constructing it per request would
// hand every request a fresh map: initialize would succeed and the very next
// call would answer 404 session not found. Only the middleware, which is
// stateless, varies per request on the profile surface, because its path (and
// therefore the refusal) depends on the profile the request carries.
func mcpMounts(mux *http.ServeMux, authorizer *nr.Authorizer, deliv *delivery.Delivery, adminHTTP http.Handler) {
	middleware := func(resolve nr.Resolver, paths ...string) func(http.Handler) http.Handler {
		return nr.Middleware(authorizer, nr.MiddlewareOptions{
			Resolve: resolve, RejectOtherCredentials: true, Render: nr.JSONRPCRenderer,
			Discovery: auth.DiscoveryOptions(paths...),
		})
	}
	deliveryHandler := acceptStreamable(deliv.Handler())
	profileHandler := acceptStreamable(deliv.HandlerFor(auth.ProfileAgent))
	mux.Handle("/mcp", middleware(auth.DeliveryRoute)(deliveryHandler))
	// A profile of an agent ("<agent>@<profile>", Ilekun per_profile
	// isolation) is its own agent here, sharing servers and sessions. The
	// path matches exactly, so the middleware is built per request with the
	// path this request actually carries.
	mux.Handle("/mcp/p/{profile}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		middleware(auth.DeliveryRoute, "/mcp/p/"+r.PathValue("profile"))(profileHandler).ServeHTTP(w, r)
	}))
	mux.Handle("/mcp/admin", middleware(auth.AdminRoute, "/mcp/admin")(acceptStreamable(adminHTTP)))
}
