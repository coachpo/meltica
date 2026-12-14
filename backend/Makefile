MIGRATE_BIN ?= go run ./cmd/migrate
COVERAGE_FILE ?= coverage.out
TEST_TIMEOUT ?= 30s
# PostgreSQL startup is shared by tests within a package, not across
# packages. Bound simultaneous container starts, not t.Parallel or -race.
TEST_PACKAGES ?= 4
TEST_FLAGS = -race -count=1 -timeout=$(TEST_TIMEOUT) -p $(TEST_PACKAGES)

.PHONY: test bench lint vet tidy build build-linux-arm64 clean coverage check-coverage run migrate migrate-down sqlc

lint:
	golangci-lint run --config .golangci.yml

vet:
	go vet ./...

test:
	go test $(TEST_FLAGS) ./...

# Include real use of each package by the gateway and contract tests.
coverage:
	go test $(TEST_FLAGS) -coverpkg=./... -coverprofile="$(COVERAGE_FILE)" ./...
	$(MAKE) check-coverage

# A block can appear in the profiles of several test binaries. Count it once
# if any suite exercised it; never compare a rounded display percentage.
check-coverage:
	@go tool cover -func="$(COVERAGE_FILE)" >/dev/null
	@awk ' \
	  NR == 1 { if ($$1 != "mode:") exit 1; next } \
	  !($$1 in size) { size[$$1] = $$2; total += $$2 } \
	  $$3 > 0 && !hit[$$1]++ { covered += $$2 } \
	  END { \
	    if (!total) { print "ERROR: empty coverage profile"; exit 1 } \
	    printf "Total coverage: %d/%d = %.3f%% (TS-01 requires at least 70%%)\n", covered, total, 100*covered/total; \
	    if (100*covered < 70*total) exit 1 \
	  }' "$(COVERAGE_FILE)"

bench:
	go test -bench . -benchmem ./...

build:
	go build -o bin/ ./cmd/...

build-linux-arm64:
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o bin/linux-arm64/ ./cmd/...

tidy:
	go mod tidy

clean:
	rm -f bin/gateway bin/migrate bin/linux-arm64/gateway bin/linux-arm64/migrate coverage.out coverage.html

run:
	go run ./cmd/gateway $(if $(CONFIG_FILE),-config "$(CONFIG_FILE)")

migrate:
	$(MIGRATE_BIN) up

migrate-down:
	$(MIGRATE_BIN) down 1

sqlc:
	sqlc generate
