# skills-mcp

skills-mcp gives each agent the skills the owner picks for it. It reads skills
(folders with a `SKILL.md`) from git repositories, safety-scans every new
GitHub commit, and serves each agent exactly its assigned skills over MCP, so
running sessions pick up changes immediately.

- Agents: `/mcp` through Ilekun. It implements the MCP Skills extension
  (`skills/list`, `skill://<source>/<skill>/<file>` resources) and sends
  `notifications/resources/list_changed` when an agent's set changes.
  Tools `search_skills`, `read_skill` and `assign_skill` let an agent find,
  try and keep other skills, each read or assignment under a per-skill,
  session-scoped grant.
- Admin over MCP: `/mcp/admin` (grants `skills-mcp.read` and
  `skills-mcp.admin`). See [skills/skills-mcp/SKILL.md](skills/skills-mcp/SKILL.md).
- Admin in a browser, behind a forward-auth gateway; members of `browser.allowed_groups` only. The
  JSON API is in [docs/browser-api.md](docs/browser-api.md).

The product rules are in [VISION.md](VISION.md).

## Layout

| Path                | What it is                                                   |
| ------------------- | ------------------------------------------------------------ |
| `cmd/skills-mcp`    | Entry point: config, wiring, HTTP server                     |
| `internal/config`   | Strict Kalip config loader                                   |
| `internal/store`    | SQLite: sources, commits, skills, agents, assignments, audit |
| `internal/gitsync`  | Bare mirrors and per-commit snapshots through the git CLI    |
| `internal/discover` | Finds and validates skills in a snapshot                     |
| `internal/scan`     | Model safety scan with a strict verdict parser                |
| `internal/herald`   | Herald provider catalog and event outbox                     |
| `internal/engine`   | Sync, scan, serving rule, scheduler, assignments             |
| `internal/delivery` | Agent `/mcp`: one MCP server per agent                       |
| `internal/admin`    | Admin service and `/mcp/admin` tools                         |
| `internal/webapi`   | Browser gate (gateway identity, groups, CSRF) and `/api`     |
| `internal/auth`     | Nebartva routes and grant policy                             |
| `web/`              | Admin UI (React + Astryx, pnpm); built into `web/dist`       |
| `skills/skills-mcp` | Companion skill for agents that administer the service       |

## Configuration

One YAML file, rendered by Kalip from a configuration repository, with a SOPS
overlay for secrets. Unknown keys
and missing values stop startup.

Browser requests are trusted by their socket peer alone: it must be one of
`browser.trusted_proxy_ips` (exact addresses, no zone IDs or CIDRs). The
request Host is never checked, because the reverse proxy has already routed on it.
`public_origin` must be the browser's serialization of the origin (lowercase,
no default port); startup names the exact spelling to use. `browser.host` no
longer admits requests and is kept so deployed configuration still loads; it
must name `public_origin`'s host.

```yaml
skills_mcp:
  listen: 0.0.0.0:8080
  public_origin: https://skills.example.com
  data_dir: /var/lib/skills-mcp # database (back up)
  cache_dir: /var/cache/skills-mcp # git mirrors and snapshots (rebuilt if lost)
  token_key: <SOPS, base64 of 32 bytes> # encrypts source read tokens
  csrf_key: <SOPS, base64 of 32 bytes> # signs browser CSRF tokens
  internal_hosts: [git.example.com]
  poll: { internal: 5m, github: 6h }
  browser:
    host: skills.example.com
    issuer: <OIDC issuer>
    trusted_proxy_ips: [<proxy address>]
    allowed_groups: [admins]
    instruction_admins: # the only identities allowed to edit composed agent instructions (D25); required, startup fails when empty, and each issuer must equal browser.issuer
      - {issuer: <OIDC issuer>, subject: carlos}
  scan:
    base_url: https://llm.example.com/v1
    api_key: <SOPS, API key>
    model: injection-monitor
    timeout: 180s
  herald:
    base_url: https://events.example.com
    token: <SOPS, provider token>
  nebartva:
    authority_url: https://nebartva.example.com
    service_id: skills-mcp
    service_token: <SOPS>
    validation_token: <SOPS>
```

## Develop

```sh
export GOPRIVATE=github.com/carlos-sarmiento/nebartva # the Nebartva module is private
make check # gofmt, vet, tests, race tests
pnpm --dir web install
pnpm --dir web dev # proxies /api to 127.0.0.1:8080
pnpm --dir web build # writes web/dist, embedded by the Go build
make build
```

`scripts/validate-arbitrary-uid.sh` runs the image as a random uid:gid with a
read-only root and checks startup, health and the auth boundary.
