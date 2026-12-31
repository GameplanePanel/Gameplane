# Gameplane — top-level Makefile.
# Delegates to per-component Makefiles where present, but exposes a single
# entrypoint for dev workflows (build/test/dev-up/dev-down).

SHELL          := /bin/bash
.DEFAULT_GOAL  := help

REGISTRY       ?= ghcr.io/gameplanepanel/gameplane
TAG            ?= dev
KIND_CLUSTER   ?= gameplane-dev
CHART_DIR      ?= charts/gameplane
CHART_RELEASE  ?= gameplane
# Add-on charts (spec 058) `make dev-install` installs from the working tree
# after the main chart, without the gameplane- prefix. The telemetry receiver
# is always wanted: it keeps dev reports away from the project's provider.
ADDONS         ?= telemetry-receiver
NAMESPACE      ?= gameplane-system

# -------- target cluster selection --------
# CLUSTER selects where the dev/deploy targets act:
#   kind   (default) — a local kind cluster these targets create + load into
#   remote          — an existing cluster, named by both REMOTE_KUBECONFIG and
#                     REMOTE_CONTEXT. Neither has a default, so no target ever
#                     acts on a cluster nobody named. The test targets need a
#                     disposable one (docs/contributing.md, "Test clusters").
# The dev targets can't use `kind load` there, so images must already be in a registry the
# remote nodes can pull (set REGISTRY + run `make dev-push`) and the modules
# pushed to a registry the in-cluster operator can reach (MODULE_REGISTRY +
# MODULE_SOURCE_URL). The kind defaults below keep `make dev-up` unchanged.
CLUSTER           ?= kind
REMOTE_KUBECONFIG ?=
REMOTE_CONTEXT    ?=
MODULE_SOURCE_URL      ?= kind-registry:5000
MODULE_SOURCE_INSECURE ?= true
# Dev registries hold unsigned bundles, so the dev install turns off the chart's
# default signature check. Set true when MODULE_SOURCE_URL holds bundles signed
# by the key in the chart.
MODULE_SOURCE_VERIFY   ?= false
# F-232: every helm/kubectl call the dev targets make must be pinned to the
# selected cluster's own context, never whatever context happens to be
# current on the operator's machine — the same hazard deploy/kind/up.sh's
# kubectl() wrapper guards against for direct kubectl calls in that script.
# kind-$(KIND_CLUSTER) matches the context name up.sh derives from the same
# KIND_CLUSTER variable.
ifeq ($(CLUSTER),remote)
ifeq ($(and $(strip $(REMOTE_KUBECONFIG)),$(strip $(REMOTE_CONTEXT))),)
$(error CLUSTER=remote needs REMOTE_KUBECONFIG=<file> and REMOTE_CONTEXT=<context>)
endif
KUBECONFIG_ENV := KUBECONFIG="$(REMOTE_KUBECONFIG)"
KUBE_CONTEXT   := $(REMOTE_CONTEXT)
# What the test scripts read (deploy/kind/target.sh). Always set, so that a
# leftover shell variable cannot turn a kind run into a remote one.
TARGET_ENV     := REMOTE_KUBECONFIG="$(REMOTE_KUBECONFIG)" REMOTE_CONTEXT="$(REMOTE_CONTEXT)"
else
KUBECONFIG_ENV :=
KUBE_CONTEXT   := kind-$(KIND_CLUSTER)
TARGET_ENV     := REMOTE_KUBECONFIG= REMOTE_CONTEXT=
endif

GO_MODULES     := netguard gameaction gameproto gameversion addon pki telemetryschema themepkg bundlefetch i18n gp-module operator api agent telemetry-receiver sentinel
GO_INTEGRATION_MODULES := operator api

# test/e2e is a separate module (its own go.mod, excluded from the coverage
# gates). Its per-game probe protocol packages carry untagged unit tests that
# must run on every PR, so test-go covers it — but coverage/build/tidy stay on
# GO_MODULES.
GO_UNIT_MODULES := $(GO_MODULES) test/e2e

GO_BUILDFLAGS  ?= -trimpath

# Pinned versions of coverage tooling — pulled via `go run` so no install step.
GO_TEST_COVERAGE_PKG := github.com/vladopajic/go-test-coverage/v2@v2.18.9
# Pinned, not @latest: an unpinned tool resolves to whatever the mirror serves
# that day, so the checksum database is the only thing standing between CI and
# a swapped upstream. gocovmerge has had one commit since 2016.
GOCOVMERGE_PKG       := github.com/wadey/gocovmerge@v0.0.0-20160331181800-b5bfa59ec0ad

