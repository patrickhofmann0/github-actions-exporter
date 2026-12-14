.PHONY: build test vet lint docker compose-up
build:
	go build -o bin/github-actions-exporter ./cmd/github-actions-exporter
test:
	go test -race ./...
vet:
	go vet ./...
lint:
	golangci-lint run ./...
docker:
	docker build -t github-actions-exporter .
compose-up:
	docker compose -f deploy/compose/compose.yml up --build
