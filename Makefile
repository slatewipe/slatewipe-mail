.PHONY: build test lint check fuzz

build: ## Build ./slatewipe-mail
	go build -o slatewipe-mail .

test: ## All tests; they need no network and no mailbox
	go test -race ./...

lint:
	golangci-lint run

check: lint test ## Before every commit

fuzz: ## Broken mails must not crash the tool
	go test ./internal/mailbox -run XXX -fuzz FuzzParse -fuzztime 30s
