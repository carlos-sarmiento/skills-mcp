// Package delivery is the agent endpoint /mcp. Each agent gets its own
// mcp.Server holding exactly its effective skills as resources; replacing
// them makes the SDK send notifications/resources/list_changed to every
// session of that agent. skills/list (SEP-2640) is answered before the SDK.
package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gopkg.in/yaml.v3"

	"github.com/carlos-sarmiento/skills-mcp/internal/engine"
	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
)

// SkillsExtension is the MCP Skills extension identifier.
const SkillsExtension = "io.modelcontextprotocol/skills"

const serverInstructions = "This server delivers the agent skills assigned to you. Your client copies them into your skills automatically; you can also list them with skills/list and read files with resources/read. To find a skill you do not have, call search_skills (descriptions only); try one with read_skill and keep it with assign_skill, each under a session grant for that one skill. Assignments are managed by the owner at https://skills.example.com."

// Identity returns the verified agent of a request ("" when absent).
type Identity func(r *http.Request) string

// Delivery serves /mcp.
type Delivery struct {
	Engine   *engine.Engine
	Identity Identity
	Granted  GrantedSkill
	HasGrant HasGrant
	Version  string
	Log      *slog.Logger

	mu       sync.Mutex
	servers  map[string]*agentServer
	sessions map[string]string // Mcp-Session-Id -> agent
}

type agentServer struct {
	srv *mcp.Server
	// uris maps each registered URI to the fingerprint of its content, so a
	// sync only re-registers what changed.
	uris map[string]string
	// instr is the last instruction set built successfully, kept so a failed
	// store read can reuse it instead of unregistering a managed agent's
	// manifest and renders. nil for a profile identity.
	instr map[string]instrRef
}

// New builds the delivery endpoint.
func New(e *engine.Engine, id Identity, version string, log *slog.Logger) *Delivery {
	return &Delivery{Engine: e, Identity: id, Version: version, Log: log, servers: map[string]*agentServer{}, sessions: map[string]string{}}
}

// URI of a file of a served skill.
func URI(s engine.Served, file string) string {
	segs := strings.Split(file, "/")
	for i, seg := range segs {
		segs[i] = url.PathEscape(seg)
	}
	return "skill://" + s.SourceID + "/" + url.PathEscape(s.Skill.Name) + "/" + strings.Join(segs, "/")
}

func (d *Delivery) server(agent string) *agentServer {
	d.mu.Lock()
	defer d.mu.Unlock()
	if a, ok := d.servers[agent]; ok {
		return a
	}
	caps := &mcp.ServerCapabilities{Resources: &mcp.ResourceCapabilities{ListChanged: true}, Tools: &mcp.ToolCapabilities{}}
	caps.AddExtension(SkillsExtension, nil)
	srv := mcp.NewServer(&mcp.Implementation{Name: "skills-mcp", Version: d.Version}, &mcp.ServerOptions{Instructions: serverInstructions, Capabilities: caps})
	registerTools(srv)
	// One template routes every parseable render URI to the reader, current or
	// not. A render is immutable (D10), so the bridge must still read r7 after
	// r8 replaced it in the listing: syncLocked replaces the registered URIs,
	// and this keeps the old ones answerable. Templates are listed under
	// resources/templates, never under resources/list, so what the bridge
	// lists stays exactly the current manifest's set. The reader re-checks
	// managed state and the digest at read time, so the template answers
	// nothing the per-URI registration would have refused.
	srv.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: instructions.RenderTemplate,
		Name:        "instruction render",
		MIMEType:    instructions.RenderMimeType,
	}, d.instructionReader(agent, instrRef{mime: instructions.RenderMimeType}))
	a := &agentServer{srv: srv, uris: map[string]string{}}
	d.servers[agent] = a
	d.syncLocked(agent, a)
	return a
}

// Notify updates the servers of agents whose set changed (engine.OnChange).
func (d *Delivery) Notify(agents []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, agent := range agents {
		if a, ok := d.servers[agent]; ok {
			d.syncLocked(agent, a)
		}
	}
}