# -------- help --------
.PHONY: help
help: ## Show this help
	@awk 'BEGIN {FS = ":.*##"; printf "Usage: make \033[36m<target>\033[0m\n\nTargets:\n"} \
		/^[a-zA-Z0-9_.-]+:.*##/ {printf "  \033[36m%-20s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

# -------- build --------
.PHONY: build
build: build-go build-web ## Build all components

.PHONY: build-go
build-go: ## Build all Go binaries
	@for m in $(GO_MODULES); do \
		echo ">> building $$m"; \
		(cd $$m && go build $(GO_BUILDFLAGS) ./...) || exit $$?; \
	done

.PHONY: build-web
build-web: ## Build web dashboard
	@hack/need.sh npm
	cd web && npm ci && npm run build

# -------- test --------
.PHONY: test
test: test-go test-web ## Run all tests

.PHONY: test-go
test-go: ## Run Go tests across all modules (no envtest)
	@for m in $(GO_UNIT_MODULES); do \
		echo ">> testing $$m"; \
		(cd $$m && go test ./...) || exit $$?; \
	done

.PHONY: test-web
test-web: ## Run web tests
	cd web && npm test --if-present

# -------- coverage --------
# Coverage profiles land in <module>/coverage/{unit,envtest,merged}.out.
# Threshold gates live in <module>/.testcoverage.yml and are enforced by
# go-test-coverage (run via `go run`, no install step required).

.PHONY: cover cover-go cover-go-integration cover-go-merge cover-go-check cover-web cover-ratchet

cover: cover-go cover-go-integration cover-go-merge cover-go-check cover-web ## Full coverage run + threshold gates

cover-go: ## Per-module Go unit coverage profiles (no envtest)
	@for m in $(GO_MODULES); do \
		echo ">> unit coverage ($$m)"; \
		mkdir -p $$m/coverage; \
		(cd $$m && go test -race -covermode=atomic -coverpkg=./... \
			-coverprofile=coverage/unit.out ./...) || exit $$?; \
	done

cover-go-integration: envtest-bin ## Per-module Go envtest coverage profiles (operator, api)
	@for m in $(GO_INTEGRATION_MODULES); do \
		echo ">> envtest coverage ($$m)"; \
		mkdir -p $$m/coverage; \
		(cd $$m && KUBEBUILDER_ASSETS="$$($(ENVTEST_BIN) use $(ENVTEST_K8S_VERSION) -p path)" \
			go test -race -tags=envtest -timeout 10m -covermode=atomic -coverpkg=./... \
			-coverprofile=coverage/envtest.out ./...) || exit $$?; \
	done

cover-go-merge: ## Merge unit + envtest profiles into coverage/merged.out per module
	@for m in $(GO_MODULES); do \
		mkdir -p $$m/coverage; \
		profiles=$$(ls $$m/coverage/unit.out $$m/coverage/envtest.out 2>/dev/null); \
		if [ -z "$$profiles" ]; then \
			echo ">> no profiles for $$m, skipping merge"; continue; \
		fi; \
		echo ">> merging coverage profiles ($$m)"; \
		go run $(GOCOVMERGE_PKG) $$profiles > $$m/coverage/merged.out || exit $$?; \
	done

cover-go-check: ## Run go-test-coverage threshold gates per module
	@for m in $(GO_MODULES); do \
		if [ ! -f $$m/.testcoverage.yml ]; then \
			echo ">> $$m has no .testcoverage.yml, skipping"; continue; \
		fi; \
		profile=$$m/coverage/merged.out; \
		[ -f $$profile ] || profile=$$m/coverage/unit.out; \
		if [ ! -f $$profile ]; then \
			echo ">> no coverage profile for $$m, skipping (run cover-go to gate it)"; continue; \
		fi; \
		echo ">> threshold check ($$m)"; \
		go run $(GO_TEST_COVERAGE_PKG) \
			--config=$$m/.testcoverage.yml \
			--profile=$$profile || exit $$?; \
	done

cover-web: ## Web coverage with vitest thresholds
	cd web && npm run test:cover --if-present

cover-ratchet: ## Print measured-vs-threshold delta per module to spot ratchet headroom
	@for m in $(GO_MODULES); do \
		profile=$$m/coverage/merged.out; \
		[ -f $$profile ] || profile=$$m/coverage/unit.out; \
		if [ ! -f $$profile ]; then \
			echo "$$m: no coverage profile (run make cover-go)"; continue; \
		fi; \
		measured=$$(cd $$m && go tool cover -func=$$(echo $$profile | sed "s|^$$m/||") | awk '/^total:/ {print $$3}'); \
		threshold=$$(awk '/^[[:space:]]*total:/ {print $$2; exit}' $$m/.testcoverage.yml 2>/dev/null); \
		printf "%-10s measured=%-7s threshold=%s\n" "$$m" "$${measured:-?}" "$${threshold:-unset}"; \
	done

