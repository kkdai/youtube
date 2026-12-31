FILES_TO_FMT      ?= $(shell find . -path ./vendor -prune -o -name '*.go' -print)
LOGLEVEL	?= debug
GOLANGCI_LINT_VERSION ?= v2.15.0

## help: Show makefile commands
.PHONY: help
help: Makefile
	@echo "---- Project: kkdai/youtube ----"
	@echo " Usage: make COMMAND"
	@echo
	@echo " Management Commands:"
	@sed -n 's/^##//p' $< | column -t -s ':' |  sed -e 's/^/ /'
	@echo

## build: Build project
.PHONY: build
build:
	goreleaser release --clean

## deps: Ensures fresh go.mod and go.sum
.PHONY: deps
deps:
	go mod tidy
	go mod verify

## lint: Run golangci-lint check
.PHONY: lint
lint:
	command -v golangci-lint || go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
	echo "golangci-lint checking..."
	golangci-lint run --timeout=30m ./cmd/... ./...
	go vet ./...

## format: Formats Go code
.PHONY: format
format:
	@echo ">> formatting code"
	@gofmt -s -w $(FILES_TO_FMT)

## test-unit: Run all Youtube Go unit tests
.PHONY: test-unit
test-unit:
	LOGLEVEL=${LOGLEVEL} go test -v -cover ./...

## test-integration: Run all Youtube Go integration tests
.PHONY: test-integration
test-integration:
	mkdir -p output
	rm -f output/*
	LOGLEVEL=${LOGLEVEL} ARTIFACTS=output go test -v -race -covermode=atomic -coverprofile=coverage.out -tags=integration ./...
	LOGLEVEL=${LOGLEVEL} ARTIFACTS=output go test -v -p 1 -tags=integration -run '^(TestTVClientDownloadCipheredStream|TestKnownAnswerVectors|TestSignedIn)$$' . ./internal/ejs

.PHONY: coverage.out
coverage.out:

## clean: Clean files and downloaded videos from builds during development
.PHONY: clean
clean:
	rm -rf dist *.mp4 *.mkv
