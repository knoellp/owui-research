# Every Go command runs in a container. The host needs only Docker and make.

IMAGE   ?= owui-research:local
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)

# Tool images come from the Dockerfile, the only place that pins versions.
stage_image = $(shell awk '$$1 == "FROM" && $$NF == "$(1)" { print $$(NF-2) }' Dockerfile)
GO_IMAGE    := $(call stage_image,build)
LINT_IMAGE  := $(call stage_image,lint)
GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.11.0

# Separate caches per user id, because the containers run as the calling user.
CACHE   := owui-research-cache-$(shell id -u)
USER_ID := $(shell id -u):$(shell id -g)
RUN = docker run --rm --user $(USER_ID) -v "$(CURDIR)":/src -w /src -v $(CACHE):/cache \
	-e HOME=/tmp -e GOCACHE=/cache/build -e GOMODCACHE=/cache/mod \
	-e GOLANGCI_LINT_CACHE=/cache/lint -e GOFLAGS=-buildvcs=false -e GOTOOLCHAIN=local

.PHONY: help build test vet lint fmt vuln fuzz tidy check docker smoke e2e test-live cache

help: ## list the targets
	@awk -F ':.*## ' '/^[a-z0-9-]+:.*## / { printf "%-8s %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

cache:
	@docker run --rm -v $(CACHE):/cache $(GO_IMAGE) chown $(USER_ID) /cache

build: cache ## build the binary into bin/
	$(RUN) -e CGO_ENABLED=0 $(GO_IMAGE) go build -trimpath \
		-ldflags "-s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT)" -o bin/ ./cmd/owui-research

test: cache ## unit and integration tests with the race detector
	$(RUN) $(GO_IMAGE) go test -race ./...

vet: cache ## go vet
	$(RUN) $(GO_IMAGE) go vet -tags e2e,live ./...

lint: cache ## golangci-lint, including formatting
	$(RUN) $(LINT_IMAGE) golangci-lint run ./...

fmt: cache ## format the code
	$(RUN) $(LINT_IMAGE) golangci-lint fmt ./...

vuln: cache ## known vulnerabilities (needs network)
	$(RUN) $(GO_IMAGE) go run $(GOVULNCHECK) ./...

check: vet lint test ## vet, lint and tests; run with -j to parallelize

docker: ## build the image
	docker build --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) -t $(IMAGE) .

smoke: ## check the built image with the Compose file (run "make docker" first)
	./deploy/smoke.sh

e2e: cache ## end-to-end tests with Open WebUI (run "make docker" first)
	$(RUN) -e CGO_ENABLED=0 $(GO_IMAGE) go build -o bin/ ./cmd/fakellm
	IMAGE=$(IMAGE) GO_IMAGE=$(GO_IMAGE) CACHE=$(CACHE) USER_ID=$(USER_ID) ./deploy/e2e.sh

test-live: cache ## tests against the real services (needs network, uses RESEARCH_*_KEY and _TOKEN if set)
	$(RUN) -e RESEARCH_NCBI_API_KEY -e RESEARCH_GITHUB_TOKEN -e RESEARCH_GITLAB_TOKEN -e RESEARCH_HF_TOKEN -e RESEARCH_OPENALEX_API_KEY \
		-e RESEARCH_GOOGLE_MAPS_PRIVATE_USE \
		$(GO_IMAGE) go test -tags live -count=1 -run Live -v ./cmd/owui-research

fuzz: cache ## run every fuzz test for 20 seconds
	$(RUN) $(GO_IMAGE) go test ./internal/security -run '^$$' -fuzz FuzzParse -fuzztime 20s -fuzzminimizetime 10x
	$(RUN) $(GO_IMAGE) go test ./internal/fetch -run '^$$' -fuzz FuzzClassify -fuzztime 20s -fuzzminimizetime 10x
	$(RUN) $(GO_IMAGE) go test ./internal/shape -run '^$$' -fuzz FuzzSplit -fuzztime 20s -fuzzminimizetime 10x
	$(RUN) $(GO_IMAGE) go test ./internal/engine/web -run '^$$' -fuzz FuzzExtract -fuzztime 20s -fuzzminimizetime 10x
	$(RUN) $(GO_IMAGE) go test ./internal/reader -run '^$$' -fuzz FuzzReader -fuzztime 20s -fuzzminimizetime 10x
	$(RUN) $(GO_IMAGE) go test ./internal/engine/places -run '^$$' -fuzz FuzzParse -fuzztime 20s -fuzzminimizetime 10x

tidy: cache ## update go.mod and go.sum
	$(RUN) $(GO_IMAGE) go mod tidy
