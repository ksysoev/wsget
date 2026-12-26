.PHONY: test e2e lint

test:
	go test --race ./...

# The tests build wsget themselves, so the test cache would miss changes in its code.
e2e:
	go test --race --count=1 --tags=e2e ./e2e/...

lint:
	golangci-lint run
