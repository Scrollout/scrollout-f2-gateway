# All tools run in containers with fixed versions. The machine needs only Docker, Compose and make.
SHELL := /bin/bash
.SHELLFLAGS := -euo pipefail -c
.DEFAULT_GOAL := help

export GO_IMAGE := golangci/golangci-lint:v2.16.0@sha256:8e228091f8898f4c47250baee41ec2a45efe3a4e8d34872a3d041b05ce86ff93
export POSTGRES_IMAGE := postgres:18.7@sha256:6ffe8a1f493d046f17c6ba72238347d9b9c63bf90d1dd385ecee394942eaf8bc
NODE_IMAGE := mcr.microsoft.com/playwright:v1.66.1-noble@sha256:6e51ecafc37cbc4a35e851b5610767561f89e7f0de7d2e91032b74a24f854199
SHELLCHECK_IMAGE := koalaman/shellcheck:v0.12.0@sha256:58f379f5dc85dd049c9795f66706745f7cf9c8638f5149f4a5b87c0d42de4149
HADOLINT_IMAGE := hadolint/hadolint:v2.17.0@sha256:fcfb13bca1f605f3eb57d6afe57feb3451d1d4cbdfee1d3bdeeb3e7275b0f569
LUACHECK_IMAGE := ghcr.io/lunarmodules/luacheck:v1.2.0@sha256:46601a794d24e86dda2a94d957cfba6a451db7c0f4f61f8abe04c4fcd5184e0f
SQLFLUFF_IMAGE := sqlfluff/sqlfluff:4.6.1@sha256:dba138a63e21e1aaf8e9bf6e33d5e35d500c19272e81f5959c16bbf824e5a8dd
HELM_IMAGE := alpine/helm:4.3.3@sha256:7a67b35df96f2ebc295072d4748a82853224c8ea70eed5aaddc107482d0589ba

export GRYPE_IMAGE := anchore/grype:v0.124.0@sha256:4a04a5aa499cf7b31034a7a64adc098d642ab35b76535db878503dfacf8e9a77
export INSTALLER_IMAGE := alpine/k8s:1.37.4@sha256:cab28545efcaa712d0493994d01040683f625ee4db65aa43c37d8e666a65a887

# The image of the product, so the tests use the same version of Rspamd.
RSPAMD_IMAGE = $(shell sed -n 's/^FROM \(rspamd\/rspamd:.*\)$$/\1/p' content-filter/Dockerfile)
# Each one is a file in content-filter/tests/.
LUA_TESTS := faulty readings random

GO_MODULES := config-api smtp-access admin-ui log-filter
USER_ARGS := -u $(shell id -u):$(shell id -g)
GO_RUN := docker run --rm $(USER_ARGS) -v $(CURDIR):/src -v $(CURDIR)/.cache/go:/cache \
	-e HOME=/cache -e GOPATH=/cache/gopath -e GOCACHE=/cache/build -e GOFLAGS=-modcacherw
NODE_RUN := docker run --rm $(USER_ARGS) -v $(CURDIR):/src -v $(CURDIR)/.cache/npm:/cache -w /src \
	-e HOME=/tmp -e npm_config_cache=/cache -e npm_config_update_notifier=false
# With each profile, so also with the second mail server.
COMPOSE := docker compose --file deploy/local/compose.yaml --profile '*'
FIND := find . \( -name node_modules -o -name .cache \) -prune -o

.PHONY: help start stop remove acceptance filter-check mutation-check image-check send test check contracts \
	check-all check-sql check-sql-text check-node check-shell check-docker check-lua check-helm check-chart check-install check-platform check-parts check-api check-tools $(GO_MODULES:%=check-go-%) $(GO_MODULES:%=mutation-check-%)

help:
	@echo "Targets: start [MAIL_SERVERS=2] [LAN_ADDRESS=<address>], stop, remove, check, test, acceptance [PART='<name> ...'], filter-check [STEP=<n>], mutation-check [BASE=<commit>], image-check, send TO=<address> MESSAGE=<name>, contracts"
	@echo "With TEST='<regular expression>', the targets test, acceptance and filter-check run only the tests or messages with a matching name."

