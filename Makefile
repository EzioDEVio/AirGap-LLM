VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
DIST    := dist/AirGap-LLM

.PHONY: build test dist clean run

build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o AirGap-LLM .

run: build
	./AirGap-LLM

test:
	go vet ./...
	go test ./...

# Cross-compile for every platform and assemble a ready-to-copy USB folder in dist/
dist: clean
	mkdir -p $(DIST)
	GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/AirGap-LLM-windows-x64.exe .
	GOOS=windows GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/AirGap-LLM-windows-arm64.exe .
	GOOS=darwin  GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/AirGap-LLM-macos-arm64 .
	GOOS=darwin  GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/AirGap-LLM-macos-x64 .
	GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/AirGap-LLM-linux-x64 .
	GOOS=linux   GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/AirGap-LLM-linux-arm64 .
	cp launchers/* $(DIST)/
	cp docs/README-FIRST.txt LICENSE $(DIST)/
	cd dist && zip -qr AirGap-LLM-$(VERSION).zip AirGap-LLM && sha256sum AirGap-LLM-$(VERSION).zip > SHA256SUMS.txt

clean:
	rm -rf dist AirGap-LLM
