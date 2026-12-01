BINARY  ?= swarmroom
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
# On Windows swarmroom is a tray app: no console window.
ifeq ($(GOOS),windows)
LDFLAGS += -H windowsgui
endif

.PHONY: build web agents go promptpad test run clean

build: web agents go

# The web UI is built into internal/server/dist and embedded in the binary.
web:
	cd web && npm ci && npm run build

# Bundle the latest promptpad release (its single-file web build) into internal/pad.
promptpad:
	sh scripts/bundle-promptpad.sh

# The agent for remote hosts (cmd/swarmroom-agent), gzipped into internal/agent/bundle and
# embedded in every build, so swarmroom on any OS can install it on Linux hosts over ssh.
AGENT_TARGETS ?= linux/amd64 linux/arm64
agents:
	mkdir -p internal/agent/bundle
	for t in $(AGENT_TARGETS); do \
		os=$${t%/*}; arch=$${t#*/}; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o internal/agent/bundle/agent-$$os-$$arch ./cmd/swarmroom-agent && \
		gzip -9 -n -f internal/agent/bundle/agent-$$os-$$arch || exit 1; \
	done

go:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY) .

test:
	go vet ./...
	go test ./...

run: build
	./$(BINARY)

clean:
	rm -f $(BINARY) $(BINARY).exe
