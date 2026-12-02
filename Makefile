BIN     ?= hindsight-proxy
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS  = -s -w -X main.Version=$(VERSION)

.PHONY: build install test vet fmt run service web clean

build:
	go build -ldflags '$(LDFLAGS)' -o $(BIN) ./cmd/hindsight-proxy

install:
	go install -ldflags '$(LDFLAGS)' ./cmd/hindsight-proxy

test:
	go test -race ./...

vet:
	go vet ./...

fmt:
	gofmt -w ./cmd ./internal

run: build
	./$(BIN)

# Install and start the user service (binary from `make install`).
service:
	mkdir -p ~/.config/systemd/user
	cp contrib/hindsight-proxy.service ~/.config/systemd/user/
	systemctl --user daemon-reload
	systemctl --user enable --now hindsight-proxy
	systemctl --user status hindsight-proxy --no-pager

clean:
	rm -f $(BIN)

# Build the React UI into internal/web/dist (committed, so `go install` ships it).
web:
	cd ui && npm install --no-audit --no-fund && npm run build
