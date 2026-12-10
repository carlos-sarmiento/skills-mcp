package delivery

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/carlos-sarmiento/skills-mcp/internal/engine"
	"github.com/carlos-sarmiento/skills-mcp/internal/gitsync"
	"github.com/carlos-sarmiento/skills-mcp/internal/secret"
	"github.com/carlos-sarmiento/skills-mcp/internal/store"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t", "GIT_CONFIG_NOSYSTEM=1", "HOME="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

const skillMD = "---\nname: alpha\ndescription: Alpha skill.\nmetadata:\n  version: 2\n---\n# Alpha\n"

func setup(t *testing.T) (*engine.Engine, *Delivery, *httptest.Server) {
	t.Helper()
	repo := t.TempDir()
	git(t, repo, "init", "-q", "-b", "main")
	os.MkdirAll(filepath.Join(repo, "alpha", "refs"), 0o755)
	os.MkdirAll(filepath.Join(repo, "beta"), 0o755)
	os.WriteFile(filepath.Join(repo, "alpha", "SKILL.md"), []byte(skillMD), 0o644)
	os.WriteFile(filepath.Join(repo, "alpha", "refs", "a b.md"), []byte("ref"), 0o644)
	os.WriteFile(filepath.Join(repo, "beta", "SKILL.md"), []byte("---\nname: beta\ndescription: Beta.\n---\n"), 0o644)
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "c")
	st, err := store.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	g, _ := gitsync.New(t.TempDir(), 30*time.Second)
	box, _ := secret.New("AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=")
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	e := &engine.Engine{Store: st, Git: g, Box: box, Log: log}
	d := New(e, func(r *http.Request) string { return r.Header.Get("X-Test-Agent") }, "test", log)
	e.OnChange = d.Notify
	ctx := context.Background()
	if err := st.AddSource(ctx, store.Source{ID: "kit", Kind: engine.KindInternal, URL: "file://" + repo, Branch: "main"}); err != nil {
		t.Fatal(err)
	}
	if res := e.Sync(ctx, "kit"); res.Err != nil {
		t.Fatal(res.Err)
	}
	if err := e.Assign(ctx, "felix", []string{"kit/alpha"}, "human:carlos"); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(d.Handler())
	t.Cleanup(srv.Close)
	return e, d, srv
}

type agentTransport struct{ agent string }

func (a agentTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("X-Test-Agent", a.agent)
	return http.DefaultTransport.RoundTrip(r)
}

