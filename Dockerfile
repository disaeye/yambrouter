# ---- web build ----
FROM oven/bun:1 AS web
WORKDIR /src/web
COPY web/package.json web/bun.lock ./
RUN bun install --frozen-lockfile
COPY web/ ./
RUN bun run build

# ---- go build ----
FROM golang:1.27-alpine AS go
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist ./web/dist
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/yambrouter ./cmd/server

# ---- runtime ----
FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata curl
COPY --from=go /out/yambrouter /usr/local/bin/yambrouter

# Everything the process writes lives under /data, which is the mounted volume:
# the SQLite database and the channel-plugin manifests. The plugin directory is
# set explicitly rather than left to the relative default, because the default
# ("plugins") resolves against the working directory, which is / here — a path
# root owns and the nobody user cannot write. Leaving it relative made the
# console's "save plugin" action fail inside the container.
ENV YAMBROUTER_DB=/data/yambrouter.db \
    YAMBROUTER_PLUGIN_DIR=/data/plugins
# Pre-create both writable paths and hand them to the runtime user, so the
# process does not need to create them (and does not fail if it cannot).
RUN mkdir -p /data/plugins && chown -R nobody:nobody /data
VOLUME /data
EXPOSE 8899
HEALTHCHECK --interval=15s --timeout=3s --start-period=5s --retries=3 \
  CMD curl -f http://localhost:8899/readyz || exit 1
USER nobody
ENTRYPOINT ["yambrouter"]
