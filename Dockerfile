# Go-RED Dockerfile: builds the editor, embeds it into the Go binary and
# ships that single binary in a small Alpine image.

# --- WebUI (written to internal/webui/dist, see web/vite.config.ts) ------
FROM node:22-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

# --- Go binary with the editor embedded ---------------------------------
FROM golang:1.26-alpine AS build
WORKDIR /src
ENV CGO_ENABLED=0
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/internal/webui/dist ./internal/webui/dist
ARG VERSION=dev
# Build tags, e.g. TAGS=core or TAGS=core,with_modbus (internal/packs).
ARG TAGS=
RUN go build -trimpath -tags "${TAGS}" -ldflags "-s -w -X main.version=${VERSION}" -o /out/go-red ./cmd/go-red

# --- Runtime ------------------------------------------------------------
FROM alpine:3.20
RUN apk add --no-cache ca-certificates wget \
    && addgroup -S gored && adduser -S gored -G gored
WORKDIR /app
COPY --from=build /out/go-red ./go-red
RUN mkdir -p /app/data && chown -R gored:gored /app
USER gored

EXPOSE 8080
VOLUME ["/app/data"]

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD wget -q --tries=1 --spider http://localhost:8080/api/health || wget -q --tries=1 --no-check-certificate --spider https://localhost:8080/api/health || exit 1

# Every flag is also a GORED_* environment variable (docs/CONFIGURATION.md).
# Inside the container localhost is out of reach for everybody else. Without
# users or a token the server is locked until the first user is created with
# the code from its log (docker logs).
ENV GORED_HOST=0.0.0.0

ENTRYPOINT ["./go-red"]
CMD ["-port", "8080", "-data-dir", "/app/data"]
