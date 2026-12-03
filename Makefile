VERSION ?= 0.3.0
LDFLAGS = -s -w -X main.version=$(VERSION)
export GOFLAGS = -mod=vendor

.PHONY: all web agents windows-agent server run clean

all: web agents server

web:
	cd web && npm ci --no-audit --no-fund && npm run build

agents: windows-agent
	set -e; for a in amd64 arm64; do CGO_ENABLED=0 GOOS=linux GOARCH=$$a go build -trimpath -ldflags "$(LDFLAGS)" -o bin/agents/sentra-agent-linux-$$a ./cmd/sentra-agent; done

windows-agent:
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/agents/sentra-agent-windows-amd64.exe ./cmd/sentra-agent
	cp cmd/sentra-agent/Install-SentraAgent.ps1 bin/agents/

server:
	CGO_ENABLED=1 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/sentra-server ./cmd/sentra-server

# локальный запуск для разработки (нужен VictoriaMetrics на 127.0.0.1:8428)
run: all
	SENTRA_LISTEN=:8443 SENTRA_DATA=./bin/data SENTRA_AGENTS_DIR=./bin/agents ./bin/sentra-server

clean:
	rm -rf bin web/dist/assets
