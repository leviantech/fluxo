PKGS=./...
COVER_OUT=coverage.out

.PHONY: test test-agent test-mcp test-all clean cover-html

test:
	go test -cover -coverprofile=$(COVER_OUT) $(PKGS)
	@go tool cover -func=$(COVER_OUT) | grep total

test-agent:
	cd agent && go test -cover ./...

test-mcp:
	cd mcp && go test -cover ./...

test-all: test test-agent test-mcp

cover-html:
	go tool cover -html=$(COVER_OUT) -o coverage.html

clean:
	rm -f $(COVER_OUT) coverage.html
