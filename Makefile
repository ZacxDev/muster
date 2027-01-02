# muster developer tasks.
#
# Every target here is something CI also runs, spelled the same way. A gate that
# exists only in CI is a gate contributors discover by having it go red.
#
# ⚠ THAT SENTENCE WAS FALSE FOR `css-check` AND IS TRUE AGAIN. Nothing in CI ran
# it, so a stale or thin web/static/app.css could merge with a full green tick —
# and `go:embed` makes that file a BUILD INPUT, so what merges is what ships. The
# `css` job in .github/workflows/ci.yml runs it now, and so does the Dockerfile's
# first stage. The exception that remains, and is deliberate: `test-liveenv`,
# which needs a real coding-agent session in the process environment and cannot
# run on a runner at all.

SHELL := /usr/bin/env bash

COMPOSE ?= docker compose
COMPOSE_FILE := docker-compose.test.yml

# The published port of the throwaway Postgres. 55432 by default, which is what
# docs/development.md, CONTRIBUTING.md and internal/dbtest's doc all spell literally.
#
# 🔴 IT IS A VARIABLE SO TWO CHECKOUTS CAN EACH HAVE THEIR OWN DATABASE, AND IT IS
# `export`ED SO `docker compose` INTERPOLATES THE SAME VALUE THIS FILE USES. Make
# does not pass an unexported variable to a recipe's environment, and compose
# would then silently fall back to its own `:-55432` default — publishing 55432
# while TEST_DSN named the port you asked for. The two must come from one
# variable or they drift, which is the identical failure the compose file's header
# records for POSTGRES_DB.
MUSTER_TEST_PG_PORT ?= 55432
export MUSTER_TEST_PG_PORT

# The DSN docker-compose.test.yml serves. It is stated ONCE, here, and
# `test-db` prints it — two copies is how a recipe drifts into naming the wrong
# database, which is the specific failure that file's header is about.
TEST_DSN := postgres://muster:muster@127.0.0.1:$(MUSTER_TEST_PG_PORT)/muster_test?sslmode=disable

.PHONY: deadcode release-dry-run release-logic-test release-tooling-test changelog compose-check compose-up-test features-config-test install-guide-test build vet run image test test-db test-db-down test-liveclaude leakscan css css-check check help verb-ledger icons e2e screenshots docshots-check

# The stylesheet the UI serves, and the classes that prove each Tailwind content
# entry is still matching something. See css-check.
CSS_OUT := web/static/app.css
CSS_IN := web/css/input.css
TAILWIND ?= npx --yes tailwindcss@3

# 🔴 EACH ENTRY IS A POSITIVE CONTROL FOR ONE CONTENT GLOB, NOT DECORATION.
# Every class below is written in exactly one place in the tree and is reachable
# ONLY through `./internal/ui/**/*.go`. Measured with that glob deliberately
# pointed at a non-existent directory: Tailwind exits 0, emits a VALID 7,139-byte
# stylesheet instead of the real one, and every class here drops to zero
# occurrences. That is the whole hazard — there is no error, no warning in the
# exit code, and nothing on a developer's machine looks wrong.
#
# ⚠ THE FULL SIZE IS DELIBERATELY NOT RESTATED HERE ANY MORE. This comment said
# "38,274-byte" and the real file was 38,657 by the time anyone measured — a
# hardcoded figure with nothing deriving it does not stay true, it stays
# written. css-check PRINTS the byte count on every run, which is a producer;
# the 7,139 stays because it is a property of the FAILURE mode (an all-globs-miss
# build), not of this tree, and it is the number that makes the point. (It was
# 5,594 until the palette became custom properties: the token block in
# input.css is base CSS that is emitted whatever the globs match.)
#
# ⚠ PLAIN ALPHANUMERIC CLASSES ONLY, AND THAT IS A HARNESS FIX RATHER THAN A
# TASTE. A responsive or opacity-modified class (`lg:pl-72`, `bg-rose-500/95`)
# is escaped in the CSS as `.lg\:pl-72`, and carrying that backslash through
# Make into a shell into grep's pattern language made grep warn about a "stray \
# before :" and match nothing — a MISSING verdict for a class that was present.
# That is the instrument failing, reported as a finding about the code.
# Each of these is written in a different moved view, so the set spans the glob
# rather than sampling one file.
#
# 🔴 THE PALETTE IS ROLE TOKENS NOW, AND THE FIRST FOUR ARE TOKEN UTILITIES ON
# PURPOSE. A broken `theme.extend.colors` in tailwind.config.js does not error
# either: Tailwind just stops recognising `bg-s1`-style classes and emits a
# stylesheet with no colours at all. `text-accent`, `bg-danger`,
# `bg-st-review-bg` and `text-st-warning-fg` are each written only under
# internal/ui and each needs a different branch of that colour map (a flat role,
# a second flat role, and two different nested status pairs), so a missing role
# or a mangled `st` block fails here instead of shipping.
#
# ⚠ `bg-s1` IS DELIBERATELY NOT A CONTROL even though it is the most common
# surface: login.go writes `bg-s1/70`, and `grep -F bg-s1` matches the escaped
# `.bg-s1\/70` too, so it would stay present with the internal/ui glob broken.
#
# 🔴 THE LAST CLASS COVERS A DIFFERENT CONTENT ENTRY, NOT ANOTHER VIEW.
# `text-balance` is written ONLY in internal/api/login.go — the sign-in page,
# the one document this app emits from outside internal/ui — so it is the
# positive control for that entry. Without it, deleting `./internal/api/login.go`
# from tailwind.config.js would ship a login page with an unwrapped heading
# and every check here would stay green. `-mt-3` is the same for the ask
# page's entry, internal/api/attention_ask_page.go, the only file writing it
# (askPageSourceRowClass; it was `gap-x-4`, the page's footer, until the
# footer's links moved into the source row).
CSS_REQUIRED_CLASSES := text-accent bg-danger bg-st-review-bg text-st-warning-fg text-balance -mt-3

