# Multi-stage, low-resource production image for Spaces.
# - Builder: Go 1.27 on Alpine, CGO_ENABLED=0 (pure-Go SQLite).
# - Runtime: distroless static, non-root (uid/gid 65532), no shell, no Node.
# - A tiny static healthcheck helper is compiled in the builder so the runtime
#   can implement HEALTHCHECK without curl/wget/shell.
# Compatible with both BuildKit and the legacy Docker builder.

FROM golang:1.27-alpine AS builder

WORKDIR /src

# Cache module downloads independently of source changes.
COPY go.mod go.sum ./
RUN go mod download

COPY cmd/ ./cmd/
COPY internal/ ./internal/

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/spaces ./cmd/spaces

# Static HTTP healthcheck client: reads SPACES_ADDR, GETs /readyz.
# Written via printf so no extra source file is needed in the git tree.
RUN mkdir -p /src/build-healthcheck \
    && printf '%s\n' \
      'package main' \
      'import (' \
      '"net/http"' \
      '"os"' \
      '"strings"' \
      '"time"' \
      ')' \
      'func main() {' \
      'addr := os.Getenv("SPACES_ADDR")' \
      'if addr == "" { addr = ":8080" }' \
      'if strings.HasPrefix(addr, ":") { addr = "127.0.0.1" + addr }' \
      'if strings.HasPrefix(addr, "[::]") { addr = "127.0.0.1" + strings.TrimPrefix(addr, "[::]") }' \
      'if strings.HasPrefix(addr, "0.0.0.0:") { addr = "127.0.0.1" + strings.TrimPrefix(addr, "0.0.0.0") }' \
      'c := &http.Client{Timeout: 2 * time.Second}' \
      'r, err := http.NewRequest("GET", "http://" + addr + "/readyz", nil)' \
      'if err != nil { os.Exit(1) }' \
      'host := os.Getenv("SPACES_HEALTHCHECK_HOST")' \
      'if host == "" { host = "spaces.all-the.rest" }' \
      'r.Host = host' \
      'resp, err := c.Do(r)' \
      'if err != nil { os.Exit(1) }' \
      'defer resp.Body.Close()' \
      'if resp.StatusCode != 200 { os.Exit(1) }' \
      '}' \
      > /src/build-healthcheck/main.go \
    && CGO_ENABLED=0 GOOS=linux \
    go build -trimpath -ldflags="-s -w" -o /out/spaces-healthcheck ./build-healthcheck

FROM gcr.io/distroless/static-debian12:nonroot AS runtime

# 65532:65532 is the nonroot user of distroless/static-debian12:nonroot.
COPY --from=builder --chown=65532:65532 /out/spaces /spaces
COPY --from=builder --chown=65532:65532 /out/spaces-healthcheck /spaces-healthcheck

ENV SPACES_ADDR=:8080 \
    SPACES_DATA_DIR=/data

WORKDIR /data
VOLUME ["/data"]
USER 65532:65532

EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD ["/spaces-healthcheck"]

ENTRYPOINT ["/spaces"]
