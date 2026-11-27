# Browser API

The admin UI calls these routes on the same origin. forward-auth
gateway supplies the identity: a person
(`Remote-Kind: human` from `browser.issuer`) or an agent's isolated browser
holding an approved `proxy.domain_access` grant (`Remote-Kind: agent`,
issuer `nebartva`, which the gateway sends as a member of `admins`). Both
must be members of `browser.allowed_groups`. An agent session can only read:
every write from it gets 403 `read_only`, even with a valid token, because
changes go through the admin MCP under a finite `skills-mcp.admin` grant and
only people approve flagged commits. The audit log records
`human:<subject>` or `agent:<id>`. Every response has
`Cache-Control: no-store`.

Writes (POST, PUT, DELETE) need `Origin: https://skills.example.com` and the
header `X-Skills-CSRF` with the token from `GET /api/session`. Fetch it once
when the app loads and again after a 403 `csrf_failed`. Never retry a failed
write automatically.

Errors are `{"error":{"code":"…","message":"…"}}`. `message` is written for
people and can be shown as is. Codes: `invalid` (400), `not_found` (404),
`authentication_required` (401), `group_not_allowed` (403), `read_only`
(403, agent sessions), `csrf_failed` (403), `timeout` (504), `internal` (500).

Times are RFC 3339 strings; the zero time `0001-01-01T00:00:00Z` means never.

## Routes

| Method | Path                                      | Body                                         | Answer                         |
| ------ | ----------------------------------------- | -------------------------------------------- | ------------------------------ |
| GET    | `/api/session`                            |                                              | `{subject, name, csrf}`        |
| GET    | `/api/sources`                            |                                              | `{sources: Source[]}`          |
| POST   | `/api/sources`                            | `SourceInput`                                | `{source: Source}`             |
| GET    | `/api/sources/{id}`                       |                                              | `{source: Source}`             |
| PUT    | `/api/sources/{id}`                       | `SourceInput` (no `kind`; omit `token` to keep) | `{source: Source}`        |
| DELETE | `/api/sources/{id}`                       |                                              | 204                            |
| POST   | `/api/sources/{id}/refresh`               | `{}`                                         | `{source: Source}` (waits)     |
| POST   | `/api/refresh`                            | `{}`                                         | `{sources: Source[]}` (waits)  |
| POST   | `/api/sources/{id}/approve`               | `{commit}` (full head SHA)                   | `{source: Source}`             |
| POST   | `/api/sources/{id}/rescan`                | `{}`                                         | `{source: Source}` (waits)     |
| GET    | `/api/matrix`                             |                                              | `Matrix`                       |
| GET    | `/api/skills/{source}/{name}/file?path=…` |                                              | `File` (path defaults to SKILL.md) |
| GET    | `/api/agents`                             |                                              | `{agents: Agent[]}`            |
| POST   | `/api/agents`                             | `{id}`                                       | 204                            |
| DELETE | `/api/agents/{id}`                        |                                              | 204                            |
| POST   | `/api/agents/{id}/assign`                 | `{skills: string[]}`                         | 204                            |
| POST   | `/api/agents/{id}/unassign`               | `{skills: string[]}`                         | 204                            |
| GET    | `/api/activity?limit=100`                 |                                              | `{activity: Activity[], next_before?, names}` |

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
