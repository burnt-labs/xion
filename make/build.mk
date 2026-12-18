# Build targets and configuration

# Project metadata
VERSION ?= $(shell echo $(shell git describe --tags) | sed 's/^v//')
COMMIT ?= $(shell git log -1 --format='%H')

# External tools
DOCKER := $(shell which docker)

# Environment detection
GOOS ?= $(shell go env GOOS)
GOARCH ?= $(shell go env GOARCH)
COMMA := ,

# Build-specific configuration
LEDGER_ENABLED ?= true
SDK_PACK := $(shell go list -m github.com/cosmos/cosmos-sdk | sed  's/ /\@/g')

# Docker and goreleaser configuration
GORELEASER_CROSS_IMAGE := $(if $(GORELEASER_KEY),ghcr.io/goreleaser/goreleaser-cross-pro,ghcr.io/goreleaser/goreleaser-cross)
# Image tag only; the build runs the go.mod toolchain (GOTOOLCHAIN=auto).
GORELEASER_CROSS_VERSION ?= v1.26.10
GORELEASER_IMAGE ?= $(GORELEASER_CROSS_IMAGE)
GORELEASER_VERSION ?= $(GORELEASER_CROSS_VERSION)
GORELEASER_RELEASE ?= false
GORELEASER_SKIP_FLAGS ?= ""
XION_IMAGE ?= xiond:local

# A historical release line (ENG-2238) carries .github/release-line.env, which
# pins the Go toolchain that line was originally released with. The
# goreleaser-cross image's go command downloads and runs that toolchain when
# GOTOOLCHAIN names it. Without the file (every current line) nothing changes.
-include .github/release-line.env
GOTOOLCHAIN_ENV := $(if $(RELEASE_GOTOOLCHAIN),--env GOTOOLCHAIN=$(RELEASE_GOTOOLCHAIN),)
# wasmvm's musl archives leave the Rust unwinder undefined (_Unwind_*,
# __register_frame). The original Alpine builds of the historical lines took it
# from libgcc; current lines get Zig's LLVM libunwind through barretenberg's
# -lc++. A historical line asks the Zig link for libunwind directly
# (.goreleaser/build.yaml appends XION_EXTRA_EXTLDFLAGS to -extldflags).
HISTORICAL_BUILD_ENV := $(if $(filter true,$(RELEASE_HISTORICAL)),--env XION_EXTRA_EXTLDFLAGS=-lunwind,)
# A historical line whose go.sum pins a module version that no longer resolves
# through proxy.golang.org or its repository (v9.0.2's abstract-account commit
# was deleted upstream) names a fallback proxy as RELEASE_GOPROXY in the same
# file. go.sum still verifies every module the fallback serves.
GOPROXY_ENV := $(if $(RELEASE_GOPROXY),--env GOPROXY=$(RELEASE_GOPROXY),)
# barretenberg-go v0.4.0 (historical lines v29 and v30) publishes no musl
# archives. Its linux/amd64 archive is built against glibc and libstdc++, which
# the Zig musl toolchain can't link, so such a line sets
# RELEASE_BARRETENBERG_GNU=true: Linux takes the gnu archives, and linux/amd64
# links statically against glibc with goreleaser-cross's GNU toolchain, as the
# line's original release did (.goreleaser/build.yaml). linux/arm64's archive
# uses libc++ and stays on Zig musl; its one glibc-only symbol, __res_init,
# gets an alias to musl's res_init.
BARRETENBERG_GNU_ENV := $(if $(filter true,$(RELEASE_BARRETENBERG_GNU)),--env XION_BARRETENBERG_GNU=true,)

# wasmvm v1 (historical lines v4 to v9) links one archive name,
# libwasmvm_muslc.a, on both Linux architectures, so the build hook in
# .goreleaser/build.yaml stages each target's archive under that one name.
# Targets built in parallel would overwrite each other's archive before
# linking, so build-all builds them one at a time on such a line.
WASMVM_V1 := $(shell awk '$$1 == "github.com/CosmWasm/wasmvm" && $$2 ~ /^v1\./ { print $$2; exit }' go.mod 2>/dev/null)
GORELEASER_PARALLELISM := $(if $(WASMVM_V1),--parallelism 1,)

