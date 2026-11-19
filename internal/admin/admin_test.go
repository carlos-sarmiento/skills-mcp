package admin

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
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

func write(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, rel)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func skill(n string) string { return "---\nname: " + n + "\ndescription: " + n + ".\n---\n" }

// kitRepo mirrors example/agent-skills: category folders and packages/.
func kitRepo(t *testing.T) string {
	repo := t.TempDir()
	git(t, repo, "init", "-q", "-b", "main")
	write(t, repo, "dev/co-development/SKILL.md", skill("co-development"))
	write(t, repo, "dev/forgejo-ci/SKILL.md", skill("forgejo-ci"))
	write(t, repo, "base/memory/SKILL.md", skill("memory"))
	write(t, repo, "packages/agent-baseline.yaml", "install:\n  - source: ssh://git@git.example.com/example/agent-skills.git//base\n    ref: main\n    skills: [memory]\n")
	write(t, repo, "packages/felix.yaml", "includes:\n  - ./agent-baseline.yaml\ninstall:\n  - source: ssh://git@git.example.com/example/vault-broker.git//.agents/skills/vault-broker\n    ref: main\n    skills: [vault-broker]\n  - source: ssh://git@git.example.com/example/agent-skills.git//dev\n    ref: main\n    skills: [co-development, forgejo-ci, gone-skill]\n")
	write(t, repo, "packages/viola.yaml", "includes:\n  - ./agent-baseline.yaml\n")
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-qm", "c")
	return repo
}

func TestAdminToolsEndToEnd(t *testing.T) {
	ctx := context.Background()
	repo := kitRepo(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	g, _ := gitsync.New(t.TempDir(), 30*time.Second)
	box, _ := secret.New("AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=")
	e := &engine.Engine{Store: st, Git: g, Box: box, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	// The kit source URL is the https form; packages use ssh URLs.
	if err := st.AddSource(ctx, store.Source{ID: "kit", Kind: engine.KindInternal, URL: "file://" + repo, Branch: "main"}); err != nil {
		t.Fatal(err)
	}
	e.Sync(ctx, "kit")
	if err := st.UpdateSource(ctx, store.Source{ID: "kit", URL: "https://git.example.com/example/agent-skills.git", Branch: "main"}, false); err != nil {
		t.Fatal(err)
	}
	svc := &Service{Engine: e, Store: st}
	srv := NewServer(svc, func(context.Context) string { return "agent:felix" }, "test")
	ct, stt := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, stt, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	call := func(name string, args map[string]any) (map[string]any, bool) {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out := map[string]any{}
		if b, _ := json.Marshal(res.StructuredContent); len(b) > 0 {
			json.Unmarshal(b, &out)
		}
		if out == nil {
			out = map[string]any{}
		}
		if res.IsError && len(res.Content) > 0 {
			out["_error"] = res.Content[0].(*mcp.TextContent).Text
		}
		return out, res.IsError
	}

	tl, err := cs.ListTools(ctx, nil)
	if err != nil || len(tl.Tools) != 18 {
		t.Fatalf("tools = %d %v", len(tl.Tools), err)
	}
	dry, isErr := call("import_kit_packages", map[string]any{"id": "kit", "dry_run": true})
	if isErr {
		t.Fatalf("dry run: %v", dry["_error"])
	}
	agents := dry["agents"].(map[string]any)
	if _, ok := agents["agent-baseline"]; ok {
		t.Fatal("included package treated as an agent")
	}
	felix, _ := json.Marshal(agents["felix"])
	if string(felix) != `["kit/co-development","kit/forgejo-ci","kit/memory"]` {
		t.Fatalf("felix = %s", felix)
	}
	viola, _ := json.Marshal(agents["viola"])
	if string(viola) != `["kit/memory"]` {
		t.Fatalf("viola = %s", viola)
	}
	if sk, _ := json.Marshal(dry["skipped"]); !strings.Contains(string(sk), "vault-broker") {
		t.Fatalf("skipped = %s", sk)
	}
	if m, _ := json.Marshal(dry["missing"]); string(m) != `["gone-skill"]` {
		t.Fatalf("missing = %s", m)
	}
	if as, _ := st.Assignments(ctx, ""); len(as) != 0 {
		t.Fatal("dry run assigned")
	}
	if out, isErr := call("import_kit_packages", map[string]any{"id": "kit"}); isErr {
		t.Fatalf("import: %v", out["_error"])
	}
	if got := len(e.For("felix")); got != 3 {
		t.Fatalf("felix served %d", got)
	}
	out, _ := call("get_agent_skills", map[string]any{"agent": "viola"})
	if served, _ := json.Marshal(out["served"]); string(served) != `["kit/memory"]` {
		t.Fatalf("viola served = %s", served)
	}
	if out, isErr := call("unassign_skills", map[string]any{"agent": "felix", "skills": []string{"kit/memory"}}); isErr {
		t.Fatal(out["_error"])
	}
	if got := len(e.For("felix")); got != 2 {
		t.Fatalf("after unassign %d", got)
	}
	// Caller errors come back as tool errors with a useful message.
	out, isErr = call("assign_skills", map[string]any{"agent": "felix", "skills": []string{"nope"}})
	if !isErr || !strings.Contains(out["_error"].(string), "<source>/<name>") {
		t.Fatalf("bad key = %v %v", isErr, out)
	}
	out, isErr = call("add_source", map[string]any{"id": "x", "kind": "github", "url": "https://evil.example/a/b.git", "branch": "main"})
	if !isErr {
		t.Fatal("bad github url accepted")
	}
	act, _ := call("recent_activity", map[string]any{})
	if b, _ := json.Marshal(act); !strings.Contains(string(b), "agent:felix") || !strings.Contains(string(b), "import_kit_packages") {
		t.Fatalf("activity = %s", b)
	}
	m, _ := call("list_skills", map[string]any{})
	if b, _ := json.Marshal(m["skills"]); strings.Count(string(b), "\"key\"") != 3 {
		t.Fatalf("matrix skills = %s", b)
	}
}
