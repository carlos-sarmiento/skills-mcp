# Browser API

The admin UI calls these routes on the same origin. skills-mcp has no login
of its own: a forward-auth gateway (Authelia, Authentik, oauth2-proxy, ...)
signs the person in and sets identity headers, which skills-mcp trusts only
when the request's socket peer is one of `browser.trusted_proxy_ips`.

| Setting                            | Default         | Meaning                                              |
| ---------------------------------- | --------------- | ---------------------------------------------------- |
| `browser.headers.user`             | `Remote-User`   | Required, exactly once: the audit subject            |
| `browser.headers.groups`           | `Remote-Groups` | Required, exactly once: the caller's groups          |
| `browser.headers.group_separator`  | `,`             | One of `,` `\|` `;` or a space                       |
| `browser.headers.email`            | `Remote-Email`  | Optional; `none` turns it off                        |
| `browser.headers.name`             | `Remote-Name`   | Optional display name; `none` turns it off           |

The caller must be in at least one of `browser.allowed_groups`. The audit
log records `human:<subject>`. Every response has `Cache-Control: no-store`.

The gateway must overwrite or strip client-supplied copies of every
configured header before it forwards a request, and the listener must not be
reachable except through it. A request that carries `Authorization`,
`Agent-Session` or `Nebartva-Request` is refused here: the browser surface is
for people only. Agents use `/mcp` and `/mcp/admin` with Nebartva
attestations, so `/mcp*` and `/.well-known/nebartva/` must bypass the
gateway's login (the gateway should still strip identity headers there; those
routes never read them).

Writes (POST, PUT, DELETE) need `Origin: https://skills.example.com` and the
header `X-Skills-CSRF` with the token from `GET /api/session`. Fetch it once
when the app loads and again after a 403 `csrf_failed`. Never retry a failed
write automatically.

Errors are `{"error":{"code":"…","message":"…"}}`. `message` is written for
people and can be shown as is. Codes: `invalid` (400), `not_found` (404),
`authentication_required` (401), `group_not_allowed` (403), `csrf_failed`
(403), `timeout` (504), `internal` (500). The composed-instruction routes add `conflict` (409, and its body is not an
envelope, see below), `shrink` (409), `referenced` (409), `segment_archived`
(409), `empty_composition` (409), `instruction_history` (409), `limit` (422)
and `instruction_admin_required` (403).

Times are RFC 3339 strings; the zero time `0001-01-01T00:00:00Z` means never.

## Routes

| Method | Path                                      | Body                                            | Answer                                        |
| ------ | ----------------------------------------- | ----------------------------------------------- | --------------------------------------------- |
| GET    | `/api/session`                            |                                                 | `{subject, name, csrf}`                       |
| GET    | `/api/sources`                            |                                                 | `{sources: Source[]}`                         |
| POST   | `/api/sources`                            | `SourceInput`                                   | `{source: Source}`                            |
| GET    | `/api/sources/{id}`                       |                                                 | `{source: Source}`                            |
| PUT    | `/api/sources/{id}`                       | `SourceInput` (no `kind`; omit `token` to keep) | `{source: Source}`                            |
| DELETE | `/api/sources/{id}`                       |                                                 | 204                                           |
| POST   | `/api/sources/{id}/refresh`               | `{}`                                            | `{source: Source}` (waits)                    |
| POST   | `/api/refresh`                            | `{}`                                            | `{sources: Source[]}` (waits)                 |
| POST   | `/api/sources/{id}/approve`               | `{commit}` (full head SHA)                      | `{source: Source}`                            |
| POST   | `/api/sources/{id}/rescan`                | `{}`                                            | `{source: Source}` (waits)                    |
| GET    | `/api/matrix`                             |                                                 | `Matrix`                                      |
| GET    | `/api/skills/{source}/{name}/file?path=…` |                                                 | `File` (path defaults to SKILL.md)            |
| GET    | `/api/agents`                             |                                                 | `{agents: Agent[]}`                           |
| POST   | `/api/agents`                             | `{id}`                                          | 204                                           |
| DELETE | `/api/agents/{id}`                        |                                                 | 204                                           |
| POST   | `/api/agents/{id}/assign`                 | `{skills: string[]}`                            | 204                                           |
| POST   | `/api/agents/{id}/unassign`               | `{skills: string[]}`                            | 204                                           |
| GET    | `/api/activity?limit=100`                 |                                                 | `{activity: Activity[], next_before?, names}` |

## Composed instruction routes

