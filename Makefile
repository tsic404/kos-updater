# Local entry points for the kos-updater extension package. CI runs `lint`,
# `test`, `contract` and `cover`, one step per target; nothing here pushes or
# publishes.
SHELL := /bin/sh
GO ?= go

# COVERAGE_MIN is the statement rate the unit suite must reach. COVERAGE_FILE is
# the profile the gate reads; the denominator is every statement of the two
# production packages, zero-hit files included.
COVERAGE_MIN ?= 80
COVERAGE_FILE ?= coverage.out

.PHONY: all lint fmt-check vet test cover contract pack clean

all: lint test

# fmt-check fails on any file gofmt would rewrite, so a stale format cannot hide
# behind a passing test run.
fmt-check:
	@unformatted=$$(gofmt -l $$(git ls-files '*.go')); \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt required for:"; echo "$$unformatted"; exit 1; \
	fi

vet:
	$(GO) vet ./...

lint: fmt-check vet

test:
	$(GO) test ./pkg/... ./cmd/... -count=1

# cover runs the pure unit suites of the production packages and fails when
# their combined statement rate is below COVERAGE_MIN. The comparison happens on
# the raw counts, so a value rounding up to the threshold cannot pass.
cover:
	$(GO) test ./pkg/... ./cmd/... -count=1 -covermode=count -coverprofile=$(COVERAGE_FILE)
	@total=$$(awk 'NR>1 {t+=$$2} END {print t+0}' $(COVERAGE_FILE)); \
	covered=$$(awk 'NR>1 && $$3>0 {c+=$$2} END {print c+0}' $(COVERAGE_FILE)); \
	pct=$$(awk -v c=$$covered -v t=$$total 'BEGIN {printf "%.2f", (t ? 100*c/t : 0)}'); \
	echo "coverage: $$covered/$$total statements = $$pct% (threshold $(COVERAGE_MIN)%)"; \
	awk -v c=$$covered -v t=$$total -v min=$(COVERAGE_MIN) \
		'BEGIN {exit !(t > 0 && 100*c/t >= min)}' || \
		{ echo "coverage below $(COVERAGE_MIN)%"; exit 1; }

# contract installs the artifact this repository builds through the kernel's
# in-process install evaluation; it is not part of the unit coverage rate.
contract:
	$(GO) test ./tests/contract -count=1 -v

pack:
	$(GO) run ./cmd/kos-updater-pack -out dist/kos-updater.tar

clean:
	$(GO) clean -testcache
	rm -rf dist