# A go.mod that pulls the private security forks (modules named *_priv or
# *_private) needs GOPRIVATE and credentials inside the goreleaser container.
# Both stay empty for a public build, so these targets are identical in xion
# and xion_private. Put a netrc-style file for github.com at ./.netrc
# (gitignored), or point PRIVATE_NETRC at one; it is mounted read-only. Your
# own ~/.netrc is never used, because it may hold credentials for other hosts.
# In CI the private-go-modules action sets GOPRIVATE and PRIVATE_NETRC.
GOPRIVATE ?= $(shell cat $(CURDIR)/go.mod $(CURDIR)/e2e_tests/go.mod 2>/dev/null | grep -oE 'github\.com/burnt-labs/[A-Za-z0-9._-]*(_priv|_private)\b' | sort -u | paste -sd, -)
NETRC_FILE ?= $(if $(GOPRIVATE),$(firstword $(wildcard $(PRIVATE_NETRC) $(CURDIR)/.netrc)))
NETRC_MOUNT := $(if $(NETRC_FILE),--volume $(NETRC_FILE):/root/.netrc:ro,)
COMMA := ,
NETRC_SECRET := $(if $(NETRC_FILE),--secret id=netrc$(COMMA)src=$(NETRC_FILE),)

# Build tags processing
build_tags = netgo
ifeq ($(LEDGER_ENABLED),true)
  ifeq ($(OS),Windows_NT)
    GCCEXE = $(shell where gcc.exe 2> NUL)
    ifeq ($(GCCEXE),)
      $(error gcc.exe not installed for ledger support, please install or set LEDGER_ENABLED=false)
    else
      build_tags += ledger
    endif
  else ifneq ($(GOOS),linux)
    UNAME_S = $(shell uname -s)
    ifeq ($(UNAME_S),OpenBSD)
      $(warning OpenBSD detected, disabling ledger support (https://github.com/cosmos/cosmos-sdk/issues/1988))
    else
      GCC = $(shell command -v gcc 2> /dev/null)
      ifeq ($(GCC),)
        $(error gcc not installed for ledger support, please install or set LEDGER_ENABLED=false)
      else
        build_tags += ledger
      endif
    endif
  endif
endif

ifeq ($(WITH_CLEVELDB),yes)
  build_tags += gcc
endif
build_tags += $(BUILD_TAGS)
build_tags := $(strip $(build_tags))

build_tags_comma_sep := $(shell echo $(build_tags) | sed 's/ /,/g')
ldflags = -X github.com/cosmos/cosmos-sdk/version.Name=xion \
		  -X github.com/cosmos/cosmos-sdk/version.AppName=xiond \
		  -X github.com/cosmos/cosmos-sdk/version.Version=$(VERSION) \
		  -X github.com/cosmos/cosmos-sdk/version.Commit=$(COMMIT) \
		  -X github.com/CosmWasm/wasmd/app.Bech32Prefix=xion \
		  -X "github.com/cosmos/cosmos-sdk/version.BuildTags=$(build_tags_comma_sep)"

ifeq ($(WITH_CLEVELDB),yes)
  ldflags += -X github.com/cosmos/cosmos-sdk/types.DBBackend=cleveldb
endif
ifeq ($(LINK_STATICALLY),true)
	ldflags += -linkmode=external -extldflags "-static"
endif
ldflags += $(LDFLAGS)
ldflags := $(strip $(ldflags))

.PHONY: barretenberg-build-wrapper
barretenberg-build-wrapper:
	@BB_VERSION=$$(grep 'github.com/burnt-labs/barretenberg-go' go.mod | awk '{print $$2}'); \
	if [ -z "$$BB_VERSION" ]; then \
		echo "--> barretenberg-go not in go.mod, skipping"; \
		exit 0; \
	fi; \
	BB_MOD_DIR=$$(go mod download -json "github.com/burnt-labs/barretenberg-go@$$BB_VERSION" | grep '"Dir"' | cut -d'"' -f4); \
	if [ -z "$$BB_MOD_DIR" ]; then \
		echo "--> failed to resolve the barretenberg-go module directory" >&2; \
		exit 1; \
	fi; \
	BB_LIB_DIR="$$BB_MOD_DIR/lib/$(GOOS)_$(GOARCH)"; \
	BB_LIB_FILE="$$BB_LIB_DIR/libbarretenberg.a"; \
	BB_LIBC=gnu; \
	case " $(BUILD_TAGS) " in *" muslc "*) BB_LIBC=musl ;; esac; \
	./scripts/download-barretenberg.sh "$(GOOS)" "$(GOARCH)" "$$BB_LIB_FILE" "$$BB_LIBC"

ifeq ($(GOOS),linux)
# Use the release recipe for both Linux entry points.
.DEFAULT_GOAL := build
build: guard-VERSION
ifneq ($(LEDGER_ENABLED),true)
	$(error Linux release builds require LEDGER_ENABLED=true)
endif
ifneq ($(filter-out netgo ledger static_wasm muslc osusergo,$(subst $(COMMA), ,$(BUILD_TAGS))),)
	$(error BUILD_TAGS contains tags outside the Linux release configuration)
endif
ifneq ($(strip $(LDFLAGS)),)
	$(error Linux release builds do not support LDFLAGS overrides)
endif
ifeq ($(WITH_CLEVELDB),yes)
	$(error Linux release builds do not support WITH_CLEVELDB=yes)
endif
ifneq ($(origin BUILD_FLAGS),undefined)
	$(error Linux release builds do not support BUILD_FLAGS overrides)
endif
	mkdir -p build
	$(MAKE) build-local GORELEASER_CURRENT_TAG="v$(VERSION)" SINGLE_TARGET_OUTPUT="--output build/xiond"

install: build
	install -Dm755 build/xiond "$$(go list -find -f '{{.Target}}' ./cmd/xiond)"
else
BUILD_FLAGS := -tags "$(build_tags_comma_sep)" -ldflags '$(ldflags)' -trimpath

install: go.sum
	go install -mod=readonly $(BUILD_FLAGS) ./cmd/xiond

build: barretenberg-build-wrapper guard-VERSION guard-COMMIT
ifeq ($(OS),Windows_NT)
	$(error wasmd server not supported. Use "make build-windows-client" for client)
	exit 1
else
	go build -mod=readonly $(BUILD_FLAGS) -o build/xiond ./cmd/xiond
endif
endif

build-all:
	$(DOCKER) run --rm \
		--env NODISTDIR=false \
		$(GOTOOLCHAIN_ENV) \
		$(HISTORICAL_BUILD_ENV) \
		$(GOPROXY_ENV) \
		$(BARRETENBERG_GNU_ENV) \
		--env GOPRIVATE=$(GOPRIVATE) \
		$(NETRC_MOUNT) \
		--env GORELEASER_CURRENT_TAG \
		--platform linux/amd64 \
		--volume $(CURDIR):/root/go/src/github.com/burnt-network/xion \
		--workdir /root/go/src/github.com/burnt-network/xion \
		$(GORELEASER_CROSS_IMAGE):$(GORELEASER_CROSS_VERSION) \
		build --config .goreleaser/build.yaml --clean --skip validate $(GORELEASER_PARALLELISM)

build-local:
	$(DOCKER) run --rm \
		--env GOOS=$(GOOS) \
		--env GOARCH=$(GOARCH) \
		--env NODISTDIR=true \
		$(GOTOOLCHAIN_ENV) \
		$(HISTORICAL_BUILD_ENV) \
		$(GOPROXY_ENV) \
		$(BARRETENBERG_GNU_ENV) \
		--env GORELEASER_KEY=$(GORELEASER_KEY) \
		--env GORELEASER_CURRENT_TAG \
		--env GOPRIVATE=$(GOPRIVATE) \
		$(NETRC_MOUNT) \
		--volume $(CURDIR):/root/go/src/github.com/burnt-network/xion \
		--workdir /root/go/src/github.com/burnt-network/xion \
		$(GORELEASER_CROSS_IMAGE):$(GORELEASER_CROSS_VERSION) \
		build --config .goreleaser/build.yaml --skip validate --single-target $(SINGLE_TARGET_OUTPUT)

build-linux-arm64 build-linux-amd64 build-darwin-amd64 build-darwin-arm64 build-windows-amd64:
	$(MAKE) build-local \
		GOOS=$(if $(findstring windows,$@),windows,$(if $(findstring darwin,$@),darwin,linux)) \
		GOARCH=$(if $(findstring arm64,$@),arm64,amd64)

build-docker:
	$(DOCKER) build \
	  --platform linux/$(GOARCH) \
	  --target=$(if $(TARGET),$(TARGET),release) \
	  --progress=plain \
	  --build-arg=GORELEASER_IMAGE=$(GORELEASER_IMAGE) \
	  --build-arg=GORELEASER_VERSION=$(GORELEASER_VERSION) \
	  --build-arg=GOPRIVATE=$(GOPRIVATE) \
	  $(NETRC_SECRET) \
	  --tag $(XION_IMAGE) .

build-docker-arm64 build-docker-amd64:
	$(MAKE) build-docker \
		GOARCH=$(if $(findstring arm64,$@),arm64,amd64) \
		XION_IMAGE="xiond:$(GOARCH)"

build-heighliner build-heighliner-amd64 build-heighliner-arm64:
	$(MAKE) build-docker \
		GOARCH=$(if $(findstring arm64,$@),arm64,$(if $(findstring amd64,$@),amd64,$(GOARCH))) \
		TARGET=heighliner

release-snapshot:
	$(DOCKER) run --rm \
		--env "GORELEASER_KEY=$(GORELEASER_KEY)" \
		$(GOTOOLCHAIN_ENV) \
		--volume $(CURDIR):/root/go/src/github.com/burnt-network/xion \
		--workdir /root/go/src/github.com/burnt-network/xion \
		$(GORELEASER_CROSS_IMAGE):$(GORELEASER_CROSS_VERSION) \
		release --config .goreleaser/release.yaml --snapshot --clean

release:
	$(DOCKER) run --rm \
		--env "GORELEASER_KEY=$(GORELEASER_KEY)" \
		$(GOTOOLCHAIN_ENV) \
		--volume $(CURDIR):/root/go/src/github.com/burnt-network/xion \
		--workdir /root/go/src/github.com/burnt-network/xion \
		$(GORELEASER_CROSS_IMAGE):$(GORELEASER_CROSS_VERSION) \
		release --config .goreleaser/release.yaml --auto-snapshot --clean

# Help targets for build module
help-build-brief:
	@echo "  build                      Build the xiond binary"

help-build:
	@echo "Build targets:"
	@echo "  install                    Install the xiond binary"
	@echo "  build                      Build the xiond binary"
	@echo "  build-all                  Build all platforms using Docker"
	@echo "  build-local                Build for local platform using Docker"
	@echo "  build-linux-amd64          Build for Linux AMD64"
	@echo "  build-linux-arm64          Build for Linux ARM64"
	@echo "  build-darwin-amd64         Build for Darwin AMD64"
	@echo "  build-darwin-arm64         Build for Darwin ARM64"
	@echo "  build-windows-amd64        Build for Windows AMD64"
	@echo "  build-docker               Build Docker image"
	@echo "  build-heighliner           Build using Heighliner"
	@echo "  release-snapshot           Create release snapshot"
	@echo "  release                    Create production release"
	@echo ""

.PHONY: install build build-all build-local build-docker release-snapshot release \
        build-linux-arm64 build-linux-amd64 build-darwin-amd64 build-darwin-arm64 build-windows-amd64 \
        build-docker-arm64 build-docker-amd64 build-heighliner build-heighliner-amd64 build-heighliner-arm64 \
        help-build help-build-brief
