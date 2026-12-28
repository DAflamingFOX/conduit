.PHONY: build console check test

build: console
	go build -o bin/ ./cmd/server ./cmd/worker

web/node_modules/.package-lock.json: web/package.json web/package-lock.json
	npm --prefix web ci --no-fund --no-audit

console: web/node_modules/.package-lock.json
	npm --prefix web run build

check: console
	npm --prefix web run check
	go vet ./...

test: console
	go test ./...