// syncLocked replaces the agent's resources with its effective set: its
// skills' files plus, for a root identity, the instruction manifest and one
// URI per managed doc's current render. Both kinds live in the ONE want map,
// because anything absent from it is removed: a separate registry for the
// instruction resources would be wiped by the next skill change and vice
// versa. The SDK sends list_changed for each Add/Remove call batch, so a
// fingerprint change that only touches content still re-registers the URI and
// still notifies.
func (d *Delivery) syncLocked(agent string, a *agentServer) {
	want := map[string]string{}
	files := map[string]fileRef{}
	for _, s := range d.Engine.For(agent) {
		for _, f := range s.Skill.Files {
			u := URI(s, f.Path)
			// The reader is bound to the commit, so a new commit must
			// re-register even files whose content did not change.
			want[u] = s.SHA + ":" + f.SHA256
			files[u] = fileRef{served: s, path: f.Path, size: f.Size}
		}
	}
	// Instruction entries come from the store. When that read fails, the last
	// good set is kept rather than dropped: removing the manifest from a live
	// agent because of one transient query error would make the bridge see
	// "no manifest" for an agent that is still managed.
	res, err := d.instructionResources(agent)
	if err != nil {
		d.Log.Warn("instruction resources", "agent", agent, "err", err)
		res = a.instr
	} else {
		a.instr = res
	}
	for u, ref := range res {
		want[u] = ref.fingerprint
		instr := ref
		files[u] = fileRef{instr: &instr}
	}
	var gone []string
	for u := range a.uris {
		if _, ok := want[u]; !ok {
			gone = append(gone, u)
		}
	}
	if len(gone) > 0 {
		a.srv.RemoveResources(gone...)
	}
	for u, sum := range want {
		if a.uris[u] == sum {
			continue
		}
		ref := files[u]
		if ref.instr != nil {
			instr := *ref.instr
			a.srv.AddResource(&mcp.Resource{URI: u, Name: instr.name, MIMEType: instr.mime, Size: instr.size}, d.instructionReader(agent, instr))
			continue
		}
		mime := mimeFor(ref.path)
		res := &mcp.Resource{URI: u, Name: ref.served.Key() + "/" + ref.path, MIMEType: mime, Size: ref.size}
		if ref.path == "SKILL.md" {
			res.Description = ref.served.Skill.Description
		}
		a.srv.AddResource(res, d.reader(agent, ref))
	}
	a.uris = want
}

type fileRef struct {
	served engine.Served
	path   string
	size   int64
	// instr is set for an instruction resource instead of a skill file.
	instr *instrRef
}

// mimeFor is the mime type of one resource URI. The two instruction types are
// decided from the URI itself, before any extension check: the bridge reads
// contents[0].mimeType and requires exactly application/json for the manifest
// and text/markdown for a render, so nothing may ever infer them from a name.
func mimeFor(p string) string {
	if p == instructions.ManifestURI {
		return instructions.ManifestMimeType
	}
	if _, _, _, ok := instructions.ParseRenderURI(p); ok {
		return instructions.RenderMimeType
	}
	switch strings.ToLower(path.Ext(p)) {
	case ".md", ".markdown":
		return "text/markdown"
	case ".json":
		return "application/json"
	case ".yaml", ".yml":
		return "application/yaml"
	case ".py", ".sh", ".ts", ".js", ".go", ".txt", ".toml", ".css", ".html":
		return "text/plain"
	}
	return "application/octet-stream"
}

// reader serves one file, re-checking at read time that the agent still has
// the skill at the same commit (a racing change must not leak a removed skill).
func (d *Delivery) reader(agent string, ref fileRef) mcp.ResourceHandler {
	return func(_ context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		cur, ok := d.lookup(agent, ref.served.Key())
		if !ok || cur.SHA != ref.served.SHA {
			return nil, mcp.ResourceNotFoundError(req.Params.URI)
		}
		raw, err := os.ReadFile(filepath.Join(cur.Dir, filepath.FromSlash(ref.path)))
		if err != nil {
			return nil, mcp.ResourceNotFoundError(req.Params.URI)
		}
		c := &mcp.ResourceContents{URI: req.Params.URI, MIMEType: mimeFor(ref.path)}
		if isText(raw) {
			c.Text = string(raw)
		} else {
			c.Blob = raw
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{c}}, nil
	}
}

// instructionReader serves the manifest or one stored render. A render is
// addressed by its own seq and digest, so it is immutable: reading a seq that
// is no longer current returns exactly the text stored for that seq (D10). The
// read is recorded in render_reads, which is how the browser can tell whether
// the agent has picked up the current render.
func (d *Delivery) instructionReader(agent string, ref instrRef) mcp.ResourceHandler {
	return func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		text, mime, err := d.instructionContent(ctx, agent, req.Params.URI)
		if err != nil {
			d.Log.Warn("instruction resource read", "agent", agent, "uri", req.Params.URI, "err", err)
			return nil, mcp.ResourceNotFoundError(req.Params.URI)
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: req.Params.URI, MIMEType: mime, Text: text}}}, nil
	}
}

