BINARY := tesla-ble-link
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
LDFLAGS := -s -w -X main.version=$(VERSION)
DIST_DIR := dist

.PHONY: all vet test build-arm64 build-armv7 build-amd64 build-all clean

all: vet test build-all

vet:
	go vet ./...

test:
	go test -race -v ./...

build-arm64:
	mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags="$(LDFLAGS)" -o $(DIST_DIR)/$(BINARY)-linux-arm64 ./cmd/$(BINARY)

build-armv7:
	mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -ldflags="$(LDFLAGS)" -o $(DIST_DIR)/$(BINARY)-linux-armv7 ./cmd/$(BINARY)

build-amd64:
	mkdir -p $(DIST_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="$(LDFLAGS)" -o $(DIST_DIR)/$(BINARY)-linux-amd64 ./cmd/$(BINARY)

build-all: build-arm64 build-armv7 build-amd64
	cd $(DIST_DIR) && sha256sum $(BINARY)-linux-* > SHA256SUMS

clean:
	rm -rf $(DIST_DIR)