# The pages content document's twin of app.css (web/css/page-content.css,
# tailwind.pages.config.js): the same palette and theme, only the utilities
# the markdown renderer writes, scoped under .mp-markdown. Built and checked
# beside app.css by the two targets below, the same two ways.
#
# Its controls: `.mp-markdown .list-decimal` proves the one content entry
# (internal/ui/markdown.go) still matches AND the scoping is on (an unscoped
# build writes `.list-decimal` with no prefix); `--mu-accent:` proves the
# palette import (web/css/tokens.css) still lands in it.
PAGE_CSS_OUT := internal/pages/content_theme.css
PAGE_CSS_IN := web/css/page-content.css
PAGE_CSS_CONFIG := tailwind.pages.config.js
PAGE_CSS_REQUIRED := .mp-markdown__.list-decimal --mu-accent:

help:
	@echo "muster:"
	@echo "  make build        go build ./... (muster-server, muster, muster-migrate)"
	@echo "  make run          the server, against \$$DATABASE_URL (see docs/development.md)"
	@echo "  make image        the container image, css-check included"
	@echo "  make vet          go vet ./..."
	@echo "  make deadcode     every unreachable function is in .github/deadcode-ledger.txt (two-way)"
	@echo "  make test-db      start the throwaway Postgres, migrate it, print the exports"
	@echo "                    (MUSTER_TEST_PG_PORT=55433 make test-db for a second checkout)"
	@echo "  make test         CI's full Go suite, database REQUIRED (CI runs it; locally run only the tests you changed)"
	@echo "  make leakscan     the leak gate, self-test first"
	@echo "  make verb-ledger  prove the BUILT muster CLI exposes exactly its specified verbs"
	@echo "  make css          rebuild $(CSS_OUT) from the Go views"
	@echo "  make css-check    prove the committed stylesheet matches the views"
	@echo "  make check        CI's full run: vet + test + leakscan + css-check (not the local loop)"
	@echo "  make e2e          the Playwright suite (needs MUSTER_E2E_DATABASE_URL=…/<name>_e2e)"
	@echo "  make screenshots  regenerate docs/img/ (PNGs + phone-flow.gif) from fixture data (same database, plus Docker, ffmpeg)"
	@echo "  make docshots-check  run the screenshot spec as a check, images to a temp dir (same database, plus Docker)"
	@echo "  make test-db-down stop and remove the throwaway Postgres"
	@echo "  make release-dry-run  build every GitHub Release asset into dist/ (RELEASE_VERSION=0.0.0)"
	@echo "  make release-logic-test  the tag-run logic: release publish (fake gh), stt-cohere build-or-retag"
	@echo "  make release-tooling-test  release notes, manifests, asset docs, action pins, install.sh platforms (no network)"
	@echo "  make changelog        rewrite CHANGELOG.md from every release tag (needs gh; the release flow's bump PR runs it)"
	@echo "  make compose-check    deploy/docker-compose.yml is valid, every profile, every healthcheck"
	@echo "  make compose-up-test  bring the compose stack up from a local image (IMAGE, VERSION) and probe it,"
	@echo "                        then the s3 and stt profiles (COMPOSE_UP_PROFILES; stt needs espeak-ng)"
	@echo "  make features-config-test  docs/features.md, .env.example and the compose file agree"
	@echo "  make test-liveclaude  answer a REAL Claude Code's AskUserQuestion pickers (run on every Claude Code upgrade)"