func connect(t *testing.T, url, agent string, changed chan struct{}) *mcp.ClientSession {
	t.Helper()
	c := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, &mcp.ClientOptions{
		ResourceListChangedHandler: func(context.Context, *mcp.ResourceListChangedRequest) {
			select {
			case changed <- struct{}{}:
			default:
			}
		},
	})
	cs, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: url, HTTPClient: &http.Client{Transport: agentTransport{agent}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func uris(t *testing.T, cs *mcp.ClientSession) string {
	t.Helper()
	res, err := cs.ListResources(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var u []string
	for _, r := range res.Resources {
		u = append(u, r.URI)
	}
	return strings.Join(u, ",")
}

func TestPerAgentResourcesAndListChanged(t *testing.T) {
	e, _, srv := setup(t)
	ctx := context.Background()
	changed := make(chan struct{}, 4)
	felix := connect(t, srv.URL, "felix", changed)
	oli := connect(t, srv.URL, "oli", make(chan struct{}, 4))
	caps := felix.InitializeResult().Capabilities
	if caps.Resources == nil || !caps.Resources.ListChanged || caps.Extensions[SkillsExtension] == nil {
		t.Fatalf("capabilities = %+v", caps)
	}
	// D11: every root identity is served the manifest, whether or not anything
	// is managed, so the bridge can always tell the difference between "no
	// managed docs" and "not a source" (D13). Skills follow it.
	if got := uris(t, felix); got != "instructions://compose/manifest.json,skill://kit/alpha/SKILL.md,skill://kit/alpha/refs/a%20b.md" {
		t.Fatalf("felix resources = %s", got)
	}
	if got := uris(t, oli); got != "instructions://compose/manifest.json" {
		t.Fatalf("oli resources = %s, want only its own manifest", got)
	}
	read, err := felix.ReadResource(ctx, &mcp.ReadResourceParams{URI: "skill://kit/alpha/SKILL.md"})
	if err != nil || read.Contents[0].Text != skillMD {
		t.Fatalf("read = %+v %v", read, err)
	}
	if _, err := oli.ReadResource(ctx, &mcp.ReadResourceParams{URI: "skill://kit/alpha/SKILL.md"}); err == nil {
		t.Fatal("oli read felix's skill")
	}
	// Assigning a skill notifies the running session.
	for len(changed) > 0 {
		<-changed
	}
	if err := e.Assign(ctx, "felix", []string{"kit/beta"}, "human:carlos"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("no resources/list_changed after assign")
	}
	if got := uris(t, felix); !strings.Contains(got, "skill://kit/beta/SKILL.md") {
		t.Fatalf("after assign = %s", got)
	}
	// Unassigning removes it, and reading it fails.
	e.Unassign(ctx, "felix", []string{"kit/alpha"}, "human:carlos")
	if got := uris(t, felix); strings.Contains(got, "alpha") {
		t.Fatalf("after unassign = %s", got)
	}
	if _, err := felix.ReadResource(ctx, &mcp.ReadResourceParams{URI: "skill://kit/alpha/SKILL.md"}); err == nil {
		t.Fatal("unassigned skill still readable")
	}
}

// A profile ("<agent>@<profile>", from /mcp/p/{profile}) gets only its own
// assignments, and a session can't move between the agent and its profile.
func TestProfileIsItsOwnAgent(t *testing.T) {
	e, d, _ := setup(t)
	ctx := context.Background()
	if err := e.Assign(ctx, "felix@reviews", []string{"kit/beta"}, "human:carlos"); err != nil {
		t.Fatal(err)
	}
	prof := httptest.NewServer(d.HandlerFor(func(r *http.Request) string {
		if a := r.Header.Get("X-Test-Agent"); a != "" {
			return a + "@reviews"
		}
		return ""
	}))
	t.Cleanup(prof.Close)
	main := httptest.NewServer(d.Handler())
	t.Cleanup(main.Close)
	if got := uris(t, connect(t, prof.URL, "felix", make(chan struct{}, 4))); got != "skill://kit/beta/SKILL.md" {
		t.Fatalf("profile resources = %s", got)
	}
	cs := connect(t, main.URL, "felix", make(chan struct{}, 4))
	if got := uris(t, cs); strings.Contains(got, "beta") || !strings.Contains(got, "alpha") {
		t.Fatalf("main resources = %s", got)
	}
	// Replaying the main session's ID on the profile path is refused.
	req, _ := http.NewRequest("POST", prof.URL, strings.NewReader(`{"jsonrpc":"2.0","id":9,"method":"resources/list"}`))
	req.Header.Set("X-Test-Agent", "felix")
	req.Header.Set("Mcp-Session-Id", cs.ID())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cross-path session = HTTP %d", resp.StatusCode)
	}
}

func TestUnchangedFileReadableAfterNewCommit(t *testing.T) {
	e, _, srv := setup(t)
	ctx := context.Background()
	cs := connect(t, srv.URL, "felix", make(chan struct{}, 4))
	src, err := e.Store.GetSource(ctx, "kit")
	if err != nil {
		t.Fatal(err)
	}
	repo := strings.TrimPrefix(src.URL, "file://")
	os.WriteFile(filepath.Join(repo, "beta", "SKILL.md"), []byte("---\nname: beta\ndescription: Beta two.\n---\n"), 0o644)
	git(t, repo, "commit", "-qam", "only beta changes")
	if res := e.Sync(ctx, "kit"); res.Err != nil {
		t.Fatal(res.Err)
	}
	read, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: "skill://kit/alpha/SKILL.md"})
	if err != nil || read.Contents[0].Text != skillMD {
		t.Fatalf("unchanged file after new commit: %+v %v", read, err)
	}
}

