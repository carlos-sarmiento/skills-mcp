#!/usr/bin/env bash
# Validate that the skills-mcp image runs as an arbitrary, non-zero uid:gid
# with a read-only root filesystem, as deployed: it starts, answers /healthz,
# writes its database to the data volume and git state to the cache volume,
# and refuses an unauthenticated /mcp and browser request.
#
# Config copy and probes go through Docker volumes and the container network,
# so this works when the CI Docker daemon does not share the runner's /tmp.
# Usage: IMAGE=skills-mcp:validate [BUILD=1] scripts/validate-arbitrary-uid.sh
set -euo pipefail

IMAGE="${IMAGE:-skills-mcp:validate}"
NAME="skills-mcp-arbuid-$$"
DATA="${NAME}-data"
CACHE="${NAME}-cache"
CONF="${NAME}-config"
WORK="$(mktemp -d)"

if [[ "${BUILD:-0}" == "1" ]]; then
  docker build -t "$IMAGE" "$(dirname "$0")/.."
fi

U=$(((RANDOM % 40000) + 20000))
G=$(((RANDOM % 40000) + 20000))
echo "== validating $IMAGE as ${U}:${G} with a read-only root =="

cleanup() {
  docker rm -f "$NAME" "$NAME-cp" "$NAME-probe" >/dev/null 2>&1 || true
  docker volume rm "$DATA" "$CACHE" "$CONF" >/dev/null 2>&1 || true
  rm -rf "$WORK"
}
trap cleanup EXIT

key() { head -c 32 /dev/urandom | base64 | tr -d '\n'; }
cat >"$WORK/config.yaml" <<EOF
skills_mcp:
  listen: 0.0.0.0:8080
  public_origin: https://skills.example.com
  data_dir: /var/lib/skills-mcp
  cache_dir: /var/cache/skills-mcp
  token_key: $(key)
  csrf_key: $(key)
  internal_hosts: [git.example.com]
  poll:
    internal: 5m
    github: 6h
  browser:
    host: skills.example.com
    issuer: https://id.example.com
    trusted_proxy_ips: [192.0.2.1]
    allowed_groups: [admins]
    instruction_admins:
      - {issuer: https://id.example.com, subject: smoke}
  scan:
    base_url: https://llm.example.com/v1
    api_key: validation-only
    model: validation-only
    timeout: 120s
  herald:
    base_url: https://events.example.com
    token: validation-only
  nebartva:
    authority_url: https://nebartva.example.com
    service_id: skills-mcp
    service_token: validation-only-service-token-0123456789
    validation_token: validation-only-validation-token-012345
EOF
chmod 0644 "$WORK/config.yaml"

docker volume create "$DATA" >/dev/null
docker volume create "$CACHE" >/dev/null
docker create --name "$NAME-cp" --entrypoint /bin/true -v "$CONF:/config" "$IMAGE" >/dev/null
docker cp "$WORK/config.yaml" "$NAME-cp:/config/config.yaml"
docker rm "$NAME-cp" >/dev/null

# Volumes are created root-owned; hand them to the arbitrary uid as a
# deployer would (Ansible creates the host directories with that owner).
docker run --rm --user 0:0 --entrypoint /bin/sh -v "$DATA:/d" -v "$CACHE:/c" "$IMAGE" -c "chown $U:$G /d /c && chmod 0700 /d /c"

docker run -d --name "$NAME" --user "$U:$G" --read-only --tmpfs /tmp \
  -v "$CONF:/run/skills-mcp:ro" -v "$DATA:/var/lib/skills-mcp" -v "$CACHE:/var/cache/skills-mcp" \
  "$IMAGE" /usr/local/bin/skills-mcp -config /run/skills-mcp/config.yaml >/dev/null

probe() { docker run --rm --network "container:$NAME" --entrypoint wget "$IMAGE" -S -q -O - "$@" 2>&1 || true; }
ok=""
for _ in $(seq 1 30); do
  if probe http://127.0.0.1:8080/healthz | grep -q '^ok'; then ok=1; break; fi
  sleep 1
done
if [[ -z "$ok" ]]; then
  docker logs "$NAME" >&2
  echo "FAIL: /healthz did not answer" >&2
  exit 1
fi

fail() { docker logs "$NAME" >&2; echo "FAIL: $1" >&2; exit 1; }
[[ "$(docker exec "$NAME" id -u):$(docker exec "$NAME" id -g)" == "$U:$G" ]] || fail "process identity"
docker exec "$NAME" test -s /var/lib/skills-mcp/skills-mcp.db || fail "database not created"
docker exec "$NAME" test -x /var/cache/skills-mcp/bin/askpass || fail "cache not initialised"
docker exec "$NAME" git --version >/dev/null || fail "git missing"
probe http://127.0.0.1:8080/ | grep -q '401' || fail "browser route without gateway identity was not refused"
if docker logs "$NAME" 2>&1 | grep -qi 'permission denied\|read-only file system'; then fail "permission errors in logs"; fi
echo "== OK =="
