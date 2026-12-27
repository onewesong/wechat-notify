VERSION ?= dev
LDFLAGS := -trimpath -ldflags="-s -w -X main.version=$(VERSION)"

.PHONY: fmt build web dev test vet clean run docker-build docker-run goreleaser-check

fmt:
	gofmt -w .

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

docker-build:
	docker build --build-arg VERSION=$(VERSION) -t wechat-notify:$(VERSION) .

docker-run:
	docker compose up -d --build

goreleaser-check:
	goreleaser check

clean:
	rm -rf bin/wechat-notify web/node_modules web/dist/assets