# ---------- The local system ----------

start:
	@deploy/local/start.sh

# Keeps all data.
stop:
	@$(COMPOSE) stop

remove:
	@read -r -p "Delete the local test system with all its settings, accounts and messages? [y/N] " answer; \
	if [[ $$answer == [yY] ]]; then $(COMPOSE) down --volumes; else echo "Nothing deleted."; fi

acceptance:
	@deploy/local/acceptance.sh $(PART)

send:
	@docker exec f2-client-1-1 node /tests/lib/send-message.ts "$${TO:-}" "$${MESSAGE:-}"

# ---------- Checks ----------

# Sends normal and hostile mail to the filter, without Kubernetes. With STEP=<n>, it takes each nth message of the public collections.
filter-check:
	@NODE_IMAGE=$(NODE_IMAGE) tests/acceptance/filter-check/run.sh $(STEP)

# Changes one condition of the Go code at a time: the tests must see it. BASE=<commit> takes only the lines that are new since then.
mutation-check: | .cache/go
	@$(MAKE) --no-print-directory --jobs=2 --keep-going --output-sync=target $(GO_MODULES:%=mutation-check-%)

$(GO_MODULES:%=mutation-check-%): mutation-check-%: check-tools
	@MUTATIONS=$(or $(BASE),all) tools/check-go.sh $*

# Needs the local system: it looks for known vulnerabilities in each image that runs there.
image-check:
	@tools/check-images.sh

# Runs only the Go tests, without the other checks.
test: | .cache/go
	@tools/test-go.sh $(GO_MODULES)

# All checks run at the same time. The output of each one stays together.
# The part in "== <part>: <step>" is the name of the target without "check-" or "check-go-". tools/check-summary.sh needs it.
check: | .cache/go .cache/npm
	@$(MAKE) --no-print-directory --jobs=4 --keep-going --output-sync=target check-all
	@echo "All checks passed."

check-all: check-sql check-sql-text check-private-links check-node check-shell check-docker check-lua check-helm check-chart check-install check-platform check-parts check-api $(GO_MODULES:%=check-go-%)

.cache/go .cache/npm:
	@mkdir -p $@

# The checkers come from the shared codebase, and other tools from their projects. tools/go.mod has all versions.
check-tools:
	@echo "== tools: go.mod and build"
	@$(GO_RUN) -w /src/tools $(GO_IMAGE) sh -c 'go mod tidy -diff && mkdir -p /cache/bin && go build -o /cache/bin/ tool'

# The rules are in .sqlfluff. It reads the syntax of PostgreSQL 18, but no text between $$, see there.
# "== " starts a step in the log, so the name of a file must not have it.
check-sql:
	@echo "== sql: SQLFluff"
	@$(FIND) -name '*.sql' -print0 | xargs -0 docker run --rm -v $(CURDIR):/sql:ro $(SQLFLUFF_IMAGE) lint --disable-progress-bar --nocolor | sed 's/^== //'

# All tracked and new files of each language, except the .sql files.
check-sql-text: check-tools
	@echo "== sql-text: SQL text is only in .sql files"
	@git ls-files --cached --others --exclude-standard | grep -v '\.sql$$' | while read -r file; do if [ -f "$$file" ]; then echo "$$file"; fi; done | \
		docker run --rm -i $(USER_ARGS) -v $(CURDIR):/src:ro -w /src $(GO_IMAGE) .cache/go/bin/sqltext

# This repository is public. The arguments are the public repositories, so a link to each other one is a fault.
check-private-links: check-tools
	@echo "== private-links: each link is public"
	@git ls-files --cached --others --exclude-standard | while read -r file; do if [ -f "$$file" ]; then echo "$$file"; fi; done | \
		docker run --rm -i $(USER_ARGS) -v $(CURDIR):/src:ro -w /src $(GO_IMAGE) \
		.cache/go/bin/privatelinks Scrollout/scrollout-f2-gateway Scrollout/scrollout-f2-shared