Every route in this section is limited to members of
`browser.instruction_admin_groups`. Access is by gateway group, never by
subject. A person in `browser.allowed_groups` who is in none of the
instruction admin groups gets 403 `instruction_admin_required`, even on a
`GET`. A write without a valid `X-Skills-CSRF` gets 403 `csrf_failed`
first, whatever the caller.

The list is required, and startup fails when it is missing or empty.

`?limit=` and `?cursor=` page the lists: limit defaults to 50 and caps at 200,
the cursor is opaque, and `next_cursor` is present while more remains. A bad
limit or cursor is 400 `invalid`, never a silent default.

| Method | Path                                                       | Body                                                         | Answer                                                       |
| ------ | ---------------------------------------------------------- | ------------------------------------------------------------ | ------------------------------------------------------------ |
| GET    | `/api/instructions/config`                                 |                                                              | `InstructionConfig`                                          |
| GET    | `/api/segments?limit=&cursor=`                             |                                                              | `{items: SegmentRow[], next_cursor?}`                        |
| POST   | `/api/segments`                                            | `{id,title,body}`                                            | `Mutation`                                                   |
| GET    | `/api/segments/{id}`                                       |                                                              | `SegmentDetail`                                              |
| GET    | `/api/segments/{id}/revisions/{rev}`                       |                                                              | `{segment_id, rev, body, author, promoted_from, created_at}` |
| PUT    | `/api/segments/{id}`                                       | `{expected_rev,title,body}`                                  | `Mutation`                                                   |
| POST   | `/api/segments/{id}/archive` and `/unarchive`              | `{expected_rev}`                                             | `Mutation`                                                   |
| POST   | `/api/segments/{id}/promote`                               | `{segment,agent,doc,expected_comp_rev,expected_segment_rev}` | `Mutation`                                                   |
| POST   | `/api/instructions/preview`                                | `{agent,doc,items}`                                          | `PreviewResult`                                              |
| GET    | `/api/compositions/{agent}/{doc}`                          |                                                              | `Composition`                                                |
| PUT    | `/api/compositions/{agent}/{doc}`                          | `{expected_comp_rev,items,note}`                             | `Mutation`                                                   |
| POST   | `/api/compositions/{agent}/{doc}/import`                   | `{text}`                                                     | `Mutation`                                                   |
| POST   | `/api/compositions/{agent}/{doc}/managed`                  | `{managed,expected_comp_rev}`                                | `Mutation`                                                   |
| POST   | `/api/compositions/{agent}/{doc}/block-to-segment`         | `{expected_comp_rev,block_id,segment_id,title}`              | `Mutation`                                                   |
| POST   | `/api/compositions/{agent}/{doc}/discard-override`         | `{expected_comp_rev,segment}`                                | `Mutation`                                                   |
| POST   | `/api/compositions/{agent}/{doc}/revert`                   | `{expected_comp_rev,to_rev,note?}`                           | `Mutation`                                                   |
| GET    | `/api/compositions/{agent}/{doc}/revisions?limit=&cursor=` |                                                              | `{items: RevisionRow[], next_cursor?}`                       |
| GET    | `/api/compositions/{agent}/{doc}/renders?limit=&cursor=`   |                                                              | `{items: RenderHead[], next_cursor?}`                        |
| GET    | `/api/compositions/{agent}/{doc}/diff?from=&to=`           |                                                              | `{diff: Diff, from_render: RenderRow, to_render: RenderRow}` |
| POST   | `/api/compositions/{agent}/{doc}/revisions/{rev}/review`   | `{}`                                                         | `{agent,doc,rev,reviewed:true}`                              |
| GET    | `/api/instructions/review?limit=&cursor=`                  |                                                              | `{revisions: ReviewEntry[], next_cursor?, count}`            |
| GET    | `/api/instructions/status?limit=&cursor=`                  |                                                              | `{items: StatusRow[], next_cursor?}`                         |
| GET    | `/api/instructions/candidates?doc=agents&limit=&cursor=`   |                                                              | `{items: Candidate[], next_cursor?}`                         |

`{agent}` matches `^[a-z0-9][a-z0-9_-]{0,63}$` and `{doc}` is one of `agents`,
`soul`, `identity`, `user`; anything else is 400 `invalid`. A save with
`expected_comp_rev` 0 creates the composition and fails with `conflict` if it
already exists, so two tabs cannot both be first.

A `PUT` of a composition needs a non-empty `note`: the reason is kept with the
revision and is the whole point of a human save, so an empty one is 400
`invalid` rather than a blank history row. A revert's `note` stays optional,
because a revert already names the revision it went back to.