# -------- integration tier (envtest) --------
ENVTEST_K8S_VERSION ?= 1.36.2
ENVTEST_BIN          := $(shell pwd)/operator/bin/setup-envtest

.PHONY: envtest-bin
envtest-bin: ## Install setup-envtest binary into operator/bin
	GOBIN=$(shell pwd)/operator/bin go install sigs.k8s.io/controller-runtime/tools/setup-envtest@release-0.24

.PHONY: test-integration
test-integration: envtest-bin ## Run envtest-tagged integration tests
	@for m in operator api; do \
		echo ">> integration tests ($$m)"; \
		(cd $$m && KUBEBUILDER_ASSETS="$$($(ENVTEST_BIN) use $(ENVTEST_K8S_VERSION) -p path)" \
			go test -race -tags=envtest -timeout 10m ./...) || exit $$?; \
	done

# -------- e2e tier (kind + helm + real components) --------
KIND_E2E_CLUSTER ?= gameplane-e2e
KIND_E2E_TAG     ?= e2e

.PHONY: e2e-images
e2e-images: ## Build operator/api/agent/fakeoidc images tagged for e2e
	docker build -t gameplane-test/operator:$(KIND_E2E_TAG) -f operator/Dockerfile .
	docker build -t gameplane-test/api:$(KIND_E2E_TAG)      -f api/Dockerfile      .
	docker build -t gameplane-test/agent:$(KIND_E2E_TAG)    -f agent/Dockerfile    .
	docker build -t gameplane-test/telemetry-receiver:$(KIND_E2E_TAG) -f telemetry-receiver/Dockerfile .
	docker build -t gameplane-test/fakeoidc:$(KIND_E2E_TAG) -f test/e2e/Dockerfile.fakeoidc .

# Environment of test/e2e/run.sh: the target and the kind cluster's name and tag.
E2E_RUN := $(TARGET_ENV) GAMEPLANE_E2E_CLUSTER=$(KIND_E2E_CLUSTER) GAMEPLANE_E2E_TAG=$(KIND_E2E_TAG) test/e2e/run.sh

.PHONY: test-e2e
test-e2e: ## Run E2E tests (CLUSTER=kind spins an ephemeral cluster; CLUSTER=remote runs every bucket that works there)
	@hack/need.sh $(if $(filter remote,$(CLUSTER)),go docker kubectl helm jq,go docker kind kubectl helm)
ifeq ($(CLUSTER),remote)
	$(E2E_RUN) suite
else
	$(MAKE) e2e-images
	cd test/e2e && $(TARGET_ENV) GAMEPLANE_E2E_CLUSTER=$(KIND_E2E_CLUSTER) GAMEPLANE_E2E_TAG=$(KIND_E2E_TAG) \
		go test -tags=e2e -timeout 50m -v ./...
endif

.PHONY: test-e2e-keep
test-e2e-keep: ## Re-run E2E tests against an already-up kind cluster (skip create/destroy)
ifeq ($(CLUSTER),remote)
	$(error CLUSTER=remote: use test-e2e, which keeps the cluster, or test-e2e-bucket)
endif
	cd test/e2e && GAMEPLANE_E2E_REUSE_CLUSTER=1 GAMEPLANE_E2E_CLUSTER=$(KIND_E2E_CLUSTER) \
		go test -tags=e2e -timeout 50m -v ./...

.PHONY: test-e2e-bucket
test-e2e-bucket: ## Run one CI e2e bucket against an already-up cluster, CLUSTER=kind|remote (BUCKET=operator|api-auth|api-roles|api-rbac|api-agent|api-mods|ratelimit|bot-fast|bot-heavy|multicluster|upgrade). BUCKET=multicluster additionally needs a second kind cluster up and GAMEPLANE_E2E_CLUSTER_B set to its name (default gameplane-e2e-b).
	@hack/need.sh go kubectl helm
	$(E2E_RUN) bucket "$(BUCKET)"

.PHONY: test-all
test-all: ## Test every feature on kind, suite after suite, with a result for each feature (many hours; SUITES="operator web-live" runs a few, GAMES=all joins every game)
	@hack/need.sh go docker kind kubectl helm jq oras cosign npm python3
	GAMES="$(if $(filter command line environment,$(origin GAMES)),$(GAMES))" test/e2e/all.sh $(SUITES)

