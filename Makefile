# Build and check uBixShepherd. CI runs the same targets.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/ubixsys/ubixshepherd/internal/version.Version=$(VERSION)
TARGETS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64

# Core code must not name a product: product knowledge lives in packs.
CORE_DIRS := cmd internal
PRODUCT_PATTERN := ubixcore|ubixvault|ubixops|replikate|ubixos

PREFIX ?= $(HOME)/.local/bin
# How long `make install` waits for running agents before it restarts the daemon (0: at once).
DRAIN_TIMEOUT ?= 10m

# Go packages: web/node_modules can hold Go code of its own, which is not ours to check.
GO_PKGS := ./cmd/... ./internal/...

# Tests to skip, as names joined by `|`. The GitHub Windows job sets this (see ci.yml); empty elsewhere.
GO_TEST_SKIP ?=
GO_TEST_FLAGS := $(if $(GO_TEST_SKIP),-skip '^($(GO_TEST_SKIP))$$')

# The built web UI is embedded from here (internal/webui). Only its .gitignore is tracked.
WEBUI_DIR := internal/webui/app

.PHONY: build web install test check check-go check-keep-going core-boundary script-check web-check cross dist release-notes clean

# Build the web UI (web/) into the binary. It needs Node 22 or later; without npm, or
# with NO_WEB=1, the binary builds without a fresh UI and serves whatever is in
# $(WEBUI_DIR), or a page saying the UI is not built.
web:
	@if [ -n "$(NO_WEB)" ]; then \
		echo "NO_WEB is set: not building the web UI"; \
	elif command -v npm >/dev/null 2>&1; then \
		(cd web && { [ -d node_modules ] || npm ci --no-audit --no-fund; } && npm run build) || exit 1; \
		find $(WEBUI_DIR) -mindepth 1 -maxdepth 1 ! -name .gitignore -exec rm -rf {} + && \
		cp -R web/dist/. $(WEBUI_DIR)/ && echo "web UI built into $(WEBUI_DIR)"; \
	else \
		echo "npm not found: building without a fresh web UI (needs Node 22 or later)"; \
	fi

build: web
	CGO_ENABLED=0 go build -ldflags '$(LDFLAGS)' -o bin/shepherd ./cmd/shepherd

# Copy the binary to a stable path (the one `shepherd daemon install` should register),
# replacing it atomically, and restart the daemon if one is running so it runs the new
# build. The config is checked with the new binary first: a config key the new build
# rejects stops here, with the old binary and daemon still in place.
install: build
	@SHEPHERD_NO_AUTOSTART=1 bin/shepherd daemon check || { \
		echo "make install: the new build does not accept your config.yaml (see above);"; \
		echo "  nothing was installed and the running daemon was left alone. Fix the config and run make install again."; \
		exit 1; }
	@mkdir -p $(PREFIX)
	@# A new file renamed over the old one, never a copy into it: macOS kills a binary
	@# rewritten in place, since its old code signature stays cached.
	@rm -f $(PREFIX)/.shepherd.new && cp bin/shepherd $(PREFIX)/.shepherd.new && mv -f $(PREFIX)/.shepherd.new $(PREFIX)/shepherd
	@echo "installed $(PREFIX)/shepherd ($(VERSION))"
	@if SHEPHERD_NO_AUTOSTART=1 $(PREFIX)/shepherd daemon status | grep -q 'running, pid'; then \
		echo "restarting the daemon: waiting up to $(DRAIN_TIMEOUT) for running agents (they are continued after); DRAIN_TIMEOUT=0 restarts at once"; \
		$(PREFIX)/shepherd daemon restart --drain --timeout $(DRAIN_TIMEOUT) && \
		echo "the daemon runs in the background now; watch it: tail -f $${SHEPHERD_HOME:-$$HOME/.shepherd}/daemon.log"; \
	fi

test:
	go test $(GO_TEST_FLAGS) $(GO_PKGS)

# The full gate: the Go checks plus the web checks. The GitLab go-check job and the GitHub
# old-git job run this inside containers with no Node, where web-check skips with a
# message. The web checks themselves run only where Node is present: the GitHub check
# job (typecheck, lint and tests) and the GitLab web-typecheck job (typecheck only).
check: check-go web-check

# The Go checks on their own: core-boundary, the install script, gofmt, vet, tests.
# Nothing in CI calls this yet; it is for a quick local run without the web checks.
check-go: core-boundary script-check
	@test -z "$$(gofmt -l cmd internal)" || { echo "gofmt needed:"; gofmt -l cmd internal; exit 1; }
	go vet $(GO_PKGS)
	go test $(GO_TEST_FLAGS) $(GO_PKGS)

