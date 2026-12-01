.PHONY: all public extension test fmt vet check clean antlr-public antlr-ext dashboard-css

APP_NAME := urphin
BUILD_DIR := build
TAILWIND_VERSION := 4.3.5
DASHBOARD_CSS := tui/dashboard/build/dashboard.css
DASHBOARD_CSS_INPUT := tui/dashboard/tailwind.css
DASHBOARD_CSS_SOURCES := $(wildcard tui/dashboard/templates/*.html) tui/dashboard/static/dashboard.js

all: check public

# Public generation needs code-state .g4; extension generation needs real names.
antlr-public:
	./antlr_generate.sh public

antlr-ext:
	@test -d extension || (echo "Error: extension submodule is missing"; exit 1)
	./antlr_generate.sh extension

dashboard-css: $(DASHBOARD_CSS)

$(DASHBOARD_CSS): $(DASHBOARD_CSS_INPUT) $(DASHBOARD_CSS_SOURCES) Makefile
	mkdir -p $(@D)
	npx --yes --package=tailwindcss@$(TAILWIND_VERSION) --package=@tailwindcss/cli@$(TAILWIND_VERSION) -c 'NODE_PATH="$$(dirname "$$(dirname "$$(command -v tailwindcss)")")" tailwindcss -i $(DASHBOARD_CSS_INPUT) -o $@ --minify'
	touch $@

# Build without the extensions submodule
public: dashboard-css
	mkdir -p $(BUILD_DIR)
	./antlr_generate.sh public go build -tags public -o $(BUILD_DIR)/$(APP_NAME) ./tui

# Build with the extensions submodule
build-extension: antlr-ext dashboard-css
	mkdir -p $(BUILD_DIR)
	go build -tags extension -o $(BUILD_DIR)/$(APP_NAME)-ext ./tui

strip: build-extension
	strip $(BUILD_DIR)/$(APP_NAME)-ext 

extension: strip

# Run all tests
test: dashboard-css
	go test $$(go list ./... | grep -v '/extension/')
	@if [ -d extension ] && [ -n "$$(ls -A extension)" ]; then go test -tags extension ./extension/...; fi

# Format Go source files
fmt:
	gofmt -w $$(find . -type f -name '*.go' -not -path './.git/*' -not -path './extension/mktfeed/*/*/*' -not -path '*/generated/*')

# Check formatting without modifying files
fmt-check:
	@test -z "$$(gofmt -l $$(find . -type f -name '*.go' -not -path './.git/*' -not -path './extension/mktfeed/*/*/*' -not -path '*/generated/*'))" \
		|| (echo "Go files need formatting; run 'make fmt'"; exit 1)

# Static analysis
vet:
	go vet $$(go list ./... | grep -v /generated)

# Common development checks
check: fmt-check test vet

# Remove build artifacts
clean:
	rm -rf $(BUILD_DIR) tui/dashboard/build