.PHONY: test-hardware
test-hardware: ## Propose long tests that fit the free CPU, memory and disk, and run them side by side (CLUSTER=kind|remote, PLAN=1, RUN=all|games,database, STABILITY=4h, DATABASE=24h, STEPS=10,50, RESUME=<folder>)
	@hack/need.sh python3 git $(if $(filter remote,$(CLUSTER)),go docker kubectl helm jq,go docker kind kubectl helm jq oras cosign npm)
	@$(TARGET_ENV) test/e2e/hardware.py $(if $(PLAN),--plan) $(if $(RUN),--run "$(RUN)") $(if $(RESUME),--resume "$(RESUME)") \
		$(if $(STABILITY),--stability "$(STABILITY)") $(if $(DATABASE),--database "$(DATABASE)") \
		$(if $(filter command line environment,$(origin STEPS)),--steps "$(STEPS)") $(if $(COMMIT),--commit "$(COMMIT)")

# GAMES=all or a list such as GAMES=terraria,factorio.
GAMES ?= all

.PHONY: test-join
test-join: ## Join every game server with a real client, one game after another (CLUSTER=kind|remote, GAMES=all|a,b, JOIN_QUERY=1 adds the query-only games)
	@hack/need.sh $(if $(filter remote,$(CLUSTER)),go docker kubectl helm jq,go docker kind kubectl helm)
	$(E2E_RUN) join "$(GAMES)"

.PHONY: e2e-up
e2e-up: e2e-images ## Install the e2e Gameplane without running tests (CLUSTER=kind creates the cluster, CLUSTER=remote uses yours)
	$(TARGET_ENV) ./deploy/kind/e2e.sh up $(KIND_E2E_CLUSTER) $(KIND_E2E_TAG)

.PHONY: e2e-down
e2e-down: ## Delete the e2e kind cluster, or remove the e2e Gameplane from a remote one
	$(TARGET_ENV) ./deploy/kind/e2e.sh down $(KIND_E2E_CLUSTER)

# -------- long runs --------
# Tests of hours or a day, on kind or a disposable remote cluster.
STEPS    ?= 10,50,100
DURATION ?=

.PHONY: scale-bench scale-stability scale-down
scale-bench: ## Measure the panel at growing server counts (STEPS=10,50,100, CLUSTER=kind|remote; docs/scalability.md)
	$(TARGET_ENV) test/e2e/cmd/scale-bench/run.sh up
	$(TARGET_ENV) test/e2e/cmd/scale-bench/run.sh run --label "steps-$(STEPS)" --steps "$(STEPS)"

scale-stability: ## Run the stability test (DURATION=4h, CLUSTER=kind|remote; docs/stability.md)
	$(TARGET_ENV) test/e2e/cmd/scale-bench/run.sh up
	$(TARGET_ENV) test/e2e/cmd/scale-bench/run.sh run --label "soak-$(or $(DURATION),4h)" --soak "$(or $(DURATION),4h)"

scale-down: ## Remove what scale-bench and scale-stability installed
	$(TARGET_ENV) test/e2e/cmd/scale-bench/run.sh down

.PHONY: db-soak-start db-soak-status db-soak-result db-soak-down
db-soak-start: ## Start the 24-hour database test in the cluster (DURATION=24h, COMMIT=<commit on master>, CLUSTER=kind|remote)
	$(TARGET_ENV) test/e2e/cmd/db-soak/run.sh start "$(or $(DURATION),24h)" "$(COMMIT)"

db-soak-status: ## Show how far the database test is
	$(TARGET_ENV) test/e2e/cmd/db-soak/run.sh status

db-soak-result: ## Print the database test's result; fails unless it passed
	$(TARGET_ENV) test/e2e/cmd/db-soak/run.sh result

db-soak-down: ## Remove the database test
	$(TARGET_ENV) test/e2e/cmd/db-soak/run.sh down

# -------- web e2e (Playwright) --------
# Mock mode: vite + MSW intercepting fetches. No cluster needed.
# Live mode: vite proxies fetches to a kubectl port-forward globalSetup
# spawns against the e2e cluster (CLUSTER=kind|remote). Run after `make e2e-up` and
# the Go e2e suite (which writes the admin password to test/e2e/.tmp/).

.PHONY: test-web-e2e-mock
test-web-e2e-mock: ## Playwright tests against vite + MSW mocks (no cluster)
	cd web && npm ci && npx playwright install --with-deps chromium && npm run test:e2e:mock

.PHONY: test-web-e2e-live
test-web-e2e-live: ## Playwright tests against the live e2e cluster, CLUSTER=kind|remote (requires e2e-up + test-e2e-bucket BUCKET=api-auth)
	cd web && npm ci && npx playwright install --with-deps chromium
	$(KUBECONFIG_ENV) GAMEPLANE_E2E_CLUSTER=$(KIND_E2E_CLUSTER) \
		GAMEPLANE_E2E_CONTEXT="$(if $(filter remote,$(CLUSTER)),$(REMOTE_CONTEXT))" \
		hack/with-panel.sh --context "$(if $(filter remote,$(CLUSTER)),$(REMOTE_CONTEXT),kind-$(KIND_E2E_CLUSTER))" npm --prefix web run test:e2e:live

