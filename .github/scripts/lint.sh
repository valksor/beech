#!/bin/sh
# Checks the code, the scripts and the workflows. "go run" checks each tool against the checksum database of Go.
set -eux

unformatted=$(gofmt -l .)
test -z "$unformatted"
go vet ./...
go mod tidy -diff
shellcheck scripts/*.sh .github/scripts/*.sh
go run github.com/rhysd/actionlint/cmd/actionlint@v1.7.12
go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0 run ./...
go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...
