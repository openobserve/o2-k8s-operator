VERSION    ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT     ?= $(shell git rev-parse HEAD 2>/dev/null || echo unknown)
BUILD_DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
IMG        ?= o2operator:dev
LDFLAGS    := -s -w -X main.version=$(VERSION) -X main.gitCommit=$(COMMIT) -X main.buildDate=$(BUILD_DATE)

GOLANGCI_LINT_VERSION ?= v2.16.0

.PHONY: all
all: build

.PHONY: build
build: operator

.PHONY: operator
operator:
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/manager ./cmd/operator

.PHONY: test
test:
	go test ./... -timeout 300s

.PHONY: vet
vet:
	go vet ./...

.PHONY: lint
lint:
	golangci-lint run ./...

.PHONY: fmt
fmt:
	gofmt -s -w .

# Regenerates manifests/crds.yaml and manifests/install.yaml from the numbered files.
.PHONY: manifests
manifests:
	scripts/bundle-manifests.sh

# Renders templates/ into docs/, with field tables from the CRD schemas, and copies the verified examples into the skill.
.PHONY: docs
docs:
	go run ./internal/tools/crddocs
	scripts/sync-skill-examples.sh

# The Helm chart (github.com/openobserve/openobserve-helm-chart) has the RBAC, webhooks and settings of manifests/.
.PHONY: chart-parity
chart-parity:
	scripts/chart-parity.sh

.PHONY: docker-build
docker-build:
	docker build --build-arg VERSION=$(VERSION) --build-arg GIT_COMMIT=$(COMMIT) --build-arg BUILD_DATE=$(BUILD_DATE) -t $(IMG) .

# Runs the operator against the current kubeconfig context without webhooks.
.PHONY: run
run:
	go run ./cmd/operator --enable-webhooks=false

# Spins up kind + OpenObserve, installs the operator (INSTALL_METHOD=helm|manifests) and applies the examples. See test/e2e/README.md.
.PHONY: e2e
e2e:
	test/e2e/run.sh

# Runs the operator in kind against a real OpenObserve (O2_E2E_ENDPOINT/ORG/USERNAME/PASSWORD); creates only
# o2e2e_<time>_<rand> objects and fails unless everything else on the server is unchanged. See test/e2e/README.md.
.PHONY: e2e-remote
e2e-remote:
	test/e2e/remote.sh

.PHONY: tidy
tidy:
	go mod tidy

.PHONY: clean
clean:
	rm -rf bin/ dist/