.PHONY: screenshots
screenshots: ## Capture dashboard screenshots via Playwright mock mode (CI or maintainers; agents do not run it locally, OD-15)
	cd web && npm ci && npm run screenshots

# -------- lint --------
.PHONY: check-specs
check-specs: ## Verify all modules have valid, non-empty specs.md
	hack/check-specs.sh

.PHONY: check-doc-versions
check-doc-versions: ## Verify documentation version strings match the chart appVersion
	hack/check-doc-versions.sh

.PHONY: test-doc-versions
test-doc-versions: ## Run the fixture tests for hack/check-doc-versions.sh
	hack/test-check-doc-versions.sh

.PHONY: check-links
check-links: ## Verify internal documentation links and anchors resolve
	hack/check-links.sh

.PHONY: check-features-sync
check-features-sync: ## Verify FEATURES.md and the website features page carry the same capability catalog
	bash hack/check-features-sync.sh

.PHONY: test-features-sync
test-features-sync: ## Run the fixture tests for hack/check-features-sync.sh
	bash hack/test-check-features-sync.sh

.PHONY: check-telemetry-catalog
check-telemetry-catalog: ## Verify telemetryschema/catalog.txt matches the chart's official module list
	hack/check-telemetry-catalog.sh

.PHONY: i18n-sync
i18n-sync: ## Write the API message registry (server.* and notify.*) and the operator condition.* ids into the English reference (i18n/locales/en/app.json)
	cd api && go run ./cmd/messages-export > ../i18n/.registry.json
	cd i18n && go run ./cmd/i18n-check --registry .registry.json --sync-server locales
	rm -f i18n/.registry.json
	cd operator && go run ./hack/condition-ids -app ../i18n/locales/en/app.json

.PHONY: check-i18n
check-i18n: ## Verify language packs, server.*, notify.*, operator condition.* drift, dashboard extraction drift and unused reference ids (spec 019)
	cd web && npm run i18n:extract-only
	cd operator && go run ./hack/condition-ids -check -app ../i18n/locales/en/app.json -ids ../i18n/.condition-ids.txt
	cd api && go run ./cmd/messages-export > ../i18n/.registry.json
	cd i18n && { jq -r 'keys[]' ../web/src/generated/i18n/extracted.json; jq -r '.[].id' .registry.json; cat .condition-ids.txt; } | sort -u > .used-ids.txt
	cd i18n && status=0; go run ./cmd/i18n-check --extracted ../web/src/generated/i18n/extracted.json --registry .registry.json --check-server --used-ids .used-ids.txt locales || status=$$?; rm -f .registry.json .condition-ids.txt .used-ids.txt; exit $$status

.PHONY: check-dev-load-images
check-dev-load-images: ## Verify `dev-load` loads every image `images` builds
	hack/check-dev-load-images.sh

.PHONY: check-old-chart-settings
check-old-chart-settings: ## Verify no doc names a setting that moved to an add-on chart (spec 058)
	hack/check-old-chart-settings.sh

.PHONY: check-internal-tls
check-internal-tls: ## Verify no connection inside an install is plain HTTP (spec 057)
	hack/check-internal-tls.sh

.PHONY: test-check-internal-tls
test-check-internal-tls: ## Verify what the plain HTTP check finds (CI only)
	python3 -m unittest discover -s hack -p 'test_check_internal_tls.py' -v

.PHONY: check-chart-size
check-chart-size: ## Verify no chart is too big to install, as the release does (spec 058; needs helm)
	hack/check-chart-size.sh

.PHONY: check-coverage-gaps
check-coverage-gaps: ## Validate spec 013's coverage gap record and prove the validator can fail
	hack/check-coverage-gaps.sh
	hack/check-coverage-gaps_test.sh

.PHONY: devcontainers
devcontainers: ## Regenerate the dev container profiles and submodule copies (spec 026)
	python3 hack/gen-devcontainers.py --submodules

.PHONY: check-devcontainers
check-devcontainers: ## Verify generated dev container files match their inputs (spec 026)
	python3 hack/gen-devcontainers.py --check

.PHONY: test-gen-devcontainers
test-gen-devcontainers: ## Run the fixture tests for the dev container generator (CI only, spec 026)
	python3 hack/test-gen-devcontainers.py

.PHONY: test-up-registry
test-up-registry: ## Run the fixture tests for deploy/kind/up.sh's registry/context bootstrap
	hack/test-up-registry.sh

