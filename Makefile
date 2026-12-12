# OwlCNI developer entry points. Run `make help` for the list.

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X github.com/kKEo/owlcni/internal/buildinfo.Version=$(VERSION)
BIN     := bin
CMDS    := owlcni owlcni-agent owlctl

.PHONY: help build test test-netns lint fmt tidy clean lab lab-status lab-reset lab-down lab-install lab-uninstall lab-calls lab-state lab-observe lab-events lab-logs image demo test-guides test-cnitool test-e2e

help: ## Show this help
	@grep -hE '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-14s %s\n", $$1, $$2}'

build: ## Build all binaries into ./bin
	@mkdir -p $(BIN)
	@for c in $(CMDS); do \
		echo "go build $$c"; \
		CGO_ENABLED=0 go build -ldflags "$(LDFLAGS)" -o $(BIN)/$$c ./cmd/$$c || exit 1; \
	done

test: ## Run unit tests (no root needed)
	go test -race ./...

# The netns tests create real bridges, veth pairs and network namespaces. They
# need root on Linux, so they run in a privileged container; that also makes
# them work from macOS. The two volumes keep Go's caches between runs.
# The container tool: podman, or docker with CONTAINER_TOOL=docker.
CONTAINER_TOOL ?= podman
export CONTAINER_TOOL
# A podman machine (macOS) is rootless by default, and rootless containers can
# neither run kind nodes nor mount /sys for `ip netns`. The machine also offers
# a rootful connection, named <machine>-root; use it when there is one.
ifeq ($(CONTAINER_TOOL),podman)
ifndef CONTAINER_CONNECTION
PODMAN_ROOT := $(shell podman system connection list --format '{{.Name}}' 2>/dev/null | grep -e '-root$$' | head -1)
ifneq ($(PODMAN_ROOT),)
export CONTAINER_CONNECTION := $(PODMAN_ROOT)
endif
endif
endif
GO_IMAGE ?= docker.io/library/golang:$(shell awk '/^go /{print $$2}' go.mod)
NETNS_PKGS ?= ./pkg/iface/... ./pkg/cni/... ./pkg/route/...
# For example NETNS_FLAGS='-v -run Overhead' to read the recorder's cost per ADD.
NETNS_FLAGS ?=

test-netns: ## Run the tests that need root and Linux, in a privileged container
	$(CONTAINER_TOOL) run --rm --privileged \
		-v "$(CURDIR)":/src -w /src \
		-v owlcni-gomod:/go/pkg/mod -v owlcni-gocache:/root/.cache/go-build \
		$(GO_IMAGE) sh -c 'export DEBIAN_FRONTEND=noninteractive; apt-get update -qq >/dev/null && apt-get install -y -qq iputils-ping iproute2 nftables >/dev/null 2>&1 && go test -tags netns -count=1 $(NETNS_FLAGS) $(NETNS_PKGS)'

test-cnitool: ## Drive the plugin with cnitool, the reference CNI runtime, in a privileged container
	$(CONTAINER_TOOL) run --rm --privileged \
		-v "$(CURDIR)":/src -w /src \
		-v owlcni-gomod:/go/pkg/mod -v owlcni-gocache:/root/.cache/go-build \
		$(GO_IMAGE) ./lab/cnitool.sh

test-e2e: ## Test OwlCNI on the lab: pods across nodes, Services, cleanup, traces (needs `make lab lab-install`; ROUTING=static|vxlan switches the lab first)
	$(if $(ROUTING),OWLCNI_ROUTING=$(ROUTING) ./lab/lab.sh configure)
	OWLCNI_E2E_ROUTING=$(ROUTING) go test -tags e2e -count=1 -timeout 20m $(E2E_FLAGS) ./test/e2e/...

lint: ## Run golangci-lint for this machine and for Linux, where the netlink code lives
	golangci-lint run ./...
	GOOS=linux golangci-lint run --build-tags netns,e2e ./...

fmt: ## Format the code
	gofmt -w .

tidy: ## Tidy go.mod
	go mod tidy

clean: ## Remove build output
	rm -rf $(BIN)

