# Variables
DB_CONTAINER_NAME := "deed_postgres"
DB_USER           := "postgres"
DB_PASSWORD       := "my_secure_password"
DB_NAME           := "deed-commerce"
DB_PORT           := "5433"
DB_VOLUME         := "deed-postgres-v1"
PG_CONFIG_PATH    := "tests/postgres"
MIGRATIONS_PATH   := "tests/postgres/migrations"
DB_URL            := "postgres://" + DB_USER + ":" + DB_PASSWORD + "@127.0.0.1:" + DB_PORT + "/" + DB_NAME + "?sslmode=disable"
COVERAGE_FILE     := "coverage.out"
COVERAGE_HTML     := "coverage.html"

# Default behavior: Show help screen
default:
    just --list

# Install mermaid-cli via docker to generate ER diagrams
setup-mermaid:
    docker pull minlag/mermaid-cli:latest

# Install mermerd tool via Go
setup-mermerd:
    go install github.com/KarnerTh/mermerd@latest

# Install all the build and lint dependencies
setup: setup-mermaid setup-mermerd

# Start container, wait for DB, and apply migrations (ALL-IN-ONE)
env: db-up
    @echo "Waiting for PostgreSQL to be ready on port {{DB_PORT}}..."
    @until docker exec {{DB_CONTAINER_NAME}} pg_isready -U {{DB_USER}} -d {{DB_NAME}} > /dev/null 2>&1; do \
        sleep 1; \
    done
    @echo "PostgreSQL is ready! Running migrations..."
    just migrate-up
    @echo "Environment setup complete!"

# Complete tear down (stops container & deletes volume)
clean: db-down
    -docker volume rm {{DB_VOLUME}}

# Start the PostgreSQL container only
db-up:
    @if [ $(docker ps -aq -f name=^{{DB_CONTAINER_NAME}}$) ]; then \
        echo "Container {{DB_CONTAINER_NAME}} already exists. Starting it..."; \
        docker start {{DB_CONTAINER_NAME}} > /dev/null; \
    else \
        docker run --name {{DB_CONTAINER_NAME}} \
            --shm-size=2g \
            -e POSTGRES_PASSWORD={{DB_PASSWORD}} \
            -e POSTGRES_DB={{DB_NAME}} \
            -v {{DB_VOLUME}}:/var/lib/postgresql \
            -p {{DB_PORT}}:5432 \
            -d postgres:18 \
            -c shared_buffers=2GB \
            -c max_wal_size=16GB \
            -c checkpoint_timeout=15min \
            -c wal_buffers=64MB \
            -c maintenance_work_mem=512MB \
            -c synchronous_commit=off \
            -c max_connections=200 > /dev/null; \
    fi

# Stop and remove the database container
db-down:
    -docker stop {{DB_CONTAINER_NAME}}
    -docker rm {{DB_CONTAINER_NAME}}

# Stream database container logs
db-logs:
    docker logs -f {{DB_CONTAINER_NAME}}

# Run all pending migrations
migrate-up:
    migrate -path {{MIGRATIONS_PATH}} -database "{{DB_URL}}" up

# Roll back migrations (usage: just migrate-down 1)
migrate-down n="1":
    migrate -path {{MIGRATIONS_PATH}} -database "{{DB_URL}}" down {{n}}

# Check current database migration version
migrate-version:
    migrate -path {{MIGRATIONS_PATH}} -database "{{DB_URL}}" version

# Force set version (usage: just migrate-force 1)
migrate-force v:
    migrate -path {{MIGRATIONS_PATH}} -database "{{DB_URL}}" force {{v}}

# Build deed binary
build:
    go build -o deed

# Build cross-platform release archives + checksums into ./releases (same script CI uses to publish releases)
release-build:
    ./build

# Recreates test db & builds deed binary
build-env: clean env build

# Ingest 4 tables with 1 million rows (use this for basic sanity)
run: build-env
    ./deed seed \
        --dsn "{{DB_URL}}" \
        --tables=proof_verifications,system_event_logs \
        --count=1000000 \
        --config=tests/postgres/deed.json

# Ingest one table with 20M rows
load: build-env
    ./deed seed \
        --dsn "{{DB_URL}}" \
        --tables=warehouse_shelf_grid \
        --count=67000000 \
        --config=tests/postgres/deed.json

# Run unit-tests suite
test:
    go test -race ./... -coverpkg=./... -coverprofile={{COVERAGE_FILE}}

# Print a per-function coverage summary in the terminal (always runs tests first, so it's never stale)
coverage-summary: test
    go tool cover -func={{COVERAGE_FILE}}

# Generate an HTML coverage report (always runs tests first, so it's never stale)
coverage: test
    go tool cover -html {{COVERAGE_FILE}} -o {{COVERAGE_HTML}}
    @echo "==> Coverage report written to {{COVERAGE_HTML}}"

# Run one fuzz target for a bounded duration (usage: just fuzz ./pkg/calc FuzzMod128 15s)
fuzz pkg target time="15s":
    go test {{pkg}} -fuzz={{target}} -fuzztime={{time}}

# Run every fuzz target in the repo briefly, one after another — Go can only
# fuzz one target per process, so this discovers every FuzzXxx function and
# loops rather than hardcoding the list (usage: just fuzz-all 15s)
fuzz-all time="15s":
    #!/usr/bin/env bash
    set -euo pipefail
    grep -rlE '^func Fuzz[A-Za-z0-9_]+\(f \*testing\.F\)' --include='*_test.go' . | sort | while read -r file; do
        pkg="$(dirname "$file")"
        grep -oE '^func Fuzz[A-Za-z0-9_]+' "$file" | sed 's/^func //' | while read -r name; do
            echo "==> fuzzing $name in $pkg"
            go test "$pkg" -fuzz="^${name}\$" -fuzztime={{time}}
        done
    done

# Install the deed binary locally in /usr/local/bin
install: build
    @echo "==> Deploying binary to /usr/local/bin"
    @if [ -w /usr/local/bin ]; then \
            cp deed /usr/local/bin/deed; \
    else \
            sudo cp deed /usr/local/bin/deed; \
    fi
    @echo "==> Successfully installed binary!"