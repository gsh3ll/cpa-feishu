PLUGIN_ID := cpa-feishu
VERSION ?= 0.1.0

GOOS ?= $(shell go env GOOS)
GOARCH ?= $(shell go env GOARCH)

ifeq ($(GOOS),windows)
EXT := dll
else ifeq ($(GOOS),darwin)
EXT := dylib
else
EXT := so
endif

BIN_DIR := bin
TARGET := $(BIN_DIR)/$(PLUGIN_ID).$(EXT)
PLUGIN_DIR ?= plugins/$(GOOS)/$(GOARCH)
SHA256 := $(shell command -v sha256sum >/dev/null 2>&1 && echo sha256sum || echo "shasum -a 256")

.PHONY: all build test vet install dist clean

all: build

build: $(TARGET)

$(TARGET): $(wildcard *.go) go.mod go.sum
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=1 GOOS=$(GOOS) GOARCH=$(GOARCH) go build -trimpath -buildmode=c-shared -o $(TARGET) .
	@rm -f $(BIN_DIR)/$(PLUGIN_ID).h

test:
	go test ./...

vet:
	go vet ./...

install: build
	@mkdir -p $(PLUGIN_DIR)
	cp $(TARGET) $(PLUGIN_DIR)/
	@echo "installed to $(PLUGIN_DIR)/$(PLUGIN_ID).$(EXT)"

dist: build
	cd $(BIN_DIR) && rm -f $(PLUGIN_ID)_$(VERSION)_$(GOOS)_$(GOARCH).zip checksums.txt
	cd $(BIN_DIR) && zip -j -q $(PLUGIN_ID)_$(VERSION)_$(GOOS)_$(GOARCH).zip $(PLUGIN_ID).$(EXT)
	cd $(BIN_DIR) && $(SHA256) $(PLUGIN_ID)_$(VERSION)_$(GOOS)_$(GOARCH).zip > checksums.txt
	@cat $(BIN_DIR)/checksums.txt

clean:
	rm -rf $(BIN_DIR)
