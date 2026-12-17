# Security policy

## Reporting a vulnerability

Please report security problems privately through GitHub's private
vulnerability reporting:

<https://github.com/carlos-sarmiento/skills-mcp/security/advisories/new>

Do not open a public issue for a vulnerability. Include the affected version
or commit, a description of the problem, and steps to reproduce it if you have
them. You will get an acknowledgement, and a fix will be published as a new
release.

## Deployment assumptions

skills-mcp trusts its browser identity headers only from
`browser.trusted_proxy_ips`. The listener must be reachable only through a
forward-auth gateway that overwrites or strips client-supplied copies of every
configured header: `user`, `groups`, and `email` and `name` unless they are
set to `none`.

`/mcp`, `/mcp/*` and `/.well-known/nebartva/` must bypass the gateway's
login: agents and the Nebartva authority call them with Nebartva attestations
and tokens, and those routes never read identity headers. The gateway should
still strip client-supplied identity headers on them. The browser surface is
for people only; a browser request carrying `Authorization`,
`Agent-Session` or `Nebartva-Request` is refused.

CSRF tokens are an HMAC of the origin and the user, keyed by `csrf_key`.
Changing `csrf_key` invalidates every token. Source read tokens are encrypted
at rest with `token_key`.

Skills from GitHub sources are untrusted: every new commit is reviewed by the
configured model before any agent can read it, and a flagged commit stops the
whole source from serving until a person approves it.

## Supported versions

Only the latest commit on `master` and the most recent
`ghcr.io/carlos-sarmiento/skills-mcp` image receive security fixes.