build:
	go build ./...

vet:
	go vet ./...

# 🔴 NO FUNCTION IS DEAD UNLESS THE LEDGER SAYS WHY. deadcode lists every
# function no main and no test can reach, and EXITS 0 WHATEVER IT FINDS, so the
# verdict is .github/scripts/deadgate.py against .github/deadcode-ledger.txt:
# a dead function that is not listed fails (NEW), and so does a listed one that
# is no longer reported (STALE). pipefail makes a scan that could not load the
# module fail the target instead of feeding the verdict a short stream. CI's
# `build` job runs this target, spelled the same way.
#
# ⚠ DEADCODE_TAGS IS EVERY OPT-IN BUILD TAG IN THE TREE, so a function only a
# tag-gated test calls (tmuxit, chart, ...) is not reported dead.
# tests/deadgate_test.py derives the set from the `//go:build` lines and fails
# when this list and the tree disagree. The OS names and muster_client_only
# are deliberately absent: each switches a build VARIANT, and turning one on
# removes the files its negation guards.
DEADCODE ?= go run golang.org/x/tools/cmd/deadcode@v0.52.0
DEADCODE_TAGS := chart,e2emirror,e2eterm,liveclaude,liveenv,opencodereal,realcli,s3live,tmuxit

deadcode:
	python3 tests/deadgate_test.py
	set -o pipefail; $(DEADCODE) -test -tags $(DEADCODE_TAGS) ./... | python3 .github/scripts/deadgate.py --ledger .github/deadcode-ledger.txt

# Run the server. Every MUSTER_* name is spelled once, in
# internal/cmd/server/config.go; DATABASE_URL is required and the binary says so.
# The server does not start without MUSTER_HOOK_TOKEN; unless the environment
# sets one, scripts/dev-hook-token.sh makes one once into .dev.env (gitignored,
# mode 600) and reuses it, refusing an empty or short value. Give the same
# value to a dev muster-mirror or hook: `. ./.dev.env`.
run:
	@tok=$$(scripts/dev-hook-token.sh .dev.env) && MUSTER_HOOK_TOKEN=$$tok exec go run ./cmd/muster-server

# 🔴 THE IMAGE BUILD RUNS css-check IN ITS FIRST STAGE, so this target is also
# the cheapest end-to-end proof that the stylesheet the container would serve is
# the one the views produce. VERSION reaches api.BuildVersion, which /health and
# /readyz report.
#
# ⚠ VERSION REACHES THE SERVER ONLY. The agent-side CLI in the same image is
# built from the same tree with no `-X` at all, so it reports `main.buildVersion`'s
# default (`dev`), not this value. Same source, different reported version — see
# the comment on that build step in Dockerfile.
#
# DOCKER_BUILD_FLAGS is passed through verbatim (CI's GHCR publish adds its OCI
# source/revision labels with it); empty by default, so this target is unchanged
# for every other caller.
IMAGE ?= muster-server
VERSION ?= dev
DOCKER_BUILD_FLAGS ?=
image:
	docker build $(DOCKER_BUILD_FLAGS) --build-arg VERSION=$(VERSION) -t $(IMAGE):$(VERSION) .

