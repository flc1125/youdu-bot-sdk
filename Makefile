GO ?= go
GOLANGCI_LINT ?= $(GO) tool -modfile=tools/go.mod golangci-lint

.PHONY: lint lint-fix check-mod test check-clean-work

lint:
	$(GO) -C tools mod tidy -diff
	$(GOLANGCI_LINT) config verify
	$(GOLANGCI_LINT) run $(ARGS)

lint-fix:
	$(GOLANGCI_LINT) run --fix $(ARGS)

check-mod:
	$(GO) mod tidy -diff

test:
	$(GO) test -race ./...

check-clean-work:
	@status="$$(git status --porcelain --untracked-files=normal)" || exit $$?; \
	if test -n "$$status"; then \
		printf '%s\n' 'Working tree contains changes.' "$$status"; \
		exit 1; \
	fi
