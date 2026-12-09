.DEFAULT_GOAL := help
.PHONY: help offline-package test-offline test-web lint-web typecheck check-dto-contract test-norma test-mitmproxy test-go test-go-unit test-race-soak check-gates nocturnal-review audit-static audit-ui audit-sast
PYTHON ?= python3
VERSION ?=
TARGETARCH ?= amd64
POSTGRES_IMAGE ?=
OUTPUT ?= dist/offline
DECISIONS_TSV ?=
SERVER_PG_ONLY_TESTS := ^(TestFindingCase|TestFindingRecordChatTools|TestHistoricalFindingReview|TestFindingTraffic|TestFindingWorkflow|TestUpdateFindingReportTaskOwnership|TestLLMTestAndListModelsSSRFGuard|TestNotify|TestGetReportExcludesTriagedFindingsPG|TestLiveContextReview)
SERVER_SOAK_TESTS := ^(TestReleaseCache|TestNoRawSQLOutsideStorage|TestAllOutboundHTTPUsesSafeTransport|TestAllHTTPBodyReadsBounded|TestNoInFunctionRegexpMustCompile|TestNoBareServerCtxReads|TestAllResolveTaskCallersUseCanonicalID|TestAllMCPMutationsEvictPool|TestTaskDeleteBarrier|TestEngineDeleteBarrier|TestBeginTaskDelete|TestServerShutdown)

help:
	@echo 'make offline-package    VERSION=vMAJOR.MINOR.PATCH TARGETARCH=amd64 POSTGRES_IMAGE=postgres:16.MINOR-alpine@sha256:INDEX_DIGEST'
	@echo 'make test-offline       (requires a bundle path in OFFLINE_BUNDLE and a disposable Linux Docker engine)'
	@echo 'make test-web           (runs frontend unit tests and i18n audit in web/)'
	@echo 'make lint-web           (runs Biome lint/format check in web/)'
	@echo 'make typecheck          (runs TypeScript typecheck in web/)'
	@echo 'make check-dto-contract (verifies Go server/dto.go <-> web/src/lib/types.ts DTO parity)'
	@echo 'make test-norma         (runs Go race tests in third_party/norma)'
	@echo 'make test-mitmproxy     (runs Go race tests across third_party/go-mitmproxy/...)'
	@echo 'make test-go            (runs full Go+PostgreSQL race suite via scripts/test-pg-local.sh; fails if no PG DSN is set)'
	@echo 'make test-go-unit       (explicit non-PG Go unit/race suite; does NOT cover PostgreSQL integration tests)'
	@echo 'make test-race-soak     (runs three race-test passes on mcphttp, selfupdate, and selected server cases)'
	@echo 'make check-gates        (verifies meta-gate integrity, anti-fake-green invariants, and suppression budgets)'
	@echo 'make nocturnal-review   (runs Magpie slow-loop rework cluster & ablation candidate report)'
	@echo 'make audit-static       (builds non-mock static web/out and checks zero mock chunks, budgets, pixel fonts, and dead print CSS)'
	@echo 'make audit-ui           (runs headless Chromium bugx ui_audit.py + Lighthouse across core routes)'
	@echo 'make audit-sast         (runs strict bugx probe sast on a clean git archive snapshot + root SCA)'

offline-package:
	$(PYTHON) scripts/build-offline.py --version '$(VERSION)' --arch '$(TARGETARCH)' --postgres '$(POSTGRES_IMAGE)' --output '$(OUTPUT)'

test-offline:
	$(PYTHON) scripts/test_offline_lifecycle.py '$(OFFLINE_BUNDLE)'

test-web:
	cd web && node --test src/lib/*.test.mjs src/lib/i18n/i18n.test.mjs && node scripts/i18n-audit.mjs

lint-web:
	cd web && npx --no-install biome check

typecheck:
	cd web && npx --no-install tsc --noEmit

check-dto-contract:
	cd web && node scripts/check-dto-contract.mjs

test-norma:
	cd third_party/norma && go test -race -count=1 ./...

test-mitmproxy:
	cd third_party/go-mitmproxy && go test -race -count=1 ./...

test-go-unit:
	ARTEX_CONFIG=/dev/null go test -race -count=1 -skip '$(SERVER_PG_ONLY_TESTS)' ./...

test-go:
	@if [ -n "$$ARTEX_PG_DSN" ] || [ -n "$$ARTEX_TEST_PG_ADMIN_DSN" ]; then \
		./scripts/test-pg-local.sh ./...; \
	else \
		echo "[test-go] ERROR: neither ARTEX_PG_DSN nor ARTEX_TEST_PG_ADMIN_DSN is set; refusing to silently skip PostgreSQL tests." >&2; \
		echo "[test-go] Set ARTEX_TEST_PG_ADMIN_DSN / ARTEX_PG_DSN, or run 'make test-go-unit' explicitly for unit-only Go tests." >&2; \
		exit 2; \
	fi

test-race-soak:
	ARTEX_CONFIG=/dev/null go test -race -count=3 ./mcphttp ./selfupdate
	ARTEX_CONFIG=/dev/null go test -race -count=3 -run '$(SERVER_SOAK_TESTS)' ./server

check-gates:
	$(PYTHON) scripts/check-gate-integrity.py

nocturnal-review:
	$(PYTHON) scripts/nocturnal_review.py --since-commits 30 --dry-run $(if $(DECISIONS_TSV),--decisions-tsv '$(DECISIONS_TSV)',)

audit-static:
	cd web && npm run build:static && node scripts/audit-static-export.mjs --require-no-mock

audit-ui:
	./scripts/audit-ui-browser.sh

audit-sast:
	./scripts/audit-bugx-sast.sh --strict-timeouts
