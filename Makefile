STATICCHECK := honnef.co/go/tools/cmd/staticcheck@v0.8.2

.PHONY: build check fmt lint test

build:
	go build -o mcfleet .

check: lint test

fmt:
	gofmt -w main.go internal presets

lint:
	@files="$$(gofmt -l main.go internal presets)"; \
		test -z "$$files" || { echo "gofmt が必要なファイルがある（make fmt）: $$files"; exit 1; }
	go vet ./...
	go run $(STATICCHECK) ./...

test:
	go test -race ./...