A `conflict` answer is the one exception to the error envelope. Its status is
409 and its body is the heads that are current now, so the browser can reload
and retry:

```json
{"error": "conflict", "composition_rev": 4, "segments": {"red-lines": 2}}
```

A `Mutation` is what every committed change returns: the heads the caller
should now hold, and which render is current.

```ts
type Mutation = {
  comp_rev: number       // composition revision now current (0 when none was added)
  segment_rev?: number   // segment revision now current, when a segment was touched
  render: number         // current render seq
  size: number           // its size, in the doc's unit
  digest: string
  render_added: boolean  // false when the text did not change, so no row was appended
  changed: { agent: string; doc: string; seq: number; size: number }[] // renders that moved
  violations?: LimitViolation[] // set together with 422 limit
}
// changed lists exactly the (agent, doc) pairs whose current render text
// moved, which is also the set notified to delivery after the commit. A
// promote that only drops an override changes no text for its own agent, so
// that agent is not in the list even though its heads moved.
type LimitViolation = { agent: string; doc: string; segment?: string; size: number; limit: number; kind: 'max'|'min_body'|'total'|'body'; unit: string }
```

The UI reads every limit from `GET /api/instructions/config` and holds no
number of its own, so the two sides cannot disagree:

```ts
type InstructionConfig = {
  docs: Record<'agents'|'soul'|'identity'|'user', { unit: 'utf8_bytes'|'utf16_code_units'; max: number; warn: number; min_body: number }>
  doc_order: string[]      // the tab order
  persona_docs: string[]   // soul, identity, user
  body_max: number         // any one body, in bytes
  persona_total_max: number
  note_max: number
  title_max: number
  page_default: number
  segment_id_pattern: string // what an id must match
}
```

Other instruction types:

```ts
type SegmentRow = { id: string; title: string; rev: number; archived: boolean; references: number; overrides: number; size: number; created_at: string; global: boolean }
// global marks a shared rule from share_instruction: it is in every agent's
// AGENTS.md, and every AGENTS.md composition created later starts with it.
// references counts plain followers only. An override holder is not a
// follower, so the two are separate numbers and never summed.
type SegmentDetail = {
  id: string; title: string; rev: number; archived: boolean
  references: number; override_count: number; size: number
  body: string
  revisions: { segment_id: string; rev: number; body: string; author: string; promoted_from: string; created_at: string }[] // newest first
  overrides: { agent: string; doc: string; comp_rev: number; fork_rev: number; drift: number; size: number; body: string; managed: boolean }[] // drift = rev - fork_rev
  followers: { agent: string; doc: string; comp_rev: number; managed: boolean }[]
  global: boolean
}
// The list route calls the override count "overrides" and the detail route
// "override_count": the list reads as "used by N · M overrides", the detail
// as a count of its own overrides. Both are the same number.
type Item =
  | { kind: 'segment'; segment: string }
  | { kind: 'override'; segment: string; body: string; fork_rev: number }
  | { kind: 'block'; id: string; title: string; body: string }
type Composition = {
  agent: string; doc: string; managed: boolean; comp_rev: number
  items: (Item & { title?: string; shared_rev?: number; shared_body?: string; drift?: number })[]
  unit: string; limit: number; warn: number
  render: { seq: number; text: string; size: number; digest: string; cause: string; cause_ref: string; comp_rev: number }
  last_read_seq: number; last_read_at: string // zero time when never read
}
// Each item carries the shared title, body and rev it points at, so drift and
// the side-by-side diff need no request per item. For an override, shared_body
// is what its body diverged from and drift is how far behind it is.
type RevisionRow = { rev: number; author: string; author_kind: 'human'|'agent'|'import'|'revert'|'promote'; note: string; reviewed_by: string; reviewed_at: string; created_at: string; render_seq: number; items: number }
// render_seq is 0 when this revision changed no text and so added no row.
type RenderHead = { seq: number; comp_rev: number; cause: 'composition'|'segment'|'promote'|'revert'; cause_ref: string; size: number; digest: string; created_at: string }
// /diff answers with two whole stored renders as well as the diff, so a screen
// can show either side entire. This is the same row the renders route pages,
// plus the text itself.
type RenderRow = { agent_id: string; doc: string; seq: number; comp_rev: number; cause: string; cause_ref: string; text: string; digest: string; size: number; created_at: string }
type Diff = { from_seq: number; to_seq: number; lines: { kind: '+'|'-'|' '; line: number; text: string }[]; text: string; additions: number; deletions: number; equal: boolean }
// A diff always compares stored renders, never a re-render. The render
// header line is left out of the lines: it carries the render's own seq and
// digest, so it would be the one line every diff reported. equal is true when
// the two sides match, and also when a revision added no render at all.
type ReviewEntry = RevisionRow & { agent: string; doc: string; diff: Diff; size: number; managed: boolean }
type StatusRow = { agent: string; doc: string; managed: boolean; comp_rev: number; seq: number; digest: string; size: number; unit: string; limit: number; warn: number; read_seq: number; read_at: string; render_at: string; stale: boolean; unreviewed: number }
// stale is true when the agent is managed and its last read is of an earlier
// render that has been current for more than ten minutes. A render that just
// landed is not stale yet, so a save does not alert before sessions refresh.
type Candidate = { title: string; reason: 'body'|'title'; size: number; agents: number; items: { agent: string; doc: string; block_id: string; title: string; size: number }[] }
// Blocks the same doc holds across two or more agents, the material worth
// making a shared segment. Pass a hit's block_id to block-to-segment.
type PreviewResult = { text: string; size: number; unit: string; limit: number; warn: number; digest: string; seq: number; changed: boolean; errors: string[]; violations?: LimitViolation[] }
// Preview renders exactly what a save would and writes nothing. Limit trouble
// comes back in errors and violations with status 200, so the UI can warn
// while the owner types; the save is what rejects with 422.
```