# 🔴 `MUSTER_TEST_REQUIRE_DB=1` IS THE POINT OF THIS TARGET, NOT DECORATION.
# Bare `go test ./...` with no database SKIPS every Postgres-backed test and
# reports GREEN — a verdict about a suite that executed none of the store logic,
# indistinguishable in the output from one that executed all of it. This target
# refuses to produce that verdict: without a database it FAILS, naming the
# variable and the way to start one.
#
# ⚠ IT DOES NOT START THE DATABASE FOR YOU, and that is deliberate. A test
# target that silently provisions infrastructure hides how long it takes and
# what it costs, and it makes `make test` unusable against a Postgres you
# already have. Run `make test-db` once; it prints what to export.
test:
	MUSTER_TEST_DATABASE_URL="$${MUSTER_TEST_DATABASE_URL:-$(TEST_DSN)}" \
	MUSTER_TEST_REQUIRE_DB=1 \
	go test -race -cover ./...

# Drive a REAL Claude Code's AskUserQuestion picker (internal/askdrive) in a
# scratch tmux server: every shape of question, the CLI's record checked, the
# redraw lag re-measured. 🔴 RUN IT ON EVERY CLAUDE CODE UPGRADE — the driver
# reads the picker's screen, and a changed layout shows up here first (and in
# muster as an "unrecognised" answer, muster_mirror_ask_typing_total). Needs a
# logged-in `claude` on PATH; spends a few model turns. Never in CI.
test-liveclaude:
	tests/liveclaude.sh

# Start the throwaway Postgres, wait for it, and migrate the TEMPLATE once.
#
# 🔴 THE MIGRATE STEP IS NOT OPTIONAL BOOKKEEPING. internal/dbtest gives each
# test package its own database by `CREATE DATABASE … TEMPLATE`, copying an
# already-migrated schema. Skip this and nothing breaks — but every package
# bootstraps the schema itself, which is the slow path this design exists to
# avoid.
test-db:
	$(COMPOSE) -f $(COMPOSE_FILE) up -d --wait
	DATABASE_URL="$(TEST_DSN)" go run ./cmd/muster-migrate
	@echo
	@echo "Postgres is up and the template is migrated. Export these:"
	@echo
	@echo "    export MUSTER_TEST_DATABASE_URL='$(TEST_DSN)'"
	@echo "    export MUSTER_TEST_REQUIRE_DB=1"
	@echo
	@echo "The second one turns a missing database from a SKIP into a FAILURE."
	@echo "Without it a suite that ran nothing still reports green."

test-liveenv: ## run the live-environment controls (needs a real coding-agent session)
	@# These are behind `//go:build liveenv` because they read their inputs from the
	@# REAL process environment. They are NOT in `make test` on purpose: as t.Skip
	@# they silently no-op'd on CI and the run still looked green.
	go test -tags liveenv -run 'REALProcessEnvironment|SessionIDIsReadableFromThisProcess' -v ./cmd/muster/
	@# The agent-chat controls need a reachable agent runtime, not a coding-agent
	@# session — see internal/agentgateway/liveruntime_test.go for the variables
	@# and the port-forward recipe. They are the closing condition the OWED record in
	@# internal/agents/responses.go wrote for itself: the httptest suite proves what
	@# goes on the wire, and only these prove a runtime accepts it.
	@#
	@# 🔴 MUSTER_LIVE_AGENT_EXPECT_TOOLS DECIDES WHETHER A TOOL-CELL FAILURE IS FATAL —
	@# NOT WHETHER THE CELL RUNS. An earlier heading called it "OPT-IN", which described
	@# a first draft that skipped before doing any work: with a runtime declared that
	@# measured nothing while calling itself a measurement. The cell now RUNS whenever a
	@# runtime is declared and reports what it found; the variable only escalates a
	@# failure to the target. It shipped unconditionally red — the tool
	@# cell cannot pass without a runtime that BOTH speaks the shape agents.ToolDef
	@# sends AND has a working model credential, and no single pod had both — with a
	@# comment here pre-excusing the red. A comment excusing a red gate IS the
	@# click-through training claude/RULES.md names, not a defence against it; and it
	@# also made the TARGET'S EXIT CODE unreadable — the cmd/muster cell runs first and
	@# printed its own verdict fine, so what an always-red cell buried was whether the
	@# target as a whole passed. An earlier wording said "the cell's verdict", which is
	@# measurably not what happened.
	@# So: no runtime declared (no ADDR/TOKEN) => skip, nothing to talk to. Runtime
	@# declared => the cell RUNS and reports. Plus EXPECT_TOOLS => a failure is the
	@# target's failure too.
	go test -tags liveenv -count=1 -run 'RealTurnAgainstALiveRuntime|RealTOOLTurnAgainstALiveRuntime' -v ./internal/agentgateway/