.PHONY: lint
lint: check-doc-versions check-links check-features-sync check-specs check-telemetry-catalog check-i18n check-dev-load-images check-coverage-gaps check-devcontainers check-chart-size check-old-chart-settings check-internal-tls test-up-registry lint-go lint-web ## Run all linters

.PHONY: lint-go
lint-go: ## Run golangci-lint across all modules
	@hack/need.sh golangci-lint
	@for m in $(GO_MODULES); do \
		(cd $$m && golangci-lint run) || exit $$?; \
	done

.PHONY: lint-web
lint-web: ## Run web linters
	cd web && npm run lint --if-present

# -------- images --------
# Standard-shaped images (Dockerfile path = <dir>/Dockerfile)
IMAGES := operator api web agent telemetry-receiver sentinel mcp-server capture-sidecar sftp

# The full set of image names `make images` builds, by their docker tag
# names (not their Makefile target names — audit-syslog-bridge, the three
# tunnel-* images, the two dns-* images and addon-installer use non-standard target names but
# standard tags). Kept in
# sync with `images`'s prerequisite list below; `dev-load` (F-255) loads
# every name here so opt-in components (mcp-server, capture, quiesce/
# sentinel, a tunnel relay, telemetry-receiver, the audit-syslog bridge)
# work out of the box on a Kind dev cluster instead of silently failing to
# pull their image.
ALL_IMAGE_NAMES := $(IMAGES) audit-syslog-bridge tunnel-frp tunnel-tailscale tunnel-playit dns-hub dns-manager addon-installer

.PHONY: images
images: $(addprefix image-,$(IMAGES)) image-audit-syslog image-tunnel-frp image-tunnel-tailscale image-tunnel-playit image-dns-hub image-dns-manager image-addon-installer ## Build all container images

# Pattern rule for standard-shaped images
image-%: ## Build container image
	@hack/need.sh docker
	@hack/submodules.sh ensure $*
	docker build -t $(REGISTRY)/$*:$(TAG) -f $*/Dockerfile .

# Non-standard images (target name ≠ dir, or special Dockerfile paths)
image-audit-syslog: ## Build audit-syslog-bridge image
	@hack/need.sh docker
	@hack/submodules.sh ensure audit-syslog-bridge
	docker build -t $(REGISTRY)/audit-syslog-bridge:$(TAG) -f audit-syslog-bridge/Dockerfile .

image-tunnel-frp: ## Build tunnel-frp image
	@hack/need.sh docker
	@hack/submodules.sh ensure tunnel
	docker build -t $(REGISTRY)/tunnel-frp:$(TAG) -f tunnel/Dockerfile.frp .

image-tunnel-tailscale: ## Build tunnel-tailscale image
	@hack/need.sh docker
	@hack/submodules.sh ensure tunnel
	docker build -t $(REGISTRY)/tunnel-tailscale:$(TAG) -f tunnel/Dockerfile.tailscale .

image-tunnel-playit: ## Build tunnel-playit image
	@hack/need.sh docker
	@hack/submodules.sh ensure tunnel
	docker build -t $(REGISTRY)/tunnel-playit:$(TAG) -f tunnel/Dockerfile.playit .

image-dns-hub: ## Build dns-hub image
	@hack/need.sh docker
	@hack/submodules.sh ensure dns
	docker build -t $(REGISTRY)/dns-hub:$(TAG) -f dns/Dockerfile.hub .

image-dns-manager: ## Build dns-manager image
	@hack/need.sh docker
	@hack/submodules.sh ensure dns
	docker build -t $(REGISTRY)/dns-manager:$(TAG) -f dns/Dockerfile.manager .

image-addon-installer: ## Build addon-installer image (helm plus the seven add-on charts)
	@hack/need.sh docker
	docker build -t $(REGISTRY)/addon-installer:$(TAG) --build-arg VERSION=$(TAG) -f operator/Dockerfile.addon-installer .

# -------- codegen --------
.PHONY: generate manifests module-schema module-pin
generate: ## Run controller-gen deepcopy generators
	cd operator && go run sigs.k8s.io/controller-tools/cmd/controller-gen object paths=./api/...

manifests: ## Regenerate CRDs + RBAC manifests (and sync chart CRD copies)
	cd operator && go run sigs.k8s.io/controller-tools/cmd/controller-gen \
		crd:generateEmbeddedObjectMeta=true \
		rbac:roleName=manager-role \
		paths=./... \
		output:crd:artifacts:config=config/crd \
		output:rbac:artifacts:config=config/rbac
	# controller-gen has no marker for a name pattern conditional on applyOnRestart.
	git apply operator/config/patches/deferred-config-secret-key.patch
	# Copy the CRDs into the conditional CRD subchart and crd-manifests/ (the same CRDs
	# where Helm's .Files can read them -- it can't read the special crds/
	# dir -- so the crds.autoApply hook can apply them), stamping each copy
	# with a bundle hash the hook compares against the live CRDs to tell
	# leftover, stale CRDs apart from ones crds/ just created (F-218).
	hack/sync-chart-crds.sh

