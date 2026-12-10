package instructions

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// The composed instruction documents reach an agent's container as MCP
// resources on /mcp (the client bridge contract). The bridge
// reads the manifest first, then one render URI per managed doc, and checks
// that each render's line 1 names the agent, doc, seq and digest the manifest
// promised. The URIs and mime types below ARE that contract: the client bridge is
// merged and deployed-pending, so they cannot change.
const (
	// ManifestScheme is the scheme of every instruction resource. The Ilekun
	// gateway may prefix what a client sees with "<alias>+"; skills-mcp itself
	// always registers and serves the unprefixed URI.
	ManifestScheme = "instructions"
	// ManifestURI is the one manifest resource every root identity is served.
	ManifestURI = "instructions://compose/manifest.json"
	// ManifestMimeType is its exact mime type; the bridge refuses anything else.
	ManifestMimeType = "application/json"
	// RenderMimeType is the mime type of every render resource.
	RenderMimeType = "text/markdown"
	// ManifestVersion is the manifest's "v".
	ManifestVersion = 1
)

// FileOf maps a doc to the file name its render is delivered as, which is
// also the last segment of its resource URI. "" means not a doc.
func FileOf(doc string) string {
	switch doc {
	case DocAgents:
		return "AGENTS.md"
	case DocSoul:
		return "SOUL.md"
	case DocIdentity:
		return "IDENTITY.md"
	case DocUser:
		return "USER.md"
	}
	return ""
}

// RenderTemplate is a URI template covering every render URI. The delivery
// server registers it once per agent, so a render stays readable after a newer
// one replaced its registered URI: sync replaces the listing, the template
// keeps the old seqs answerable, and resources/list still shows only the
// current set.
const RenderTemplate = ManifestScheme + "://compose/{doc}/{ver}/{file}"

// RenderRef is one doc's entry in the manifest, and the pair a render URI is
// built from.
type RenderRef struct {
	Render int    `json:"render"`
	Digest string `json:"digest"`
}

// RenderURI is the URI of one stored render:
// instructions://compose/<doc>/r<seq>-<digest>/<FILE>. The seq and the digest
// are part of the URI, so an old render keeps its own URI and its own text
// forever (D10).
func RenderURI(doc string, ref RenderRef) string {
	return fmt.Sprintf("%s://compose/%s/r%d-%s/%s", ManifestScheme, doc, ref.Render, ref.Digest, FileOf(doc))
}

// ParseRenderURI splits a render URI back into its parts, so a reader can
// serve exactly the seq it was addressed to. It is the exact inverse of
// RenderURI: anything RenderURI could have produced parses, and nothing else
// does, so a stray seq form can never name a render that does not exist.
func ParseRenderURI(uri string) (string, RenderRef, string, bool) {
	rest, ok := strings.CutPrefix(uri, ManifestScheme+"://compose/")
	if !ok {
		return "", RenderRef{}, "", false
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 3 {
		return "", RenderRef{}, "", false
	}
	doc, ver, file := parts[0], parts[1], parts[2]
	if !IsDoc(doc) || FileOf(doc) != file {
		return "", RenderRef{}, "", false
	}
	seqText, digest, ok := strings.Cut(strings.TrimPrefix(ver, "r"), "-")
	if !ok || ver == "" || ver[0] != 'r' || len(digest) != 16 {
		return "", RenderRef{}, "", false
	}
	// Atoi alone would accept "+7" and "007", whose URIs RenderURI would never
	// have written; require the digits to be the canonical form of the number.
	seq, err := strconv.Atoi(seqText)
	if err != nil || seq < 1 || strconv.Itoa(seq) != seqText {
		return "", RenderRef{}, "", false
	}
	for _, c := range []byte(digest) {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return "", RenderRef{}, "", false
		}
	}
	return doc, RenderRef{Render: seq, Digest: digest}, file, true
}

// Manifest is the JSON served at ManifestURI. Docs holds only managed docs
// (D24): an unmanaged doc is absent, which is how the bridge learns to stop
// delivering its file (D13).
type Manifest struct {
	V     int                  `json:"v"`
	Agent string               `json:"agent"`
	Docs  map[string]RenderRef `json:"docs"`
}

// ManifestJSON renders the manifest. encoding/json sorts map keys, so the
// bytes for a given set of docs are always the same and their sha256 is a
// usable fingerprint.
func ManifestJSON(agent string, docs map[string]RenderRef) ([]byte, error) {
	if docs == nil {
		docs = map[string]RenderRef{}
	}
	return json.Marshal(Manifest{V: ManifestVersion, Agent: agent, Docs: docs})
}

// ManifestFingerprint is sha256 over the manifest's JSON: what the delivery
// layer compares to decide whether the resource must be re-registered.
func ManifestFingerprint(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