# The web checks: typecheck, lint and tests (`npm --prefix web run check`), which need
# Node 22 or later. Without npm there is nothing to run them with. In CI or a container
# (the Go jobs run in containers with no Node, and a container does not forward CI into
# make) skip with a message; on a local machine a missing npm fails the gate loudly, so
# the local gate never quietly passes without the web checks.
web-check:
	@if command -v npm >/dev/null 2>&1; then \
		(cd web && { [ -d node_modules ] || npm ci --no-audit --no-fund; } && npm run check) || exit 1; \
	elif [ -n "$$CI" ] || [ -f /.dockerenv ]; then \
		echo "npm not found: skipping the web checks (the CI web jobs run them where Node is present)"; \
	else \
		echo "npm not found: the web checks need Node 22 or later"; \
		exit 1; \
	fi

# The keep-going checks (KEEP-C-01 to C-12 in the keep-going spec) are tests behind a
# build tag. They fail until the daemon-side drive lands, so this is not part of check.
# The -run pattern also picks up the existing untagged keep-going and stall tests in the
# package: they must keep passing alongside the checks.
check-keep-going:
	@go test -v -count=1 -tags keepgoing_checks ./internal/daemon -run 'KeepGoing|Stall|Linked|Unlinked' > .keepgoing-checks.log 2>&1; \
	status=$$?; grep -E '^(--- |ok|FAIL|panic)' .keepgoing-checks.log; \
	if [ $$status -ne 0 ] && ! grep -q -E '^--- ' .keepgoing-checks.log; then cat .keepgoing-checks.log; fi; \
	rm -f .keepgoing-checks.log; exit $$status

# The install script and the CI check script are not Go: parse them, so it cannot rot unseen.
script-check:
	@sh -n bin/install.sh && echo "install.sh parses."
	@bash -n .github/scripts/run-check.sh && echo "run-check.sh parses."

core-boundary:
	@if grep -rniE '$(PRODUCT_PATTERN)' $(CORE_DIRS); then \
		echo "Core code names a product; move it into a pack."; exit 1; \
	fi
	@echo "Core is product-free."

cross: web
	@for t in $(TARGETS); do \
		os=$${t%/*}; arch=$${t#*/}; ext=; [ $$os = windows ] && ext=.exe; \
		echo "build $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -ldflags '$(LDFLAGS)' \
			-o dist/shepherd-$$os-$$arch$$ext ./cmd/shepherd || exit 1; \
	done

# Release archives from the cross builds: one per target, each holding the binary, LICENSE
# and README.md (.tar.gz, or .zip for Windows), and SHA256SUMS over them. The release
# workflow runs this; run it locally to see exactly what a release would publish.
dist: cross
	@rm -rf dist/pkg dist/*.tar.gz dist/*.zip dist/SHA256SUMS
	@for t in $(TARGETS); do \
		os=$${t%/*}; arch=$${t#*/}; ext=; [ $$os = windows ] && ext=.exe; \
		name=shepherd-$(VERSION)-$$os-$$arch; \
		mkdir -p dist/pkg/$$name && \
		cp dist/shepherd-$$os-$$arch$$ext dist/pkg/$$name/shepherd$$ext && \
		cp LICENSE README.md dist/pkg/$$name/ || exit 1; \
		if [ $$os = windows ]; then \
			(cd dist/pkg && zip -qr ../$$name.zip $$name) || exit 1; \
		else \
			COPYFILE_DISABLE=1 tar -C dist/pkg -czf dist/$$name.tar.gz $$name || exit 1; \
		fi; \
		echo "package dist/$$name"; \
	done
	@rm -rf dist/pkg
	@cd dist && if command -v sha256sum >/dev/null; then sum='sha256sum'; else sum='shasum -a 256'; fi && \
		$$sum *.tar.gz *.zip > SHA256SUMS
	@echo "wrote dist/SHA256SUMS"

# Print the CHANGELOG section for VERSION (v0.1.0 reads "## [0.1.0]"), or fail if there
# is none. The release workflow uses it for the release notes.
release-notes:
	@awk -v v="$(patsubst v%,%,$(VERSION))" ' \
		index($$0, "## [" v "]") == 1 { found = 1; next } \
		found && /^## \[/ { exit } \
		found { print } \
		END { if (!found) { print "CHANGELOG.md has no section for " v > "/dev/stderr"; exit 1 } }' CHANGELOG.md

# Remove only build outputs: the binary, the cross and release artifacts, the web build
# and the embedded web UI. The scripts in bin/ (install.sh, promote.sh, ci/) are tracked
# sources and must stay.
clean:
	rm -f bin/shepherd
	rm -rf dist web/dist
	find $(WEBUI_DIR) -mindepth 1 -maxdepth 1 ! -name .gitignore -exec rm -rf {} +
