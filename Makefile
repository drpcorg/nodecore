-include .env
export

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
GIT_SHA ?= $(shell git rev-parse --short HEAD 2>/dev/null || true)
LDFLAGS := -X github.com/drpcorg/nodecore/internal/buildinfo.Version=$(VERSION) -X github.com/drpcorg/nodecore/internal/buildinfo.GitSHA=$(GIT_SHA)

.PHONY: stats-proto-gen
stats-proto-gen:
	protoc -I internal/stats/protobuf \
    		--proto_path=internal/stats/protobuf \
    		--go_out=internal/stats/api \
    		--go-grpc_out=internal/stats/api \
    		stats_request.proto


.PHONY: generate-networks
generate-networks:
	go run cmd/chains/init_chains.go

# Regenerates internal/quorum/provider_keys.yaml from the provider-config of
# the infra repo. Needs sops access to configs/provider-config/secrets.yaml.
.PHONY: provider-keys
provider-keys:
	@test -n "$(INFRA)" || { echo "set INFRA=<path to the infra repo>" >&2; exit 1; }
	sops -d --extract '["rsaKeys"]' $(INFRA)/configs/provider-config/secrets.yaml | \
		go run ./cmd/genproviderkeys -values $(INFRA)/configs/provider-config/values.yaml -keys -

# Converts a dshackle config into a nodecore one; the report of what was not carried over
# goes to stderr. FORCE=1 overwrites an existing OUT file; any other value does not.
#   make convert-dshackle IN=/path/dshackle.yaml OUT=/path/nodecore.yml
.PHONY: convert-dshackle
convert-dshackle: generate-networks
	@go run ./cmd/dshackle-convert -in "$(IN)" -out "$(OUT)" $(if $(filter 1,$(FORCE)),-force)

# The golangci-lint version of CI (.github/workflows/lint.yml); Renovate
# updates both places.
GOLANGCI_LINT_VERSION ?= v2.16.0

# Installs the git hooks of lefthook.yml and the tools they call. gitleaks is
# not installed: it runs with `go tool` from tools/gitleaks, built here once.
.PHONY: init
init:
	go install github.com/evilmartians/lefthook/v2@v2.3.3
	go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
	.github/scripts/install-arbitre.sh "$$(go env GOPATH)/bin"
	go tool -modfile=tools/gitleaks/go.mod gitleaks version
	lefthook install

.PHONY: lint
lint: generate-networks
	golangci-lint run ./...

.PHONY: test
test: generate-networks
	go test -race -p 8 ./...

E2E_VERSION ?= e2e-version
E2E_GIT_SHA ?= e2e-git-sha


.PHONY: build-e2e-images
build-e2e-images:
	docker build -t nodecore-e2e:latest --build-arg VERSION=$(E2E_VERSION) --build-arg GIT_SHA=$(E2E_GIT_SHA) .
	docker build -t nodecore-e2e-hardhat:latest test/e2e/internal/hardhat


.PHONY: test-e2e-grpc
test-e2e-grpc: build-e2e-images
	go test -tags=e2e ./test/e2e/grpc -count=1 -timeout=20m -v

.PHONY: test-e2e-http
test-e2e-http: build-e2e-images
	go test -tags=e2e ./test/e2e/http -count=1 -timeout=20m -v

.PHONY: test-e2e
test-e2e: build-e2e-images
	go test -tags=e2e ./test/e2e/grpc -count=1 -timeout=20m -v
	go test -tags=e2e ./test/e2e/http -count=1 -timeout=20m -v

.PHONY: build
build: generate-networks
	go build -ldflags "$(LDFLAGS)" -o $(PWD)/nodecore cmd/nodecore/main.go

# Binaries for the GitHub release, cross-compiled from any host (no macOS
# machine needed), with the same flags as the Docker image: static (no cgo, so
# no glibc version or musl dependency), -trimpath, stripped.
RELEASE_PLATFORMS ?= linux/amd64 linux/arm64 darwin/amd64 darwin/arm64

.PHONY: build-release
build-release: generate-networks
	@for p in $(RELEASE_PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; out=dist/nodecore-$$os-$$arch; \
		echo "building $$out"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath \
			-ldflags "-s -w $(LDFLAGS)" -o $$out ./cmd/nodecore || exit 1; \
	done

.PHONY: setup
setup:
	go mod tidy

.PHONY: run
run:
	go run ./cmd/nodecore/main.go