func rpc(t *testing.T, url, agent, body string) map[string]any {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if agent != "" {
		req.Header.Set("X-Test-Agent", agent)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out := map[string]any{}
	json.NewDecoder(resp.Body).Decode(&out)
	out["_status"] = resp.StatusCode
	return out
}

func TestSkillsList(t *testing.T) {
	_, _, srv := setup(t)
	out := rpc(t, srv.URL, "felix", `{"jsonrpc":"2.0","id":1,"method":"skills/list","params":{}}`)
	skills := out["result"].(map[string]any)["skills"].([]any)
	if len(skills) != 1 {
		t.Fatalf("skills = %+v", out)
	}
	s := skills[0].(map[string]any)
	if s["uri"] != "skill://kit/alpha/SKILL.md" {
		t.Fatalf("uri = %v", s["uri"])
	}
	fm := s["frontmatter"].(map[string]any)
	if fm["name"] != "alpha" || fm["metadata"].(map[string]any)["version"].(float64) != 2 {
		t.Fatalf("frontmatter = %+v (must be the full parsed map)", fm)
	}
	sum := sha256.Sum256([]byte(skillMD))
	res := s["resources"].([]any)
	first := res[0].(map[string]any)
	if first["digest"] != "sha256:"+hex.EncodeToString(sum[:]) || first["size"].(float64) != float64(len(skillMD)) {
		t.Fatalf("resource = %+v", first)
	}
	if out := rpc(t, srv.URL, "oli", `{"jsonrpc":"2.0","id":1,"method":"skills/list"}`); len(out["result"].(map[string]any)["skills"].([]any)) != 0 {
		t.Fatal("oli got felix's skills")
	}
	if out := rpc(t, srv.URL, "", `{"jsonrpc":"2.0","id":1,"method":"skills/list"}`); out["_status"] != 401 {
		t.Fatalf("anonymous status = %v", out["_status"])
	}
}

func TestCheckEntry(t *testing.T) {
	dig := "sha256:" + strings.Repeat("a", 64)
	good := func() map[string]any {
		return map[string]any{
			"uri":         "skill://kit/alpha/SKILL.md",
			"frontmatter": map[string]any{"name": "alpha", "description": "d"},
			"resources": []map[string]any{
				{"uri": "skill://kit/alpha/SKILL.md", "digest": dig, "size": int64(3)},
				{"uri": "skill://kit/alpha/ref/x.md", "digest": dig, "size": int64(0)},
			},
		}
	}
	if p := CheckEntry(good()); p != "" {
		t.Fatalf("good entry: %s", p)
	}
	cases := map[string]func(m map[string]any){
		"no resources":     func(m map[string]any) { delete(m, "resources") },
		"empty resources":  func(m map[string]any) { m["resources"] = []map[string]any{} },
		"no SKILL.md":      func(m map[string]any) { m["resources"] = m["resources"].([]map[string]any)[1:] },
		"bad digest":       func(m map[string]any) { m["resources"].([]map[string]any)[0]["digest"] = "md5:x" },
		"negative size":    func(m map[string]any) { m["resources"].([]map[string]any)[0]["size"] = int64(-1) },
		"escapes dir":      func(m map[string]any) { m["resources"].([]map[string]any)[1]["uri"] = "skill://kit/beta/x.md" },
		"name mismatch":    func(m map[string]any) { m["frontmatter"].(map[string]any)["name"] = "beta" },
		"numeric desc":     func(m map[string]any) { m["frontmatter"].(map[string]any)["description"] = 3 },
		"unencodable":      func(m map[string]any) { m["frontmatter"].(map[string]any)["x"] = math.NaN() },
		"uri not SKILL.md": func(m map[string]any) { m["uri"] = "skill://kit/alpha/README.md" },
	}
	for name, mut := range cases {
		m := good()
		mut(m)
		if CheckEntry(m) == "" {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestFrontMatterParse(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "SKILL.md")
	os.WriteFile(p, []byte("---\r\nname: a\r\ndescription: b\r\n---\r\nbody --- here\n"), 0o644)
	fm, err := frontMatter(p)
	if err != nil || fm["name"] != "a" || fm["description"] != "b" {
		t.Fatalf("crlf = %+v %v", fm, err)
	}
	os.WriteFile(p, []byte("---\nname: a\n"), 0o644)
	if _, err := frontMatter(p); err == nil {
		t.Fatal("unterminated accepted")
	}
}