Review semantics: an entry targets an exact revision. **Revert** on an entry
reverts to the revision just before it, with `expected_comp_rev` the current
head; a revert appends a new head with the older item list, is created
reviewed, and re-renders. **Keep** is
`POST …/revisions/{rev}/review`, which is idempotent. `count` is the whole
queue, not the page, and is what the tab badge shows.

Refresh, refresh-all and rescan wait for the git sync and, for GitHub, the
model scan. They can take minutes.

## Types

```ts
type SourceInput = {
  id: string            // ^[a-z0-9][a-z0-9-]{0,47}$
  kind?: 'internal' | 'github' // required when adding
  url: string           // internal: https://git.example.com/OWNER/REPO.git; github: https://github.com/OWNER/REPO.git
  branch: string
  subdir?: string       // folder to search for skills; default whole repo
  token?: string        // read token for private repos; "" removes it
}

type Source = {
  id: string; kind: 'internal' | 'github'; url: string; branch: string; subdir: string
  has_token: boolean
  status: 'serving' | 'never_synced' | 'scan_pending' | 'scan_failed' | 'flagged'
  head_sha: string      // latest synced commit ("" before the first sync)
  serving_sha: string   // commit agents get; "" means this source serves nothing
  scan_state: '' | 'not_needed' | 'pending' | 'clean' | 'flagged' | 'failed'
  approved_by?: string  // set when the owner approved a flagged head
  last_poll_at: string  // last time the repository was checked
  last_sync_at: string  // last time a new commit was fetched
  commit_at: string     // when the serving commit was made (zero time if none)
  poll_every_seconds: number
  last_error: string    // last sync error ("" when fine); the previous head keeps serving
  skills: SkillView[]   // skills at head_sha
  scan?: { model: string; results: { skill: string; verdict: 'clean' | 'flagged'; findings: Finding[] }[] }
  scan_error?: string   // why the last scan failed
}
type Finding = { file: string; category: string; evidence: string; explanation: string }
type SkillView = { key: string; name: string; description: string; dir: string; category: string /* top folder, "" if none */; tags: string[] /* front matter tags/categories */; files: { path: string; size: number; sha256: string }[] }

type Matrix = {
  agents: string[]
  skills: { key: string; source: string; name: string; description: string; category: string; tags: string[]; serving: boolean; status: Source['status'] }[]
  cells: Record<string, string[]> // agent -> assigned skill keys
}

type Agent = { id: string; added_by?: string; first_seen_at: string; last_seen_at: string; assigned: string[]; served: string[] }
type File = { skill: string; path: string; text?: string; binary: boolean; size: number; truncated: boolean }
type Activity = { id: number; at: string; principal: string; action: string; detail: string /* JSON text */ }
```

`GET /api/activity` returns records newest first and takes optional filters:
`action` and `principal` match exactly, `q` matches text anywhere in the
action, principal or detail. When a page is full the response has
`next_before`; pass it back as `before=<id>` for older records. `names` maps
each `human:<subject>` principal on the page to the display name the gateway
last sent for that person (recorded on their requests, when it changes);
principals without a known name are left out.

A skill is served to an agent only when it is assigned and its source has a
`serving_sha`. Agent IDs may carry an Ilekun profile, `<agent>@<profile>`. `Agent.served` is what the agent has right now.