test-db-down:
	$(COMPOSE) -f $(COMPOSE_FILE) down -v

# 🔴 THE SELF-TEST RUNS FIRST, AND THE `&&` IS LOAD-BEARING. A scanner that
# cannot go red reports zero findings exactly the way a clean tree does. The
# self-test proves it can refuse a realistic sensitive string, produce a
# non-zero count, and NOT refuse legitimate content — and only then is the scan
# below a measurement rather than a claim.
leakscan:
	python3 tests/leakscan_test.py && python3 tests/leakscan.py --self-test && python3 tests/leakscan.py

# Render the icons from their SVG sources in web/icon-src/. The PNGs are
# committed — they are go:embed inputs — so this runs only when a source
# changes. Needs rsvg-convert (librsvg); on NixOS:
#   nix-shell -p librsvg --run 'make icons'
# 🔴 THE MARK'S SOURCES ARE THE BRAND PACK'S OWN FILES, BYTE FOR BYTE
# (docs/brand.md): icon.svg, icon-maskable.svg, favicon.svg, mark-mono-white.svg
# and lockup-horizontal.svg. Never edit them here; copy the pack's file over.
# The pack's PNGs come out of the same rsvg-convert call, so the renders below
# are byte-identical to its png/ exports. Two files are served as SVG and are
# copied, not rendered. The badge is the mono mark placed in a 72 px square
# (64 px wide, centred): Android draws a badge from its alpha only.
# The sizes are asserted against the manifest by TestManifestImagesShipAtTheirDeclaredSize,
# and every brand file against the pack by internal/api/brand_assets_test.go.
# ⚠ A GENERATOR, NOT A GATE, so CI does not run it (the header's "every target
# runs in CI" is about checks). The gate is those tests, which read the files.
# The manifest screenshots are generated the same way by `npm run capture` in
# e2e/ (seeded fixture data only).
ICON_SRC := web/icon-src
ICON_OUT := web/static/icons
RSVG ?= rsvg-convert
icons:
	$(RSVG) -w 192 -h 192 $(ICON_SRC)/icon.svg -o $(ICON_OUT)/icon-192.png
	$(RSVG) -w 512 -h 512 $(ICON_SRC)/icon.svg -o $(ICON_OUT)/icon-512.png
	$(RSVG) -w 180 -h 180 $(ICON_SRC)/icon.svg -o $(ICON_OUT)/apple-touch-icon.png
	$(RSVG) -w 192 -h 192 $(ICON_SRC)/icon-maskable.svg -o $(ICON_OUT)/maskable-192.png
	$(RSVG) -w 512 -h 512 $(ICON_SRC)/icon-maskable.svg -o $(ICON_OUT)/maskable-512.png
	$(RSVG) -w 32 -h 32 $(ICON_SRC)/favicon.svg -o $(ICON_OUT)/favicon-32.png
	$(RSVG) -w 64 -a --page-width 72 --page-height 72 --left 4 --top 12.32 $(ICON_SRC)/mark-mono-white.svg -o $(ICON_OUT)/badge-72.png
	cp $(ICON_SRC)/favicon.svg $(ICON_OUT)/favicon.svg
	cp $(ICON_SRC)/lockup-horizontal.svg $(ICON_OUT)/lockup-horizontal.svg
	$(RSVG) -w 96 -h 96 $(ICON_SRC)/shortcut-new.svg -o $(ICON_OUT)/shortcut-new-96.png
	$(RSVG) -w 96 -h 96 $(ICON_SRC)/shortcut-tasks.svg -o $(ICON_OUT)/shortcut-tasks-96.png
	@# The notification kind badges (internal/push/kinds.go Kinds): white glyphs
	@# on transparent, 96 px; Android draws a badge from its alpha only.
	@# Their own directories, apart from the brand pack's (brand_assets_test.go).
	mkdir -p web/static/badges
	for f in web/badge-src/*.svg; do $(RSVG) -w 96 -h 96 "$$f" -o web/static/badges/$$(basename "$$f" .svg)-96.png; done

# Rebuild the stylesheet from the Go views.
css:
	mkdir -p $(dir $(CSS_OUT))
	$(TAILWIND) -i $(CSS_IN) -o $(CSS_OUT) --minify
	$(TAILWIND) -c $(PAGE_CSS_CONFIG) -i $(PAGE_CSS_IN) -o $(PAGE_CSS_OUT) --minify

# 🔴 TAILWIND CANNOT FAIL THE WAY YOU NEED IT TO, SO THIS TARGET FAILS FOR IT.
#
# Tailwind emits rules only for classes it FINDS. A content entry that matches
# nothing is not an error and not a non-zero exit — it silently produces a
# smaller, perfectly valid stylesheet. The page then renders unstyled wherever
# that stylesheet is actually served, which is typically a container and not the
# machine the build ran on, so the first report is "it looks broken in prod".
#
# Two separate claims are checked here, and they fail for different reasons:
#
#   1. THE BUILD STILL REACHES THE VIEWS. Rebuild into a scratch file and assert
#      each class in CSS_REQUIRED_CLASSES is present. A zero here means a content
#      glob stopped matching — the silent case above.
#   2. THE COMMITTED STYLESHEET IS THE ONE THOSE VIEWS PRODUCE. Compare the
#      scratch build against the committed file byte for byte. $(CSS_OUT) is
#      COMMITTED, not gitignored, precisely because a later `go:embed` will make
#      it a build input — and this repository's .gitignore says in its first line
#      that nothing `go build` needs may be ignored, because the project muster
#      came from ignored exactly this file and broke `go build` on a fresh clone.
#      Committing it without this comparison would just move the failure from
#      "missing" to "stale", so both halves ship together.
#
# ⚠ `cmp`, NOT a parsed diff summary. Parsing another tool's output makes its
# FORMAT a dependency; cmp answers the only question here with an exit code.
css-check:
	@set -e; \
	tmp="$$(mktemp -d)"; trap 'rm -rf "$$tmp"' EXIT; \
	$(TAILWIND) -i $(CSS_IN) -o "$$tmp/app.css" --minify >/dev/null 2>&1; \
	test -s "$$tmp/app.css" || { echo "css-check: the build produced an EMPTY stylesheet"; exit 1; }; \
	for c in $(CSS_REQUIRED_CLASSES); do \
	  grep -qF -- "$$c" "$$tmp/app.css" || { \
	    echo "css-check: '$$c' is MISSING from the built stylesheet."; \
	    echo "  A Tailwind content entry has stopped matching. Tailwind does not"; \
	    echo "  error on this — it emits a smaller valid file and exits 0."; \
	    echo "  Check the content globs in tailwind.config.js."; \
	    exit 1; }; \
	done; \
	test -f $(CSS_OUT) || { echo "css-check: $(CSS_OUT) is not committed — run 'make css'"; exit 1; }; \
	cmp -s "$$tmp/app.css" $(CSS_OUT) || { \
	  echo "css-check: $(CSS_OUT) is STALE — the views have changed since it was built."; \
	  echo "  Run 'make css' and commit the result."; \
	  exit 1; }; \
	echo "css-check: $$(wc -c < $(CSS_OUT)) bytes, all $(words $(CSS_REQUIRED_CLASSES)) control classes present, committed copy matches"; \
	$(TAILWIND) -c $(PAGE_CSS_CONFIG) -i $(PAGE_CSS_IN) -o "$$tmp/page.css" --minify >/dev/null 2>&1; \
	test -s "$$tmp/page.css" || { echo "css-check: the pages build produced an EMPTY stylesheet"; exit 1; }; \
	for c in $(PAGE_CSS_REQUIRED); do \
	  c="$${c//__/ }"; \
	  grep -qF -- "$$c" "$$tmp/page.css" || { \
	    echo "css-check: '$$c' is MISSING from the pages stylesheet."; \
	    echo "  Check $(PAGE_CSS_CONFIG) and $(PAGE_CSS_IN)."; \
	    exit 1; }; \
	done; \
	test -f $(PAGE_CSS_OUT) || { echo "css-check: $(PAGE_CSS_OUT) is not committed — run 'make css'"; exit 1; }; \
	cmp -s "$$tmp/page.css" $(PAGE_CSS_OUT) || { \
	  echo "css-check: $(PAGE_CSS_OUT) is STALE — the markdown renderer or the palette changed since it was built."; \
	  echo "  Run 'make css' and commit the result."; \
	  exit 1; }; \
	echo "css-check: $$(wc -c < $(PAGE_CSS_OUT)) bytes, all $(words $(PAGE_CSS_REQUIRED)) pages controls present, committed copy matches"

# 🔴 THE VERB SET, ASSERTED AGAINST A BINARY RATHER THAN AGAINST THE SOURCE.
# cmd/muster/tree_test.go pins the same twelve verbs by walking the cobra tree in
# process; it cannot see which binary a BUILD produced. This target compiles
# cmd/muster and interrogates the result, which is the only view that catches a
# build wired to the wrong package. `nix build .#muster` runs the identical
# script as its installCheckPhase — this is the spelling for a checkout with no
# nix.
#
# ⚠ IT BUILDS INTO A TEMPORARY DIRECTORY, NOT THE TREE. A stray `muster` binary
# beside the source is the kind of artefact that gets committed once.
verb-ledger:
	@set -e; \
	tmp="$$(mktemp -d)"; trap 'rm -rf "$$tmp"' EXIT; \
	go build -o "$$tmp/muster" ./cmd/muster; \
	tests/verb-ledger.sh "$$tmp/muster"

# The browser suite, as CI's `e2e` job runs it: playwright, then the verdict
# (pass floor + skip cap) whatever playwright's exit code was. Needs a Postgres
# database whose name ends in _e2e (the seed truncates it) and `npm ci` +
# `npx playwright install chromium` in e2e/ once. CI runs it in legs
# (e2e/legs.json); `MUSTER_E2E_LEG=N make e2e` runs leg N and its leg verdict.
e2e:
	@cd e2e && MUSTER_E2E_REQUIRE_FULL=1 npx playwright test; rc=$$?; \
	node verdict.mjs $${MUSTER_E2E_LEG:+--leg $$MUSTER_E2E_LEG} test-results/results.json && exit $$rc

# Regenerate the documentation's screenshots (docs/img/) from the e2e harness:
# the seeded fixture board and two fake mirrored hosts, phone shots at 390×844
# and 2× (one desktop shot at 1280×800, also 2×), plus the README's two animations,
# phone-flow.gif and ask-flow.gif, assembled here from the frames the spec writes
# to e2e/.state/phone-flow/ and e2e/.state/ask-flow/. A
# GENERATOR — CI never rewrites docs/img; what CI runs is `docshots-check`
# below, the same spec with its images sent to a temp dir. Needs what `make
# e2e` needs, plus Docker for the GoTrue container the passkey shot signs in
# against, and ffmpeg for the animation. pngquant is used when present. On
# NixOS:
#   nix-shell -p ffmpeg pngquant --run 'make screenshots'
# Every PNG must end up at or under 200 KB and each GIF under 2 MB either way.
# Set MUSTER_E2E_PORT to move every port the harness binds (env.ts) off the
# defaults when another checkout's suite may be running on this machine.
# Each animation is <name>: frames in e2e/.state/<name>/frames.txt, the GIF at
# docs/img/<name>.gif.
FLOWS := phone-flow ask-flow
# README images shot outside this repository (docs/testing.md): never
# re-quantized here, so a screenshots run leaves them byte for byte.
NOT_SHOT_HERE := docs/img/queue-next.png docs/img/officer-ask.png
screenshots:
	@command -v ffmpeg >/dev/null 2>&1 || { echo "screenshots: ffmpeg not found; it assembles the docs/img/*.gif animations (nix-shell -p ffmpeg)"; exit 1; }
	@cd e2e && MUSTER_E2E_DOCSHOTS=1 npx playwright test
	@if command -v pngquant >/dev/null 2>&1; then pngquant --force --ext .png --quality 65-90 $(filter-out $(NOT_SHOT_HERE),$(wildcard docs/img/*.png)); \
	  else echo "screenshots: pngquant not found; images left as captured"; fi
	@for n in $(FLOWS); do \
	  ffmpeg -loglevel error -y -f concat -safe 0 -i e2e/.state/$$n/frames.txt \
	    -vf 'split[a][b];[a]palettegen=stats_mode=diff[p];[b][p]paletteuse=dither=none:diff_mode=rectangle' \
	    -loop 0 docs/img/$$n.gif || exit 1; done
	@for f in docs/img/*.png; do s=$$(wc -c < "$$f"); echo "$$f: $$s bytes"; \
	  test "$$s" -le 204800 || { echo "screenshots: $$f is over 200 KB"; exit 1; }; done
	@for n in $(FLOWS); do f=docs/img/$$n.gif; s=$$(wc -c < $$f); echo "$$f: $$s bytes"; \
	  test "$$s" -le 2097152 || { echo "screenshots: $$f is over 2 MB"; exit 1; }; done

# The screenshot spec as a CHECK: every shot taken, written to a temp dir, and
# the JSON report judged by `verdict.mjs --docshots` (no failure, no skip, every
# test from docshots/docs.spec.ts). 🔴 IT EXISTS BECAUSE THE GENERATOR ROTTED
# UNSEEN: #479 collapsed the touch composer, the suite moved to revealBox() and
# this spec did not, so `make screenshots` failed at its step-up (passkey) shot
# — "locator.fill: … waiting for locator('#mv-input') … element is not visible"
# — and the README's ask-flow GIF kept showing the pre-#620 Asks page. CI's
# `docshots` job runs this target.
docshots-check:
	@out=$$(mktemp -d) && cd e2e && MUSTER_E2E_DOCSHOTS=1 MUSTER_E2E_DOCSHOTS_OUT=$$out npx playwright test; rc=$$?; \
	rm -rf "$$out"; node verdict.mjs --docshots test-results/results.json && exit $$rc

# INSTALL.md's shell blocks, run against faked docker/curl/tailscale/ssh in a
# temp HOME (tests/install_guide_test.py): nothing on this machine is touched.
install-guide-test:
	python3 tests/install_guide_test.py

# docs/features.md's anchors, and deploy/.env.example, the compose file and the
# server's variables agreeing (tests/features_config_test.py); the guides, their
# index and docs/features.md agreeing (tests/docs_guides_test.py); the README,
# the docs index and the community files (tests/repo_front_door_test.py);
# docs/how-it-works.md's pictures as their script draws them
# (tests/how_diagrams_test.py); and AGENTS.md's size ceiling and CONTRIBUTING.md's `make check` list (tests/agents_md_test.py). Static.
features-config-test:
	python3 tests/features_config_test.py
	python3 tests/docs_guides_test.py
	python3 tests/repo_front_door_test.py
	python3 tests/how_diagrams_test.py
	python3 tests/agents_md_test.py

check: vet deadcode test leakscan css-check verb-ledger install-guide-test features-config-test

# The release pipeline, without a tag: the exact asset set the `release` job in
# .github/workflows/ci.yml publishes, built and self-verified into dist/
# (scripts/release-build.sh). CI's `release-dry-run` job runs it on every PR
# ready for review (not on a draft) and on every push to main.
RELEASE_VERSION ?= 0.0.0
release-dry-run:
	scripts/release-build.sh $(RELEASE_VERSION)

# The tag-only jobs' decision logic, with no tag and no GitHub writes.
release-logic-test:
	tests/release-publish-test.sh
	tests/stt-cohere-source-test.sh

# The release's tooling, no network (CI: test, shard 0): notes/CHANGELOG and
# formula/manifest generators on fixtures, the documented assets against the
# built ones, every action SHA-pinned, install.sh's platforms and package
# choice, its CLI settings file and closing notes, ghcr-push.sh's attestation
# outputs.
release-tooling-test:
	python3 tests/release_notes_test.py
	python3 tests/release_manifests_test.py
	python3 tests/release_platforms_test.py
	tests/install-platform-test.sh
	tests/install-cli-env-test.sh
	tests/ghcr-push-output-test.sh
	tests/publish-packages-test.sh
	tests/changelog-bump-test.sh

# CHANGELOG.md from every vX.Y.Z tag (needs the tags fetched and `gh`): the
# same data and grouping as each release's notes (scripts/release-notes.py).
# The release flow's post-release pull request runs the same script.
changelog:
	scripts/changelog-bump.sh

# deploy/docker-compose.yml: `docker compose config` for every profile, plus the
# shape the install guide relies on. Pulls nothing, starts nothing.
compose-check:
	tests/compose-check.sh

# The compose stack brought up for real from a LOCAL image, probed, torn down:
#   make image IMAGE=muster-local VERSION=1.2.3 && make compose-up-test IMAGE=muster-local VERSION=1.2.3
compose-up-test:
	tests/compose-up.sh $(IMAGE) $(VERSION)

