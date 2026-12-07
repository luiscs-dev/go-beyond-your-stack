.PHONY: fmt vet lint test run

fmt:
	gofmt -w .

vet:
	go vet ./...

lint:
	staticcheck ./...

test:
	go test ./...

run:
	go run ./cmd/server
