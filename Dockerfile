# --- интерфейс ---
FROM node:22-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

# --- агенты и сервер ---
# Debian-образ: gcc для SQLite уже внутри. Пакеты через apk не ставим намеренно:
# dl-cdn.alpinelinux.org в некоторых сетях закрыт, и установка на нём падала.
FROM golang:1.24-bookworm AS go
WORKDIR /src
COPY go.mod go.sum ./
COPY vendor/ vendor/
COPY cmd/ cmd/
COPY internal/ internal/
COPY web/embed.go web/embed.go
COPY --from=web /src/web/dist web/dist
ARG VERSION=0.3.0
# агенты собираем без cgo, под обе архитектуры
RUN set -e; for a in amd64 arm64; do \
      CGO_ENABLED=0 GOOS=linux GOARCH=$a go build -mod=vendor -trimpath \
        -ldflags "-s -w -X main.version=$VERSION" -o /out/agents/sentra-agent-linux-$a ./cmd/sentra-agent; \
    done
RUN CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -mod=vendor -trimpath \
      -ldflags "-s -w -X main.version=$VERSION" -o /out/agents/sentra-agent-windows-amd64.exe ./cmd/sentra-agent \
    && cp cmd/sentra-agent/Install-SentraAgent.ps1 /out/agents/
# сервер с SQLite (cgo), статически; часовые пояса встроены в бинарник (timetzdata)
RUN CGO_ENABLED=1 go build -mod=vendor -trimpath \
      -ldflags "-s -w -X main.version=$VERSION -extldflags '-static'" -tags 'sqlite_omit_load_extension netgo osusergo timetzdata' \
      -o /out/sentra-server ./cmd/sentra-server
# поддельный Proxmox для проверки на большом парке (см. README)
RUN CGO_ENABLED=0 go build -mod=vendor -trimpath -ldflags "-s -w" -o /out/sentra-pvemock ./cmd/sentra-pvemock

# --- итоговый образ ---
FROM alpine:3.20
RUN adduser -D -H -u 10001 sentra \
    && mkdir -p /var/lib/sentra && chown sentra /var/lib/sentra
COPY --from=go /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=go /out/sentra-server /usr/local/bin/sentra-server
COPY --from=go /out/sentra-pvemock /usr/local/bin/sentra-pvemock
COPY --from=go /out/agents /opt/sentra/agents
USER sentra
ENV SENTRA_LISTEN=:8443 SENTRA_DATA=/var/lib/sentra SENTRA_AGENTS_DIR=/opt/sentra/agents SENTRA_VM_URL=http://victoriametrics:8428
EXPOSE 8443
VOLUME /var/lib/sentra
HEALTHCHECK --interval=30s --timeout=5s CMD wget -q --no-check-certificate -O /dev/null https://127.0.0.1:8443/api/health || exit 1
ENTRYPOINT ["/usr/local/bin/sentra-server"]
