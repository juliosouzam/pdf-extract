.PHONY: build lint format
build:
	mkdir -p ./bin
	CGO_ENABLED=0 go build -o ./bin/ocr ./cmd/ocr

lint:
	golangci-lint run

format:
	gofmt -w *.go ./cmd ./internal
