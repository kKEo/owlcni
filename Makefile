# OwlCNI developer entry points. Run `make help` for the list.

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X github.com/kKEo/owlcni/internal/buildinfo.Version=$(VERSION)
BIN     := bin
CMDS    := owlcni owlcni-agent owlctl

.PHONY: help build test lint fmt tidy clean lab lab-status lab-reset lab-down lab-install lab-uninstall lab-calls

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

lint: ## Run golangci-lint
	golangci-lint run ./...

fmt: ## Format the code
	gofmt -w .

tidy: ## Tidy go.mod
	go mod tidy

clean: ## Remove build output
	rm -rf $(BIN)

lab: ## Create the 3-node kind lab (nodes stay NotReady until `make lab-install`)
	./lab/lab.sh up

lab-status: ## Show lab nodes, their PodCIDRs and the kubelet's reason for Ready/NotReady
	./lab/lab.sh status

lab-reset: ## Delete and recreate the lab
	./lab/lab.sh reset

lab-down: ## Delete the lab
	./lab/lab.sh down

lab-install: ## Build owlcni for the lab nodes and copy it and its config onto them
	VERSION=$(VERSION) ./lab/lab.sh install

lab-uninstall: ## Remove owlcni and its config from the lab nodes
	./lab/lab.sh uninstall

lab-calls: ## Print every node's log of CNI calls (NODE=name for one node)
	./lab/lab.sh calls $(NODE)