module-schema: ## Regenerate the editor JSON Schema for module template.yaml from the CRD
	python3 hack/gen-module-schema.py
	@echo "commit modules/.schema/gametemplate.schema.json in the GameplanePanel/module repo + bump the submodule pointer"

module-pin: ## Re-resolve every module image tag to its current digest (rewrites template.yaml, bumps changed modules)
	# Module images are pinned by digest so an upstream retag can never change a
	# running game's binary. That also means new upstream builds only arrive when
	# someone runs this. Each changed digest is a game binary that changes for
	# every server on its next restart -- read the diff before committing.
	# Entries marked `# gameplane:floating` are skipped on purpose.
	# Each module whose pin moved also gets its patch version bumped in
	# module.yaml and template.yaml, so existing installs pick the new pin up.
	# The GameplanePanel/module repo also runs this weekly via refresh-pins.yml.
	python3 modules/validate.py --pin
	@echo "commit the rewritten modules/*/template.yaml and modules/*/module.yaml in the GameplanePanel/module repo + bump the submodule pointer"

BIN_DIR ?= bin
GP_MODULE ?= $(BIN_DIR)/gp-module

.PHONY: gp-module module-new module-validate module-preview module-package

gp-module: ## Build gp-module CLI binary
	@mkdir -p $(BIN_DIR)
	(cd gp-module && go build $(GO_BUILDFLAGS) -o ../$(GP_MODULE) ./cmd/gp-module)

module-new: gp-module ## Scaffold a new module (NAME=... ARCHETYPE=...)
	@$(GP_MODULE) init $(NAME) $(if $(ARCHETYPE),--archetype $(ARCHETYPE))

module-validate: gp-module ## Validate module(s) offline (MODULE=...)
	@$(GP_MODULE) validate $(if $(MODULE),modules/$(MODULE))

module-preview: gp-module ## Dry-run preview of module config (MODULE=... MEMORY=... VERSION=...)
	@$(GP_MODULE) preview modules/$(MODULE) $(if $(MEMORY),--memory $(MEMORY)) $(if $(VERSION),--version-id $(VERSION))

module-package: gp-module ## Package module bundle (MODULE=... REGISTRY=... OUTPUT=...)
	@$(GP_MODULE) package modules/$(MODULE) $(if $(REGISTRY),--registry $(REGISTRY)) $(if $(OUTPUT),--output $(OUTPUT))

# -------- local dev cluster (kind) --------
.PHONY: dev-up dev-down dev-load dev-push dev-install

# Which address manager the operator translates spec.networking.addressPool
# for. deploy/kind/up.sh installs MetalLB into the kind cluster, so the kind
# path must say so or every pool request comes back NoAddressManagerConfigured
# while MetalLB quietly hands out a default-pool address that looks like it
# worked. It has to be passed on *this* install: dev-install runs after
# up.sh and without --reuse-values, so a helm upgrade from the bootstrap
# script would be discarded here. A remote cluster's address manager is the
# admin's choice, so it defaults to none there and is overridden on the
# command line (`make dev-install ADDRESS_MANAGER=cilium`).
ifeq ($(CLUSTER),remote)
ADDRESS_MANAGER ?= none
else
ADDRESS_MANAGER ?= metallb
endif

# Copies of the panel's PostgreSQL database (spec 055). deploy/kind/up.sh
# installs CloudNativePG, which runs it; on a remote cluster it must already be
# there (deploy/kind/cnpg.sh install). An install that runs on SQLite keeps it.
DB_COPIES ?= 1

dev-up: ## Create/prepare cluster + install Gameplane (CLUSTER=kind|remote)
	@hack/need.sh $(if $(filter remote,$(CLUSTER)),docker kubectl helm oras,docker kind kubectl helm oras)
ifeq ($(CLUSTER),remote)
	$(MAKE) images TAG=$(TAG)
	$(MAKE) dev-push TAG=$(TAG)
	$(MAKE) modules-push MODULE_REGISTRY=$(MODULE_REGISTRY)
	$(MAKE) dev-install
else
	./deploy/kind/up.sh $(KIND_CLUSTER)
	$(MAKE) images TAG=$(TAG)
	$(MAKE) dev-load
	$(MAKE) modules-push MODULE_REGISTRY=localhost:5001
	$(MAKE) dev-install
endif

