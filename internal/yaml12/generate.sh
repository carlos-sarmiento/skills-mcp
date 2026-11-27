#!/bin/sh
# Rebuild yaml.bundle.js from js/ (pinned yaml and esbuild versions).
set -eu
cd "$(dirname "$0")/js"
pnpm install --frozen-lockfile
pnpm build
