# skills-mcp

skills-mcp gives each agent the skills its owner picks for it. It reads skills
(folders with a `SKILL.md`) from git repositories, safety-scans every new
GitHub commit, and serves each agent exactly its assigned skills over MCP, so
running sessions pick up changes immediately.

- Agents: `/mcp`, usually reached through an MCP gateway that relays the
  agent's identity. It implements the MCP Skills extension (`skills/list`,
  `skill://<source>/<skill>/<file>` resources) and sends
  `notifications/resources/list_changed` when an agent's set changes.
  Tools `search_skills`, `read_skill` and `assign_skill` let an agent find,
  try and keep other skills, each read or assignment under a per-skill,
  session-scoped grant.
- Admin over MCP: `/mcp/admin` (grants `skills-mcp.read` and
  `skills-mcp.admin`). See [skills/skills-mcp/SKILL.md](skills/skills-mcp/SKILL.md).
- Admin in a browser, behind a forward-auth gateway; members of
  `browser.allowed_groups` only. The JSON API is in
  [docs/browser-api.md](docs/browser-api.md).

Agents are authenticated and authorized by
[Nebartva](https://github.com/carlos-sarmiento/nebartva) attestations and
grants. The browser surface is for people only.

The product rules are in [VISION.md](VISION.md).

## Layout

| Path                | What it is                                                   |
| ------------------- | ------------------------------------------------------------ |
| `cmd/skills-mcp`    | Entry point: config, wiring, HTTP server                     |
| `internal/config`   | Strict config loader                                         |
| `internal/store`    | SQLite: sources, commits, skills, agents, assignments, audit |
| `internal/gitsync`  | Bare mirrors and per-commit snapshots through the git CLI    |
| `internal/discover` | Finds and validates skills in a snapshot                     |
| `internal/scan`     | Model safety scan with a strict verdict parser               |
| `internal/herald`   | Event provider catalog and durable event outbox              |
| `internal/engine`   | Sync, scan, serving rule, scheduler, assignments             |
| `internal/delivery` | Agent `/mcp`: one MCP server per agent                       |
| `internal/admin`    | Admin service and `/mcp/admin` tools                         |
| `internal/webapi`   | Browser gate (gateway headers, groups, CSRF) and `/api`      |
| `internal/auth`     | Nebartva routes and grant policy                             |
| `web/`              | Admin UI (React + Astryx, pnpm); built into `web/dist`       |
| `skills/skills-mcp` | Companion skill for agents that administer the service       |

## Configuration

One YAML file, `/run/skills-mcp/config.yaml` in the image. The image's
entrypoint renders it with
[Kalip](https://github.com/carlos-sarmiento/kalip); to mount the file
yourself, override the entrypoint and run
`/usr/local/bin/skills-mcp -config <path>`. Unknown keys and missing values
stop startup.

```yaml
skills_mcp:
  listen: 0.0.0.0:8080
  public_origin: https://skills.example.com
  data_dir: /var/lib/skills-mcp # database (back up)
  cache_dir: /var/cache/skills-mcp # git mirrors and snapshots (rebuilt if lost)
  token_key: <base64 of 32 random bytes> # encrypts source read tokens
  csrf_key: <base64 of 32 random bytes> # signs browser CSRF tokens
  internal_hosts: [git.example.com]
  poll: { internal: 5m, github: 6h }
  browser:
    trusted_proxy_ips: [192.0.2.10] # the gateway's socket address
    allowed_groups: [admins]
    instruction_admin_groups: [admins] # the only groups allowed to read or edit composed agent instructions; required
    headers: # optional; these are the defaults
      user: Remote-User
      email: Remote-Email # "none" to ignore
      name: Remote-Name # "none" to ignore
      groups: Remote-Groups
      group_separator: "," # one of , | ; or a space
  scan:
    base_url: https://llm.example.com/v1 # OpenAI-compatible
    api_key: <API key>
    model: <model>
    timeout: 180s
  herald:
    base_url: https://events.example.com # event provider API
    token: <provider token>
  nebartva:
    authority_url: https://nebartva.example.com
    service_id: skills-mcp
    service_token: <token>
    validation_token: <token>
```

Generate each key with `head -c 32 /dev/urandom | base64`.

`public_origin` must be the browser's serialization of the origin (lowercase,
no default port); startup names the exact spelling to use.

### Browser authentication

skills-mcp has no login of its own. A forward-auth gateway (Authelia,
Authentik, oauth2-proxy, ...) signs the person in and sets identity headers.
They are trusted only when the request's socket peer is one of
`browser.trusted_proxy_ips` (exact addresses, no zone IDs or CIDRs); the
request Host is never checked.

| Gateway                   | `user`                 | `groups`             | `group_separator` |
| ------------------------- | ---------------------- | -------------------- | ----------------- |
| Authelia                  | defaults               | defaults             | `,`               |
| Authentik (proxy outpost) | `X-authentik-username` | `X-authentik-groups` | `\|`              |

For other gateways, set each name to the header the gateway sends. Set
`email` and `name` to the gateway's headers too, or to `none`.

- The gateway must overwrite or strip client-supplied copies of every
  configured header, and the listener must be reachable only through it.
- `/mcp`, `/mcp/*` and `/.well-known/nebartva/` must bypass the gateway's
  login: agents and the Nebartva authority call them with Nebartva
  attestations and tokens, and those routes never read identity headers.
  The gateway should still strip client-supplied identity headers there.

## Develop

```sh
make check # gofmt, vet, tests, race tests
pnpm --dir web install
pnpm --dir web dev # proxies /api to 127.0.0.1:8080
pnpm --dir web build # writes web/dist, embedded by the Go build
make build
```

`scripts/validate-arbitrary-uid.sh` runs the image as a random uid:gid with a
read-only root and checks startup, health and the auth boundary.

## License

[AGPL-3.0](LICENSE).