dev-load: ## Load every image `make images` builds into the kind cluster (kind only)
	@hack/need.sh docker kind
	@for img in $(ALL_IMAGE_NAMES); do \
		kind load docker-image $(REGISTRY)/$$img:$(TAG) --name $(KIND_CLUSTER) || exit $$?; \
	done

dev-push: ## Push every image built by make images to REGISTRY
	@for img in $(ALL_IMAGE_NAMES); do \
		docker push "$(REGISTRY)/$$img:$(TAG)" || exit $$?; \
	done

dev-install: ## Install Gameplane Helm chart into the selected cluster
	@hack/need.sh helm
	# CRD schema changes land in-place on upgrade via the chart's pre-upgrade
	# hook (crds.autoApply), which runs `kubectl apply --server-side` — no
	# manual apply needed here anymore, and it works for any `helm upgrade`,
	# not just this target. On a first install the hook also fires on
	# pre-install, but only over leftover CRDs whose bundle stamp is stale or
	# missing (an earlier, uninstalled release's); fresh CRDs come from crds/.
	# The telemetry receiver add-on (ADDONS, installed below) takes the API's
	# reports: never let CI or dev installs reach the project provider
	# (spec 022 R17).
	$(KUBECONFIG_ENV) helm upgrade --install $(CHART_RELEASE) $(CHART_DIR) \
		--kube-context "$(KUBE_CONTEXT)" \
		--namespace $(NAMESPACE) --create-namespace \
		--set-string "image.tag=$(TAG)" \
		--set-string "image.registry=$(REGISTRY)" \
		--set operator.addressManager=$(ADDRESS_MANAGER) \
		--set api.db.bundled.instances=$(DB_COPIES) \
		--set defaultModuleSource.type=oci \
		--set defaultModuleSource.oci.url=$(MODULE_SOURCE_URL) \
		--set defaultModuleSource.oci.insecure=$(MODULE_SOURCE_INSECURE) \
		--set defaultModuleSource.oci.verify.enabled=$(MODULE_SOURCE_VERIFY)
	$(KUBECONFIG_ENV) hack/install-addons.sh --kube-context $(KUBE_CONTEXT) --namespace $(NAMESPACE) $(ADDONS) -- \
		--set-string "image.tag=$(TAG)" --set-string "image.registry=$(REGISTRY)"

.PHONY: dr-drill
dr-drill: ## Rehearse a whole-cluster loss on throwaway kind clusters, kind only (docs/disaster-recovery.md)
ifeq ($(CLUSTER),remote)
	$(error dr-drill deletes a whole cluster and builds a new one, so it only runs on its own kind clusters)
endif
	deploy/kind/disaster-recovery-drill.sh

dev-down: ## Tear down: delete the kind cluster, or uninstall on a remote cluster
ifeq ($(CLUSTER),remote)
	$(KUBECONFIG_ENV) hack/install-addons.sh --uninstall --kube-context "$(KUBE_CONTEXT)" --namespace $(NAMESPACE) $(ADDONS)
	$(KUBECONFIG_ENV) helm uninstall $(CHART_RELEASE) --kube-context "$(KUBE_CONTEXT)" --namespace $(NAMESPACE)
else
	kind delete cluster --name $(KIND_CLUSTER)
endif

# -------- module bundles --------
.PHONY: modules-push
MODULE_REGISTRY ?= localhost:5001
modules-push: ## Push every modules/<name> as an OCI bundle to MODULE_REGISTRY
	@hack/need.sh oras
	./modules/build.sh push --registry $(MODULE_REGISTRY) --plain-http

# -------- web dev --------
.PHONY: web-dev
web-dev: ## Run web dashboard against in-cluster API
	@hack/need.sh npm kubectl
	hack/with-panel.sh --forward 8443 npm --prefix web run dev

# -------- tidy --------
.PHONY: tidy
tidy: ## go mod tidy across all modules
	@for m in $(GO_MODULES); do \
		(cd $$m && go mod tidy) || exit $$?; \
	done

.PHONY: clean
clean: ## Remove build artifacts
	rm -rf bin dist
	@for m in $(GO_MODULES); do rm -rf $$m/bin; done
	rm -rf web/dist web/.vite

.PHONY: test-ci-scope
test-ci-scope: ## Verify dependency-aware CI and image selection (CI only)
	python3 -m unittest discover -s hack -p 'test_ci_scope.py' -v
	python3 -m unittest discover -s hack -p 'test_check_changed_coverage.py' -v
	python3 -m unittest discover -s hack -p 'test_move_parity.py' -v
	python3 -m unittest discover -s hack -p 'test_release_report.py' -v
	python3 -m unittest discover -s hack -p 'test_feature_report.py' -v
	python3 -m unittest discover -s hack -p 'test_hardware.py' -v
	python3 -m unittest discover -s hack -p 'test_scalability_docs.py' -v
