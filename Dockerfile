# syntax=docker/dockerfile:1.7
ARG KALIP_INIT_IMAGE=ghcr.io/carlos-sarmiento/kalip-init:latest
FROM ${KALIP_INIT_IMAGE} AS kalip-init

FROM node:lts-alpine AS web
WORKDIR /web
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
# Node 26 no longer ships corepack; install the pnpm package.json pins.
RUN npm install --global "pnpm@$(node -p "require('./package.json').packageManager.split('@')[1]")"
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM golang:alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /web/dist ./web/dist
RUN version="$(cat VERSION)" \
    && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${version}" -o /out/skills-mcp ./cmd/skills-mcp

FROM alpine:latest

# git fetches skill repositories. /run/skills-mcp receives the Kalip-rendered
# config; /var/lib/skills-mcp is the data volume (database) and
# /var/cache/skills-mcp the cache volume (mirrors and snapshots). Both are
# 1777 so any deployer-chosen uid:gid can use them.
RUN apk add --no-cache ca-certificates tzdata git \
    && install -d -m 1777 /run/skills-mcp /var/lib/skills-mcp /var/cache/skills-mcp

COPY --from=build /out/skills-mcp /usr/local/bin/skills-mcp
COPY --from=kalip-init /usr/local/bin/kalip-init /usr/local/bin/kalip-init
COPY --chmod=0755 scripts/skills-mcp-entrypoint.sh /usr/local/bin/skills-mcp-entrypoint
RUN chmod -R a+rX /usr/local/bin

ENV HOME=/tmp
USER 10001:10001
WORKDIR /var/lib/skills-mcp
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/skills-mcp-entrypoint"]
CMD ["/usr/local/bin/skills-mcp", "-config", "/run/skills-mcp/config.yaml"]