// instructionContent answers the reader for one instruction URI. It rechecks
// at read time that the doc is still managed and the seq still exists, so a
// racing unmanage or deletion cannot leak content the agent no longer gets.
func (d *Delivery) instructionContent(ctx context.Context, agent, uri string) (text, mime string, err error) {
	if uri == instructions.ManifestURI {
		docs, err := d.Engine.Store.ManagedRenders(ctx, agent)
		if err != nil {
			return "", "", err
		}
		b, err := instructions.ManifestJSON(agent, docs)
		if err != nil {
			return "", "", err
		}
		return string(b), instructions.ManifestMimeType, nil
	}
	doc, ref, _, ok := instructions.ParseRenderURI(uri)
	if !ok {
		return "", "", instructions.ErrNotFound
	}
	docs, err := d.Engine.Store.ManagedRenders(ctx, agent)
	if err != nil {
		return "", "", err
	}
	if _, ok := docs[doc]; !ok {
		return "", "", fmt.Errorf("%w: %s/%s is not managed", instructions.ErrNotFound, agent, doc)
	}
	// The digest is part of the read: a URI addresses one exact text, so a seq
	// paired with a digest that is not that render's is not found, and nothing
	// is recorded as read (the store makes both decisions in one transaction).
	body, _, err := d.Engine.Store.ReadRender(ctx, agent, doc, ref.Render, ref.Digest)
	if err != nil {
		return "", "", err
	}
	return body, instructions.RenderMimeType, nil
}

func bytesReader(b []byte) *bytes.Reader { return bytes.NewReader(b) }

func isText(b []byte) bool {
	return bytes.IndexByte(b, 0) < 0 && strings.ToValidUTF8(string(b), "\uFFFD") == string(b)
}

func (d *Delivery) lookup(agent, key string) (engine.Served, bool) {
	for _, s := range d.Engine.For(agent) {
		if s.Key() == key {
			return s, true
		}
	}
	return engine.Served{}, false
}

// SkillsList is the SEP-2640 skills/list result for an agent.
func (d *Delivery) SkillsList(agent string) (map[string]any, error) {
	skills := []map[string]any{}
	for _, s := range d.Engine.For(agent) {
		fm, err := frontMatter(filepath.Join(s.Dir, "SKILL.md"))
		if err != nil {
			d.Log.Warn("skip skill with unreadable front matter", "skill", s.Key(), "err", err)
			continue
		}
		entry := map[string]any{"uri": URI(s, "SKILL.md"), "frontmatter": fm, "resources": resources(s)}
		if problem := CheckEntry(entry); problem != "" {
			// Discovery should have caught this; never let one bad entry
			// into the list, where a strict client rejects every skill.
			d.Log.Warn("skip invalid skills/list entry", "skill", s.Key(), "problem", problem)
			continue
		}
		skills = append(skills, entry)
	}
	return map[string]any{"resultType": "complete", "skills": skills}, nil
}

func resources(s engine.Served) []map[string]any {
	res := make([]map[string]any, 0, len(s.Skill.Files))
	for _, f := range s.Skill.Files {
		res = append(res, map[string]any{"uri": URI(s, f.Path), "digest": "sha256:" + f.SHA256, "size": f.Size})
	}
	return res
}

var digestRe = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

// CheckEntry validates one skills/list entry against the SEP-2640 shape
// agent clients enforce (clients reject the entry otherwise): a SKILL.md URI
// whose last directory is the front matter name, string name and
// description, JSON-encodable front matter, and 1–512 resources with a
// sha256 digest and a non-negative size, SKILL.md among them, all under the
// skill's directory. It returns "" when the entry is valid.
func CheckEntry(entry map[string]any) string {
	uri, _ := entry["uri"].(string)
	if !strings.HasSuffix(uri, "/SKILL.md") {
		return "uri does not name SKILL.md"
	}
	fm, ok := entry["frontmatter"].(map[string]any)
	if !ok {
		return "front matter is not a mapping"
	}
	name, ok1 := fm["name"].(string)
	_, ok2 := fm["description"].(string)
	if !ok1 || !ok2 {
		return "front matter name and description must be strings"
	}
	prefix := strings.TrimSuffix(uri, "SKILL.md")
	if !strings.HasSuffix(prefix, "/"+url.PathEscape(name)+"/") {
		return "uri does not end in the front matter name"
	}
	if _, err := json.Marshal(fm); err != nil {
		return "front matter is not JSON-encodable: " + err.Error()
	}
	res, ok := entry["resources"].([]map[string]any)
	if !ok || len(res) == 0 || len(res) > 512 {
		return "resources must list 1 to 512 files"
	}
	hasSkill := false
	for _, r := range res {
		u, _ := r["uri"].(string)
		d, _ := r["digest"].(string)
		size, ok := r["size"].(int64)
		if !strings.HasPrefix(u, prefix) || len(u) == len(prefix) || !digestRe.MatchString(d) || !ok || size < 0 {
			return "resource " + u + " is malformed"
		}
		if u == uri {
			hasSkill = true
		}
	}
	if !hasSkill {
		return "resources do not include SKILL.md"
	}
	return ""
}

