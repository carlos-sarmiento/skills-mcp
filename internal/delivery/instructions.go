package delivery

import (
	"context"
	"strconv"
	"strings"

	"github.com/carlos-sarmiento/skills-mcp/internal/instructions"
)

// instrRef is one instruction resource: what it is called, how big it is,
// what to compare to decide whether it changed, and its own mime type. The
// manifest and every render share this shape so syncLocked can treat all
// resources as entries of one want map.
type instrRef struct {
	name        string
	mime        string
	size        int64
	fingerprint string
}

// instructionResources returns the instruction resources a given identity
// should currently be served, keyed by URI, each with the fingerprint that
// identifies its exact content.
//
//   - the manifest, fingerprinted by sha256 over its JSON;
//   - one URI per managed doc's current render, fingerprinted "seq:digest".
//
// A profile identity ("<agent>@<profile>", served on /mcp/p/{profile}) gets
// none: compositions belong to the root agent, and a profile that could
// read or rewrite them would rewrite its parent's files.
func (d *Delivery) instructionResources(agent string) (map[string]instrRef, error) {
	if IsProfile(agent) {
		return nil, nil
	}
	// syncLocked is called from OnChange and from the HTTP path without a request
	// context that outlives the call, so the read uses a background context: the
	// fingerprint must not depend on a request already being cancelled.
	docs, err := d.Engine.Store.ManagedRenders(context.Background(), agent)
	if err != nil {
		return nil, err
	}
	b, err := instructions.ManifestJSON(agent, docs)
	if err != nil {
		return nil, err
	}
	out := map[string]instrRef{
		instructions.ManifestURI: {
			name:        "instructions/manifest.json",
			mime:        instructions.ManifestMimeType,
			size:        int64(len(b)),
			fingerprint: "sha256:" + instructions.ManifestFingerprint(b),
		},
	}
	for doc, ref := range docs {
		uri := instructions.RenderURI(doc, ref)
		out[uri] = instrRef{
			name:        "instructions/" + doc + "/" + instructions.FileOf(doc),
			mime:        instructions.RenderMimeType,
			fingerprint: renderFingerprint(ref),
		}
	}
	return out, nil
}

// renderFingerprint identifies one render's exact content: a new render of the
// same size and digest never happens (a render row is appended only when the body changed),
// so "seq:digest" is enough to decide whether the resource must be re-registered.
func renderFingerprint(ref instructions.RenderRef) string {
	return strconv.Itoa(ref.Render) + ":" + ref.Digest
}

// NotifyInstructions re-registers the resources of agents whose composed
// instructions changed. Every instruction mutation calls it after its commit,
// with the agents of MutationResult.Changed plus the agent whose managed set
// changed; the browser API calls the same hook. An agent with no live
// server is skipped: the next session builds its set from the database.
func (d *Delivery) NotifyInstructions(agents ...string) {
	if len(agents) == 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	seen := map[string]bool{}
	for _, agent := range agents {
		if agent == "" || seen[agent] {
			continue
		}
		seen[agent] = true
		if a, ok := d.servers[agent]; ok {
			d.syncLocked(agent, a)
		}
	}
}

// IsProfile reports whether an identity is a profile of an agent rather than a
// root agent. Profiles are "<agent>@<profile>" and come from
// /mcp/p/{profile}; no agent id may hold an "@".
func IsProfile(identity string) bool {
	return strings.Contains(identity, "@")
}
