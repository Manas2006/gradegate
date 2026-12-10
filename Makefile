.PHONY: build test demo compare bench clean

build:
	go build -o bin/ ./cmd/...

test:
	go test -race ./...

# Live dashboard plus one replayed deadline. Pass gateway flags with ARGS="...".
demo:
	./scripts/demo.sh $(ARGS)

# Same deadline against seven egress configurations; writes results/comparison.md.
compare:
	./scripts/compare.sh

# Platform-scale simulation with real port ranges and TIME_WAIT.
bench:
	go run ./cmd/natbench

clean:
	rm -rf bin results/*.json