// frontMatter returns SKILL.md's front matter as a generic map, exactly as
// a client parsing the file will see it (clients compare the two).
func frontMatter(p string) (map[string]any, error) {
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	raw = bytes.TrimPrefix(raw, []byte("\ufeff"))
	s := string(raw)
	if !strings.HasPrefix(s, "---\n") && !strings.HasPrefix(s, "---\r\n") {
		return nil, fmt.Errorf("no front matter")
	}
	rest := s[strings.Index(s, "\n")+1:]
	end := -1
	for i := 0; i < len(rest); {
		j := strings.Index(rest[i:], "\n")
		line := rest[i:]
		if j >= 0 {
			line = rest[i : i+j]
		}
		if strings.TrimRight(line, "\r") == "---" {
			end = i
			break
		}
		if j < 0 {
			break
		}
		i += j + 1
	}
	if end < 0 {
		return nil, fmt.Errorf("unterminated front matter")
	}
	var fm map[string]any
	if err := yaml.Unmarshal([]byte(rest[:end]), &fm); err != nil {
		return nil, err
	}
	return fm, nil
}

// Handler returns the /mcp handler. It must run behind the Nebartva
// middleware so Identity resolves.
func (d *Delivery) Handler() http.Handler { return d.HandlerFor(d.Identity) }

// HandlerFor is Handler with another identity, for /mcp/p/{profile}: the
// agent's profile is an agent of its own ("<agent>@<profile>"). Sessions are
// shared and owned per identity, so a session opened on one path can't be
// used on another.
func (d *Delivery) HandlerFor(identity Identity) http.Handler {
	sdk := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		agent := identity(r)
		if agent == "" {
			return nil
		}
		d.Engine.SeeAgent(r.Context(), agent)
		return d.server(agent).srv
	}, &mcp.StreamableHTTPOptions{Logger: d.Log, DisableLocalhostProtection: true})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agent := identity(r)
		if agent == "" {
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}
		// A session belongs to the agent that opened it.
		if sid := r.Header.Get("Mcp-Session-Id"); sid != "" {
			d.mu.Lock()
			owner, ok := d.sessions[sid]
			d.mu.Unlock()
			if ok && owner != agent {
				http.Error(w, "session belongs to another agent", http.StatusForbidden)
				return
			}
		}
		if r.Method == http.MethodPost {
			body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20+1))
			if err != nil || len(body) > 1<<20 {
				http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			var msg struct {
				JSONRPC string          `json:"jsonrpc"`
				ID      json.RawMessage `json:"id"`
				Method  string          `json:"method"`
				Params  struct {
					Name      string          `json:"name"`
					Arguments json.RawMessage `json:"arguments"`
				} `json:"params"`
			}
			if json.Unmarshal(body, &msg) == nil && msg.Method == "skills/list" && msg.JSONRPC == "2.0" && len(msg.ID) > 0 {
				res, err := d.SkillsList(agent)
				w.Header().Set("Content-Type", "application/json")
				if err != nil {
					json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "error": map[string]any{"code": -32603, "message": "skills unavailable"}})
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": res})
				return
			}
			if json.Unmarshal(body, &msg) == nil && msg.Method == "tools/call" && msg.JSONRPC == "2.0" && len(msg.ID) > 0 {
				if res, ok := d.toolCall(r, agent, msg.Params.Name, msg.Params.Arguments); ok {
					w.Header().Set("Content-Type", "application/json")
					json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": res})
					return
				}
			}
		}
		sdk.ServeHTTP(&sessionRecorder{ResponseWriter: w, d: d, agent: agent}, r)
	})
}

// sessionRecorder records the session ID the SDK assigns on initialize.
type sessionRecorder struct {
	http.ResponseWriter
	d     *Delivery
	agent string
	done  bool
}

func (s *sessionRecorder) record() {
	if s.done {
		return
	}
	s.done = true
	if sid := s.Header().Get("Mcp-Session-Id"); sid != "" {
		s.d.mu.Lock()
		if _, ok := s.d.sessions[sid]; !ok {
			s.d.sessions[sid] = s.agent
		}
		s.d.mu.Unlock()
	}
}

func (s *sessionRecorder) WriteHeader(code int) { s.record(); s.ResponseWriter.WriteHeader(code) }
func (s *sessionRecorder) Write(b []byte) (int, error) {
	s.record()
	return s.ResponseWriter.Write(b)
}
func (s *sessionRecorder) Flush() {
	s.record()
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
func (s *sessionRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }
