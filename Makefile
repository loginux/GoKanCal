BIN      := gokancal
VERSION  ?= 1.0.0
COMMIT   := $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
BUILD_AT := $(shell date +%Y-%m-%dT%H:%M:%S%z)
LDFLAGS  := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.buildAt=$(BUILD_AT)
FLAGS    := -trimpath -buildvcs=false -ldflags "$(LDFLAGS)"

.PHONY: all win linux arm checksums run clean

all: win linux arm checksums

win:
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build $(FLAGS) -o dist/$(BIN)-windows-amd64.exe .

linux:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(FLAGS) -o dist/$(BIN)-linux-amd64 .

# IPQ4019：4×Cortex-A7，ARMv7-A，OpenWrt(musl) 直接跑静态二进制
arm:
	CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build $(FLAGS) -o dist/$(BIN)-linux-armv7 .

checksums:
	cd dist && sha256sum $(BIN)-windows-amd64.exe $(BIN)-linux-amd64 $(BIN)-linux-armv7 > SHA256SUMS

run:
	go run . -addr :8080

clean:
	rm -rf dist
