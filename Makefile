BINARY  ?= swarmroom
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
# On Windows swarmroom is a tray app: no console window.
ifeq ($(GOOS),windows)
LDFLAGS += -H windowsgui
endif

.PHONY: build web go promptpad test run clean

build: web go

# The web UI is built into internal/server/dist and embedded in the binary.
web:
	cd web && npm ci && npm run build

# Bundle the latest promptpad release (its single-file web build) into internal/pad.
promptpad:
	sh scripts/bundle-promptpad.sh

go:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY) .

test:
	go vet ./...
	go test ./...

run: build
	./$(BINARY)

clean:
	rm -f $(BINARY) $(BINARY).exe