$(GO_MODULES:%=check-go-%): check-go-%: check-tools
	@tools/check-go.sh $*

check-node:
	@$(NODE_RUN) $(NODE_IMAGE) bash tools/check-node.sh

# The second run checks the scripts inside the YAML files.
check-shell:
	@echo "== shell: ShellCheck of the .sh files"
	@$(FIND) -name '*.sh' -print0 | xargs -0 docker run --rm -v $(CURDIR):/mnt:ro $(SHELLCHECK_IMAGE) --enable=all
	@echo "== shell: ShellCheck of the scripts in the YAML files"
	@mkdir -p .cache
	@docker run --rm $(USER_ARGS) -e HOME=/tmp -v $(CURDIR):/src -w /src --entrypoint bash $(INSTALLER_IMAGE) tools/shell-in-yaml.sh .cache/shell-in-yaml
	@cd .cache/shell-in-yaml && find . -name '*.sh' -print0 | xargs -0 docker run --rm -v $(CURDIR)/.cache/shell-in-yaml:/mnt:ro $(SHELLCHECK_IMAGE) --enable=all

check-docker:
	@echo "== docker: hadolint"
	@$(FIND) -name '*Dockerfile' -print0 | xargs -0 docker run --rm -v $(CURDIR):/src:ro -w /src $(HADOLINT_IMAGE) hadolint --failure-threshold style

# Rspamd uses LuaJIT, and gives its settings to a file through the global name "rspamd_config".
check-lua:
	@echo "== lua: Luacheck"
	@$(FIND) -name '*.lua' -print0 | xargs -0 docker run --rm -v $(CURDIR):/src:ro -w /src $(LUACHECK_IMAGE) --std luajit --globals rspamd_config --max-cyclomatic-complexity 10 --
	@docker run --rm $(USER_ARGS) -e HOME=/tmp -v $(CURDIR):/src -w /src $(GO_IMAGE) tools/check-lua-types.sh
	@for test in $(LUA_TESTS); do \
		echo "== lua: the own rules of Rspamd, test $$test.lua"; \
		docker run --rm --network none -v $(CURDIR)/content-filter:/src:ro -e F2_RULES=/src/local.d -e F2_SEED -e F2_COUNT --entrypoint rspamadm \
			$(RSPAMD_IMAGE) lua /src/tests/$$test.lua; \
	done
	@tools/check-lua-coverage.sh $(RSPAMD_IMAGE) $(LUA_TESTS)

check-helm:
	@echo "== helm: lint"
	@if [[ -f deploy/chart/Chart.yaml ]]; then \
		docker run --rm $(USER_ARGS) -v $(CURDIR):/src:ro -w /src $(HELM_IMAGE) lint --strict --values deploy/local/values.yaml --set images.keycloak=x,images.config-api=x,images.smtp-access=x,images.mta-in=x,images.content-filter=x,images.admin-ui=x deploy/chart; \
	else echo "no chart yet"; fi

check-chart:
	@docker run --rm $(USER_ARGS) -v $(CURDIR):/src:ro -w /src --entrypoint bash $(HELM_IMAGE) tools/check-chart.sh

# The image has bash. The test replaces helm itself.
check-install:
	@docker run --rm $(USER_ARGS) -v $(CURDIR):/src:ro -w /src --entrypoint bash $(HELM_IMAGE) tools/check-install.sh

# It downloads the charts at its first run.
check-platform:
	@docker run --rm $(USER_ARGS) -e HOME=/tmp -v $(CURDIR):/src -w /src --entrypoint bash $(HELM_IMAGE) tools/check-platform.sh

check-parts:
	@tools/check-parts.sh

# BASE=<commit> is the older version. Without it, the main branch on GitHub.
check-api: check-tools
	@tools/check-api.sh $(BASE)

# Makes the OpenAPI files again after a change of a TypeSpec source.
contracts: | .cache/npm
	@$(NODE_RUN) -w /src/contracts $(NODE_IMAGE) sh -c 'npm ci --no-audit --no-fund && npx tsp format "*.tsp" && npm run --silent build'
