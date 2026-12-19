.PHONY: build web test
build: web
	CGO_ENABLED=0 go build -trimpath -o schema-comparison ./cmd/schema-comparison

web:
	npm --prefix web ci --no-audit --no-fund
	npm --prefix web run build

test: web
	npm --prefix web test
	go test -race -count=1 ./...
	go vet ./...
