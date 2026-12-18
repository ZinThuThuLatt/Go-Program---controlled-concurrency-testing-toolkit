.PHONY: all build test race vet fmt bench demo clean

all: fmt vet test

build:
	go build -o bin/goconc ./cmd/goconc

test:
	go test ./...

# Run the tests under Go's built-in race detector (ThreadSanitizer-based).
race:
	go test -race -count=1 ./...

vet:
	go vet ./...

fmt:
	@test -z "$$(gofmt -l .)" || (echo "gofmt needed on:"; gofmt -l .; exit 1)

# Score both scheduling strategies on every benchmark program.
bench:
	go run ./cmd/goconc bench -seeds 300

demo:
	go run ./cmd/goconc run -prog flag-publish -trace
	go run ./cmd/goconc scan internal/scan/testdata/bad_sync.go || true

clean:
	rm -rf bin
