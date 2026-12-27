VERSION ?= dev
LDFLAGS := -trimpath -ldflags="-s -w -X main.version=$(VERSION)"

.PHONY: build web dev test vet clean run

# Build the Go binary with the checked-in frontend embedded (no Node needed).
build:
	go build $(LDFLAGS) -o bin/wechat-notify ./cmd/server

# Rebuild the frontend into web/dist, then rebuild the binary.
web:
	cd web && npm install && npm run build
	$(MAKE) build

dev:
	cd web && npm run dev

test:
	go test ./...

vet:
	go vet ./...

run: build
	./bin/wechat-notify

clean:
	rm -rf bin/wechat-notify web/node_modules web/dist/assets
