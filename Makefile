.PHONY: test test-short lint proto build load

build:
	go build -o bin/fleetd ./cmd/fleetd
	go build -o bin/robotsim ./cmd/robotsim

# Includes the PostgreSQL contract test, which downloads and starts a real
# PostgreSQL on first run.
test:
	go test -race ./...

test-short:
	go test -race -short ./...

lint:
	@test -z "$$(gofmt -l .)" || { gofmt -l .; echo "gofmt needed"; exit 1; }
	go vet ./...

# The plugins are pinned in go.mod as tool dependencies, so generated code
# does not depend on what happens to be installed.
proto:
	go build -o bin/protoc-gen-go google.golang.org/protobuf/cmd/protoc-gen-go
	go build -o bin/protoc-gen-go-grpc google.golang.org/grpc/cmd/protoc-gen-go-grpc
	PATH="$(CURDIR)/bin:$$PATH" protoc -I proto \
		--go_out=. --go_opt=module=github.com/Ahngbeom/fleet-control \
		--go-grpc_out=. --go-grpc_opt=module=github.com/Ahngbeom/fleet-control \
		proto/fleet/v1/link.proto

load:
	scripts/load.sh 100 100ms 20