lab: ## Create the 3-node kind lab (nodes stay NotReady until `make lab-install`)
	./lab/lab.sh up

demo: ## The whole story on a fresh lab, chapter by chapter (DEMO_PAUSE=0 runs it without stopping)
	./lab/demo.sh

test-guides: ## Run the commands of the lab guides, in order, on a fresh lab (GUIDES="04 05" for some, on the lab as it is)
	./lab/check-guides.sh $(GUIDES)

lab-status: ## Show lab nodes, their PodCIDRs and the kubelet's reason for Ready/NotReady
	./lab/lab.sh status

lab-reset: ## Delete and recreate the lab
	./lab/lab.sh reset

lab-down: ## Delete the lab
	./lab/lab.sh down

image: ## Build the agent's container image for the lab's nodes
	VERSION=$(VERSION) ./lab/lab.sh image

lab-install: ## Build the agent's image, load it onto the lab nodes and start the agent everywhere (ROUTING=static|vxlan, FAIL_STEP=name breaks one step)
	VERSION=$(VERSION) OWLCNI_FAIL_STEP=$(FAIL_STEP) OWLCNI_ROUTING=$(ROUTING) ./lab/lab.sh install

lab-observe: ## Start Jaeger and Prometheus in the lab and send the agents' traces to Jaeger
	VERSION=$(VERSION) OWLCNI_FAIL_STEP=$(FAIL_STEP) OWLCNI_ROUTING=$(ROUTING) ./lab/lab.sh observe

lab-events: ## Print every node's event log, one line per step (NODE=name for one node)
	./lab/lab.sh events $(NODE)

lab-logs: ## Print the agents' logs (NODE=name for one node)
	./lab/lab.sh logs $(NODE)

lab-uninstall: ## Remove the agent, the plugin and its config from the lab
	./lab/lab.sh uninstall

lab-calls: ## Print every node's log of CNI calls (NODE=name for one node)
	./lab/lab.sh calls $(NODE)

lab-state: ## Show each node's leases, attachment records and bridge (NODE=name for one node)
	./lab/lab.sh state $(NODE)

# --- Documentation site -----------------------------------------------------
# The books live in docs/guide/<book>/, one landing page above them. They are
# built with mdBook (a single static binary: https://github.com/rust-lang/mdBook/releases)
# and published to GitHub Pages by .github/workflows/docs.yml.

DOCS   := docs/guide
BOOKS  := user
BOOK   ?= user
MDBOOK ?= mdbook
PORT   ?= 8000

.PHONY: docs docs-check docs-build docs-serve docs-site docs-clean docs-diagrams

docs: docs-check docs-build ## Check the docs, then build the site into site/

docs-check: ## Check the docs' links and structure
	./scripts/docs-check.sh

docs-build: ## Build all books into site/ and copy the landing page and logo to the site root
	@command -v $(MDBOOK) >/dev/null || { echo "mdbook not found; install it (https://github.com/rust-lang/mdBook/releases) or set MDBOOK=/path/to/mdbook" >&2; exit 1; }
	@rm -rf site
	@for b in $(BOOKS); do $(MDBOOK) build $(DOCS)/$$b || exit 1; done
	@rm -f site/*/book.toml site/*/.gitbook.yaml
	@cp $(DOCS)/index.html $(DOCS)/logo.svg site/ && touch site/.nojekyll
	@echo "site built in site/"

docs-serve: ## Preview one book with live reload (BOOK=user)
	$(MDBOOK) serve $(DOCS)/$(BOOK) --open

docs-site: docs-build ## Build everything and serve the whole site from the landing page (PORT=8000)
	@echo "serving site/ at http://localhost:$(PORT)/ (Ctrl+C to stop)"
	@python3 -m http.server $(PORT) --bind 127.0.0.1 --directory site

docs-diagrams: ## Draw the docs' diagrams again from their specs (needs svggod)
	svggod render $(DOCS)/user/images/architecture.yaml -o $(DOCS)/user/images/architecture.svg \
		--theme '$(DOCS)/svg-theme/owl#auto' --effort high --previous $(DOCS)/user/images/architecture.svg --format text

docs-clean: ## Remove the built site
	rm -rf site

