set shell := ["bash", "-euo", "pipefail", "-c"]

# List the recipes
default:
    @just --list

# Install project dependencies and the Git hooks (the dev container has the pinned tools)
setup:
    go mod download
    pre-commit install

# Format code in place
fmt:
    gofmt -w .

# Check code, scripts and workflows without modifying them
lint:
    @files="$(gofmt -l .)"; if [[ -n "$files" ]]; then echo "run 'just fmt' to format:"; echo "$files"; exit 1; fi
    go vet ./...
    git diff --check HEAD
    shellcheck scripts/*.sh
    actionlint

# Run the tests
test:
    go test ./...

# Run the tests with the race detector
race:
    go test -race ./...

# Run every check needed before review
check: lint test race

# Scan the Git history for secrets and the dependencies for known vulnerabilities
scan:
    gitleaks git --redact --no-banner .
    govulncheck ./...

# Build the harness into bin/
build:
    go build -o bin/harness ./cmd/harness

# Run the harness locally, for example: just run -version
run *args:
    go run ./cmd/harness {{ args }}

# Remove build output and caches
clean:
    rm -rf bin dist
    go clean -cache -testcache
