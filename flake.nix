{
  description = "muster — an agent work queue and dispatcher: tasks, provisioning, and a fleet chief";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixpkgs-unstable";
    # 🔴 TEMPORARY: THE GO COMPILER ONLY, FROM A PINNED nixpkgs MASTER COMMIT.
    # go.mod's floor is `go 1.26.12` (the release that fixes the reachable
    # net/http advisories), and no nixpkgs channel carried go_1_26 1.26.12
    # yet; this commit does, and Hydra had built it. `goPinned` below is its
    # ONLY reader: everything else, including `buildGoModule` itself, comes
    # from `nixpkgs`. TO REMOVE IT once nixpkgs-unstable has go_1_26 >= the
    # floor: delete this input and the `nixpkgs-go` argument, make `goPinned`
    # return `pkgs.go_1_26`, and run `nix flake lock --update-input nixpkgs`.
    nixpkgs-go.url = "github:NixOS/nixpkgs/5a36420d43379fb38815843d5049a4d0284fd962";
  };

  outputs = { self, nixpkgs, nixpkgs-go }:
    let
      # Darwin is listed because everything here is pure Go and has no reason
      # not to build there. The IMAGE is Linux-only, and is exposed only on
      # Linux rather than failing at evaluation with a `dockerTools` error.
      #
      # 🔴 `x86_64-darwin` IS DELIBERATELY ABSENT, AND ITS ABSENCE IS
      # LOAD-BEARING. The nixpkgs this flake locks DROPPED that platform, so
      # listing it makes `nix flake show` and `nix flake check --all-systems`
      # exit 1 for the WHOLE flake, not just for that attribute — i.e. the two
      # canonical "is this flake healthy" commands go red while every CI job,
      # which builds explicit `x86_64-linux` attributes, stays green and cannot
      # see it. Re-add it only against a nixpkgs that still has it.
      systems = [ "x86_64-linux" "aarch64-linux" "aarch64-darwin" ];
      linuxSystems = [ "x86_64-linux" "aarch64-linux" ];

      forSystems = list: f: nixpkgs.lib.genAttrs list (system: f nixpkgs.legacyPackages.${system});
      forAll = forSystems systems;

      # 🔴 THE VERSION IS DERIVED, NEVER A LITERAL. A hand-maintained version
      # string is a claim nobody re-checks: it keeps its old value across the
      # commit that should have moved it, so an artefact ships mislabelled while
      # looking right, and every later reading of "which code is this" is wrong.
      # A git revision cannot disagree with the tree it was built from.
      # `dirtyShortRev` appears when the build came from a modified working
      # tree, which is itself the fact a reader of the tag most wants.
      version = self.shortRev or self.dirtyShortRev or "unknown";

      # 🔴 AN ALLOWLIST, NOT AN EXCLUDE LIST. A working tree of this repo will
      # hold caches, editor droppings and — the day someone runs the suite
      # against a local dump — data. An exclude list ships whatever nobody
      # thought to name. Flake source is already git-filtered, so untracked
      # files are not copied; but that is a property of how the source was
      # FETCHED, not of this derivation, and it does not hold for
      # `nix build path:.`. Stating the filter here makes the property true of
      # the derivation itself.
      #
      # 🔴 `migrations/*.sql` IS IN THIS FILTER AND ITS ABSENCE WOULD BE A BUILD
      # FAILURE, WHICH IS THE GOOD DIRECTION AND STILL WORTH NAMING. The files
      # are `//go:embed`ed by `internal/db`, and `loadMigrations` REFUSES an
      # embed that matched nothing — so a filter carrying only `.go` files fails
      # the build's own check phase with a message about the embed pattern, not
      # about the filter. Same class as `go.sum` below.
      #
      # 🔴 `web/` IS IN THIS FILTER BECAUSE WITHOUT IT NOTHING IN THIS FLAKE
      # BUILT AT ALL, AND THAT WENT UNNOTICED FOR THE WHOLE LIFE OF THE FLAKE.
      # Measured at 1bbef4d, before this line existed:
      #
      #     go: github.com/ZacxDev/muster/internal/api imports
      #             github.com/ZacxDev/muster/web: no required module provides
      #             package github.com/ZacxDev/muster/web
      #
      # — `nix build .#muster-migrate` failed in the *module-fetch* derivation,
      # i.e. the flake's only package, its `default`, its `app` and its only
      # `check` were ALL red on `main`. Nothing caught it because no CI job
      # builds a nix output (see the `nix` job added in ci.yml with this change,
      # which is what makes this filter's correctness observable).
      #
      # The mechanism is the generic hazard of an allowlist: `internal/api`
      # imports the root-level `web` package for its `//go:embed static`, and a
      # filter enumerating `cmd/` and `internal/` cannot see a dependency that
      # lives outside both. `go build ./...` on a real checkout is blind to it
      # because a real checkout has every file.
      #
      # ⚠ `web/static/**` IS CARRIED AS *BYTES*, NOT AS `.go` FILES — the only
      # rows in this filter that are. `//go:embed static` fails the build if the
      # directory is absent or empty, so narrowing this to `.go` would swap one
      # missing-package error for one missing-embed error. `web/css/input.css`
      # is deliberately NOT here: it is Tailwind's *input*, consumed by
      # `make css`, and no Go package reads it. `web/css/kit.css` IS (its own row
      # below): `web/kit.go` embeds it.
      onlyGo = pkgs: pkgs.lib.cleanSourceWith {
        src = ./.;
        name = "muster-source";
        filter = path: type:
          let rel = pkgs.lib.removePrefix (toString ./. + "/") (toString path);
          in
          (type == "directory" && (
            rel == "cmd" || rel == "internal" || rel == "web"
            || pkgs.lib.hasPrefix "cmd/" rel || pkgs.lib.hasPrefix "internal/" rel
            || rel == "web/static" || pkgs.lib.hasPrefix "web/static/" rel
            || rel == "web/css"
          ))
          # Every `.go` file directly in `web/`, not one named file: the row used
          # to be `web/static.go` alone, and when `web/asset.go` (web.Asset, the
          # content-hashed /static/ URLs) was added, every package that renders a
          # page failed with `undefined: web.Asset` — in nix only, since a real
          # checkout has every file. CI's `nix` job is the gate that caught it.
          || (pkgs.lib.hasPrefix "web/" rel && pkgs.lib.hasSuffix ".go" rel
              && !(pkgs.lib.hasInfix "/" (pkgs.lib.removePrefix "web/" rel)))
          || (pkgs.lib.hasPrefix "web/static/" rel)
          || (rel == "go.mod")
          # 🔴 `go.sum` IS NAMED EXPLICITLY. `buildGoModule` with a real
          # `vendorHash` needs the lock file to resolve the module graph, so a
          # filter carrying `go.mod` alone stops the fetch phase dead. Spelled
          # as its own row rather than a `go.*` glob, for the reason the `.go`
          # row below gives: a glob is an allowlist that says something wider
          # than it means.
          || (rel == "go.sum")
          # 🔴 `.js` IS HERE FOR THE SAME REASON `.sql` IS: IT IS `//go:embed`ED.
          # `internal/ui/components.go` embeds `js/*.js`, and `cmd/muster`'s tests
          # import `internal/api`, which imports `internal/ui` — so without this
          # row the CLI's CHECK phase dies with
          #
          #     internal/ui/components.go:2607:12: pattern js/filter-toggle.js: no matching files found
          #
          # — i.e. a filter row omitted here surfaces as a compile failure naming
          # the embed, never naming the filter. That is the good direction and it
          # is still a trap: the message points at the code.
          #
          # ⚠ `.sh` AS A SUFFIX IS STILL NOT CARRIED, BUT ONE `.sh` FILE IS.
          # `internal/agentspec/autosave.go` embeds `autosave.sh`, and since the
          # chief's sessions on more than one runtime, `internal/api` imports
          # `internal/agentspec` (the chief's function-tool prose), so the CLI —
          # which compiles `internal/api` — needs it: without its row below
          # `nix build .#muster-cli` dies with `pattern autosave.sh: no matching
          # files found`. That one file is named exactly, like `internal/focus/dict/`,
          # rather than a `.sh` suffix that would carry any stray script into the store.
          #
          # ⚠ WHEN A NEW EMBEDDED FILE TYPE APPEARS IN A PACKAGE A DERIVATION
          # BUILDS OR TESTS, IT MUST BE ADDED HERE. There is no glob doing it for
          # you, deliberately — see the `go.sum` note. The symptom is the message
          # above.
          || ((pkgs.lib.hasPrefix "cmd/" rel || pkgs.lib.hasPrefix "internal/" rel)
              && (pkgs.lib.hasSuffix ".go" rel || pkgs.lib.hasSuffix ".sql" rel
                  || pkgs.lib.hasSuffix ".js" rel))
          # 🔴 ONE DIRECTORY, NOT A SUFFIX: `internal/focus/terms.go` embeds
          # `dict/words.txt` (the session hint's dictionary), and the CLI compiles
          # `internal/focus`. Without this row `nix build .#muster-cli` dies with
          # `pattern dict/words.txt: no matching files found`. It names the
          # directory rather than allowing `.txt`, which would carry any stray
          # text file under `cmd/` or `internal/` into the store.
          || pkgs.lib.hasPrefix "internal/focus/dict/" rel
          # 🔴 ONE FILE, NOT A SUFFIX: `internal/agentspec/autosave.go` embeds it,
          # and the CLI compiles `internal/agentspec` through `internal/api` (see
          # the `.sh` note above).
          || rel == "internal/agentspec/autosave.sh"
          # 🔴 ONE FILE, NOT A SUFFIX: `cmd/muster/doctor.go` embeds the spoken
          # sample `muster doctor` sends through /transcribe. Without this row
          # `nix build .#muster-cli` dies with `pattern doctor_sample.wav: no
          # matching files found`.
          || rel == "cmd/muster/doctor_sample.wav"
          # 🔴 ONE FILE, NOT A SUFFIX: `internal/pages/render.go` embeds the
          # pages' generated stylesheet (`make css` writes it), and
          # `internal/cmd/host` compiles `internal/pages` through
          # `internal/mirror`. Without this row `nix build .#muster-mirror` dies
          # with `pattern content_theme.css: no matching files found`.
          || rel == "internal/pages/content_theme.css"
          # 🔴 ONE FILE, NOT THE DIRECTORY: `web/kit.go` embeds the UI kit's
          # component stylesheet (docs/ui-kit.md), which `internal/uikit` serves at
          # /ui-kit/v1/kit.css and every binary that compiles `internal/api`
          # links. Without this row `nix build .#muster-cli` dies with
          # `web/kit.go:10:12: pattern css/kit.css: no matching files found`.
          # Its siblings (input.css, tokens.css, page-content.css) are
          # Tailwind's inputs, read by `make css` only, and stay out.
          || rel == "web/css/kit.css"
          # 🔴 `testdata/` IS CARRIED WHOLE, AND IT IS THE ONE ROW HERE THAT IS
          # NOT AN EXTENSION. ONE file under it is read by a test a `checkPhase` here
          # RUNS: `cmd/muster/one_service_test.go` opens
          # `../../internal/api/testdata/routes.golden`, so without this row the
          # CLI derivation fails in `TestEveryWiredRouteIsServedByThisProject` and
          # `TestTheSkewProbeTargetIsObservedAndServed`. Every other `testdata/`
          # directory it carries belongs to a package no derivation here tests.
          # The row stays a directory rather than that one path: `testdata` is a
          # name Go's own tooling defines, so it is the stable thing to name.
          #
          # ⚠ THIS IS THE ONE PLACE THE ALLOWLIST IS WIDER THAN A FILE LIST, so
          # it is the one place the header's hazard applies: a local dump dropped
          # under a `testdata/` directory WOULD be copied into the store. It
          # would also have to be `git add`ed to get there via a flake fetch, and
          # a reviewer sees that.
          || (pkgs.lib.hasInfix "/testdata/" rel
              && (pkgs.lib.hasPrefix "cmd/" rel || pkgs.lib.hasPrefix "internal/" rel));
      };

      # 🔴 THE GO TOOLCHAIN IS PINNED, NOT INHERITED. `pkgs.go` follows nixpkgs
      # and will drift ahead of what `go.mod` declares and what CI's
      # `go-version-file` resolves — so the default would build muster under a
      # compiler nothing in this repo had ever run the tests under, and a lock
      # bump would move it again silently. Move this, `go.mod`'s `go` directive
      # and the CI job's toolchain together or not at all.
      #
      # 🔴 IT IS `buildGo126Module`, NOT `buildGoModule` WITH THE COMPILER IN
      # `nativeBuildInputs`. That spelling is a NO-OP for the pin:
      # `buildGoModule` uses the `go` from its OWN scope, so the build would
      # fetch whatever nixpkgs' default is while the derivation advertised 1.26
      # in its inputs — a pin that reads as one and is not.
      #
      # ⚠ `go_1_26` TRACKS A SERIES, NOT A PATCH RELEASE. This binding holds
      # the MINOR version; the PATCH floor is held by `go.mod`'s `go` directive
      # (`go 1.26.12`), which makes a toolchain older than that refuse to build
      # the module at all. So a `flake.lock` whose `go_1_26` is below the floor
      # fails loudly instead of building an unpatched binary — move the lock
      # forward, never the directive back.
      # `internal/modulegate/gotoolchain_test.go` pins that every Go build site
      # names the `go` directive's minor.
      #
      # 🔴 TEMPORARY: the compiler comes from the `nixpkgs-go` input (see its
      # comment in `inputs`); the builder stays `nixpkgs`' own, with only its
      # `go` swapped. Removal: `goPinned = pkgs: pkgs.go_1_26;`.
      goPinned = pkgs: nixpkgs-go.legacyPackages.${pkgs.stdenv.hostPlatform.system}.go_1_26;
      buildGoPinned = pkgs: pkgs.buildGo126Module.override { go = goPinned pkgs; };

      # 🔴 ONE BINDING, READ BY EVERY GO DERIVATION, BECAUSE THERE IS ONE
      # MODULE. Several literals would be several chances for one to go stale,
      # and a stale vendor hash is a build failure whose message points at the
      # derivation rather than at the `go.mod` change that caused it.
      #
      # To move it: change the dependency, set this to `lib.fakeHash`, run
      # `nix build .#muster-migrate`, and copy the hash nix prints.
      #
      # ⚠ A VENDOR HASH IS NOT A DEPENDENCY GATE AND MUST NOT BE READ AS ONE. It
      # pins the BYTES of whatever the module graph resolves to; it says nothing
      # about which modules are in that graph, and adding one just changes the
      # hash.
      #
      # 🔴 THE PREVIOUS LITERAL HERE WAS NEVER CORRECT AND COULD NOT HAVE BEEN.
      # The module-fetch derivation it is the hash OF failed before it produced
      # anything (`web` was outside `onlyGo` — see the filter above), so nix never
      # reached the comparison and the value was never contradicted. A hash that
      # is never checked is indistinguishable from a right one. It is replaced
      # here with the value nix printed for the first fetch that actually
      # succeeded, and the `nix` CI job added with this change is what will
      # contradict it next time.
      goVendorHash = "sha256-Ya66AJV5ASiPq80wpipw3BoRan4hfk2eGQrva7PnpUg=";

      # goCheckPhase builds a check phase for one of this flake's Go
      # derivations. `testPaths` is the package pattern `go test` is given.
      #
      # 🔴 IT IS SPELLED OUT RATHER THAN LEFT TO THE DEFAULT, BECAUSE THE DEFAULT
      # CHECK PHASE HONOURS `subPackages` AND THAT MAKES IT VACUOUS. The
      # mechanism, which is the part worth understanding rather than copying:
      # `subPackages` exists to narrow what gets INSTALLED, and
      # `buildGoModule`'s default `checkPhase` reuses it to narrow the TEST WALK
      # too. With `subPackages = [ "cmd/muster-migrate" ]` the walk covers
      # exactly one directory — and `cmd/muster-migrate` contains NO test files
      # at all, so the build log reads
      #
      #     Running phase: checkPhase
      #     ?  .../cmd/muster-migrate  [no test files]
      #     Running phase: installPhase
      #
      # — a GREEN check phase that ran ZERO tests. That is a reassuring zero
      # arriving through a build option whose only documented job is something
      # else. (Measured on THIS module, not inherited from the project the style
      # came from: `go test ./cmd/muster-migrate/...` prints exactly that line.)
      #
      # ⚠ AND THE TELL DOES NOT SURVIVE. The `[no test files]` line is what makes
      # it visible. The day `cmd/muster-migrate` gains one test, the same
      # narrowing would run ONE package and print a plausible-looking PASS, with
      # nothing in the log to say the others never ran. The `ok` COUNT below is
      # the instrument that does not depend on that tell.
      #
      # 🔴 `go test` COVERS A NAMED SET, AND THIS IS A NARROWING THAT HAS TO BE
      # JUSTIFIED RATHER THAN INHERITED.
      # `go test ./...` here is NOT the stronger option — it is a RED one, and
      # that was measured rather than supposed. Four packages fail inside the
      # sandbox for reasons that have nothing to do with the code under test:
      #
      #   internal/agentspec   — its autosave tests shell out to `git`, which the
      #                          sandbox has no binary for
      #   internal/modulegate  — reads Dockerfile, .dockerignore and
      #                          tailwind.config.js, i.e. REPOSITORY files that a
      #                          filtered `src` deliberately does not carry
      #   internal/notes       — reads the root-level testdata/ golden vectors
      #   internal/ui          — reads tailwind.config.js and web/css/input.css
      #
      # Every one of those asserts a property of the REPOSITORY, not of the
      # compiled packages, so a derivation whose source is an allowlisted subset
      # structurally cannot run them. Carrying enough of the tree to satisfy them
      # would mean carrying essentially all of it, which is the filter's whole
      # point undone. So the rule here is: a derivation's check phase tests THE
      # PACKAGES IT INSTALLS.
      #
      # 🔴 AND `go vet` IS GIVEN THE SAME `testPaths`, NOT `./...`. A consumer
      # pinning this flake gets the packages it installs vetted; the
      # whole-module vet is the CI `build` job's. So a vet-only defect in a
      # package outside `testPaths` does NOT fail `nix build`.
      #
      # 🔴 WHAT THIS PHASE STRUCTURALLY CANNOT SEE, so nobody reads a green nix
      # build as a green suite:
      #   * the four packages above — covered ONLY by the CI `test` job, which
      #     runs against a real checkout with `git` on PATH
      #   * every Postgres-backed test. The sandbox has no network and no
      #     database and `MUSTER_TEST_REQUIRE_DB` is unset, so they SKIP. That is
      #     deliberate — a build that needed a database would not be a build —
      #     but it means this phase covers the pure-Go half only.
      #   * races. CI runs `-race`; this does not, to keep a package build cheap.
      #   * cmd/muster's deployed health-probe test, which reads the Dockerfile
      #     and deploy/docker-compose.yml; it skips here (NIX_BUILD_TOP set,
      #     file absent) and runs in the CI `test` job.
      goCheckPhase = testPaths: ''
        runHook preCheck

        go vet ${testPaths}

        # 🔴 A COUNT, NOT AN EXIT CODE. `go test` exits 0 when every package it
        # was given has no test files, so the status alone cannot tell "the suite
        # passed" from "there was no suite". This asserts at least one `ok` line,
        # which is the smallest thing that cannot be true of a vacuous run — the
        # same reasoning as the CI job's skip accounting, one level cruder.
        #
        # ⚠ The output is captured and then printed rather than piped, so the
        # build log still shows everything while `go test`'s own exit status
        # stays readable. A `| tee` would hand us tee's status instead.
        if ! go test ${testPaths} > go-test.log 2>&1; then
          cat go-test.log
          echo "checkPhase: go test ${testPaths} FAILED" >&2
          exit 1
        fi
        cat go-test.log
        if ! grep -qE '^ok ' go-test.log; then
          echo "🔴 checkPhase: go test ${testPaths} passed WITHOUT RUNNING A SINGLE" >&2
          echo "   TEST PACKAGE. Every package matched reported [no test files], so this" >&2
          echo "   phase proved nothing. Widen the paths or delete the claim." >&2
          exit 1
        fi
        rm -f go-test.log

        runHook postCheck
      '';

      mkMigrate = pkgs: (buildGoPinned pkgs) {
        pname = "muster-migrate";
        inherit version;
        src = onlyGo pkgs;
        vendorHash = goVendorHash;

        subPackages = [ "cmd/muster-migrate" ];

        # 🔴 THE UNIT TESTS RUN IN THE BUILD, NOT ONLY IN `checks`. A consumer
        # that pins this flake builds the PACKAGE and never runs `nix flake
        # check`, so a broken migration loader would otherwise reach a machine —
        # and `checks` is also where a `--no-link` CI job is easiest to forget.
        doCheck = true;

        # The reasoning behind this narrowing, and everything it cannot see, is
        # at `goCheckPhase` above — stated once, because both derivations here
        # make the same trade and two copies would be two chances to drift.
        #
        # `internal/db` is in scope and `cmd/muster-migrate` alone would not be:
        # the binary is a thin main() over internal/cmd/migrate and the
        # migration loader, which is where every test that matters to it lives.
        # Without `internal/db` this phase would be the vacuous zero the comment
        # above describes.
        checkPhase = goCheckPhase "./cmd/muster-migrate/... ./internal/cmd/migrate/... ./internal/db/...";

        meta = with pkgs.lib; {
          description = "Apply muster's schema migrations to a Postgres database";
          homepage = "https://github.com/ZacxDev/muster";
          license = licenses.mit;
          mainProgram = "muster-migrate";
          platforms = platforms.unix;
        };
      };

      # ---------------------------------------------------------------------
      # THE CLI.
      #
      # 🔴 WHY THIS OUTPUT EXISTS, STATED AS THE FAILURE IT CLOSES RATHER THAN AS
      # A FEATURE. `cmd/muster` shipped in-tree with no build output and nothing
      # that installed it, so every consumer reached for the CLI from the project
      # muster was extracted from instead — a DIFFERENT repository, PRIVATE, with
      # its own release cadence. The two then drifted on the provenance headers:
      # the other client sent one spelling, muster's API read the other, and for
      # six days every task comment was attributed to the generic API caller
      # while the task↔session thread recorded NOTHING. The server now accepts
      # both spellings, but that is the symptom's fix. The cause is that the
      # client lived somewhere its server could not gate it.
      #
      # 🔴 AND THE REASON A PACKAGE HELPS IS THAT THIS REPOSITORY IS PUBLIC. The
      # other client can only be packaged from a LOCAL PATH, because fetching a
      # private source would put a credential in the nix store — and a local-path
      # derivation's `vendorHash` is only correct for whichever checkout the host
      # happens to hold, which broke two machines in OPPOSITE directions on one
      # commit. A public flake output is FETCHABLE and pinnable by revision, so a
      # downstream consumer gets the whole class deleted rather than worked
      # around.
      #
      # 🔴 THE ONE BINARY, `packages.muster` (docs/design/three-components.md,
      # PR 3): `cmd/muster` is the client, `muster host` (the host daemon that
      # was muster-mirror) and `muster server`, so the attribute names the
      # whole program. `muster-cli` and `muster-mirror` stay as ALIASES of this
      # same derivation (`packages`, `apps`), for consumers pinned to those
      # names: building either builds this, once. `$out/bin/muster-mirror` is a
      # symlink to `muster` — a binary invoked as muster-mirror runs `muster
      # host` (cmd/muster/roles.go, argv[0] dispatch), so a unit or a Claude
      # Code hook that runs `muster-mirror` keeps working against this package.
      #
      # ⚠ `cmd/muster/progname.go` MAKES THE BINARY'S OWN NAME NEGOTIABLE, which
      # is what frees this choice. The binary reads `argv[0]` and calls itself
      # whatever it was invoked as — help text, error prefix and version-skew
      # note all follow — precisely so a host can symlink it under a transitional
      # alias and keep command-line-matching hooks armed. So a consumer is not
      # stuck with `muster`: install this and symlink. What that code does NOT do
      # is change behaviour per name — same command tree, same config, same
      # service.
      mkMuster = pkgs: (buildGoPinned pkgs) {
        pname = "muster";
        inherit version;
        src = onlyGo pkgs;
        vendorHash = goVendorHash;

        subPackages = [ "cmd/muster" ];

        # ---------------------------------------------------------------------
        # 🔴 THE LINK-TIME STAMP — THE AUTHORITATIVE "WHY" FOR THE BUILD
        # DECISION LIVES HERE: why there is an `ldflags` at all, why the target
        # is `main.buildRevision`, and why the binding is the same `version`
        # that names the derivation. `tests/cli-version-stamp.sh` is the check
        # and points at this block rather than restating it; previously the same
        # rationale was written out in both files and in the commit that added
        # them, so three copies could drift from one line of `ldflags`. That is
        # now two, and the headline says "the build decision" rather than
        # "nowhere else" because the second copy is deliberate:
        #
        # ⚠ `cmd/muster/client.go`'s `buildRevision` DECLARATION STATES THE SAME
        # PROVENANCE STORY, ON PURPOSE — DO NOT DELETE IT AS A DUPLICATE. It
        # answers a different question at the place a reader asks it: why the
        # VARIABLE exists and why it is separate from `buildVersion`, which is a
        # Go reader's question and not a packaging one. An earlier wording of
        # this headline claimed the rationale lived nowhere else, which was
        # false in exactly the way that invites someone to delete that block and
        # leave a Go declaration whose reason is only in a build file. The
        # shared part is the derivation-name/`readlink -f` anecdote; if the two
        # ever disagree, THIS block is authoritative for the build and
        # client.go's is authoritative for the variable split.
        #
        # WITHOUT THE STAMP THE ARTEFACT COULD NOT NAME ITSELF. `mkCLI` (this package, before it was the one binary) set no
        # `ldflags`, so every nix-built CLI kept the Go default and
        # `muster --version` answered
        #
        #     muster version dev
        #
        # for a binary whose own store path read `muster-cli-4b5d128`. The
        # revision a consumer fetched was recorded in the DERIVATION NAME and
        # nowhere the program could reach it, so "which muster is installed
        # here?" was answerable only by someone who knew to run `readlink -f` on
        # the binary — a provenance question asked during incidents, by people
        # holding the artefact and not the store.
        #
        # 🔴 IT IS THE SAME `version` BINDING THAT NAMES THE DERIVATION, ON
        # PURPOSE AND NOT BY COINCIDENCE. One source means the two can never
        # disagree; a second literal here would be a second chance for one to go
        # stale, and a binary that reports a different revision from the store
        # path it lives in is worse than one that reports nothing, because it
        # answers the provenance question WRONGLY. `installCheckPhase` below
        # asserts the binary's own output against this value.
        #
        # 🔴 THE TARGET IS `main.buildRevision`, NOT `main.buildVersion`, AND
        # THAT DISTINCTION IS THE WHOLE REASON THE SECOND VARIABLE EXISTS. This
        # binding is a GIT REVISION. `buildVersion` is the muster SERVER version
        # the client was built against: it is the value `warnSkew` COMPARES
        # against a live `/health`, and the unlabelled first half of every line
        # `cliVersion()` renders. Stamping a revision there made the skew note
        # and the route-absent 404 render "server 0.2.2 … built against
        # ba6698e" — a comparison that cannot be made, on the one surface where
        # an operator is reasoning about compatibility — and it would make the
        # note fire against every server forever.
        #
        # All three readers — `--version`, the route-absent 404 and the skew
        # note — now render `cliVersion()`, which is the single place the two
        # values meet and LABELS them: `muster version dev (rev ba6698e)`. The
        # revision is on those surfaces on purpose; what the split buys is that
        # it arrives labelled and does not displace the server pin that
        # `cmd/muster/server_pins_test.go` holds to `api.BuildVersion`'s default.
        # `tests/cli-version-stamp.sh` refuses a revision-SHAPED server half.
        #
        # 🔴 THE SYMBOL PATH IS `main`, NOT `github.com/ZacxDev/muster/cmd/muster`.
        # `cmd/muster` IS a main package, so that is where the linker looks for
        # the variable. This matters because `-X` on a path that resolves to
        # nothing is ACCEPTED SILENTLY — no warning, no failure, just an
        # unstamped binary — which is the same observable as having no `ldflags`
        # at all. The `installCheckPhase` assertion is what tells those apart.
        #
        # ⚠ `internal/api.BuildVersion` IS DELIBERATELY NOT STAMPED HERE, AND
        # `main.buildVersion` NEITHER. Since the one binary
        # (docs/design/three-components.md, PR 2) `cmd/muster` does link
        # internal/api, through its server role. But `version` here is a git
        # revision, not a release: stamped as the server's version it would sit
        # on /health beside this CLI's unstamped `dev`, and every client's skew
        # note would compare the two. The supported server is the image, whose
        # `make image` passes VERSION. The HOST role reports this revision, as
        # this flake's muster-mirror does (cmd/muster/roles_full.go,
        # hostRoleVersion: buildVersion `dev`, so buildRevision).
        # ---------------------------------------------------------------------
        ldflags = [ "-X main.buildRevision=${version}" ];

        # Same reasoning as the migrate package: a consumer pinning this flake
        # builds the PACKAGE and never runs `nix flake check`.
        doCheck = true;

        # The client's own suite (`cmd/muster`, including the verb ledger in
        # tree_test.go, and `internal/taskstatus`) and the host role's (what
        # the muster-mirror package checked before the one binary): the
        # untagged tests only — the real-tmux suite (`-tags tmuxit`) runs in
        # CI's ccd-tmux job, and the nix sandbox has no tmux. git is a CHECK
        # input only: the -agent-spawn tests build throwaway repositories
        # (with their own identity and no global config); at run time spawning
        # uses the host's own git, like tmux. tmux itself is the host's own;
        # it is deliberately not a runtime input, because the sessions to
        # mirror live on the host's tmux server.
        nativeCheckInputs = [ pkgs.git ];
        checkPhase = goCheckPhase "./cmd/muster/... ./internal/taskstatus/... ./internal/cmd/host/... ./internal/mirrorhost/...";

        # The muster-mirror name: a symlink, so argv[0] dispatch runs `muster
        # host` (the release's archives and packages ship the same link).
        postInstall = ''
          ln -s muster "$out/bin/muster-mirror"
        '';

        # 🔴 THE VERB LEDGER, RUN AGAINST THE INSTALLED BINARY. This is the ONE
        # check that can see whether this derivation packaged the CLI at all:
        # `subPackages` pointing at the wrong directory, or a wrong
        # `mainProgram`, leaves every Go test green while the artefact a consumer
        # fetches is some other program. tree_test.go walks the cobra tree
        # in-process and is blind to packaging by construction; this walks
        # `$out/bin/muster`.
        #
        # It is in the PACKAGE rather than in a separate `checks` attribute for
        # the same reason `doCheck` is: downstream tooling is being repointed at
        # this binary for the task/agent surface, and the guard has to travel
        # with the thing being consumed.
        #
        # ⚠ IT IS REFERENCED AS A STORE PATH, NOT THROUGH `src`. The script is
        # not in `onlyGo`'s allowlist and does not need to be — `${./…}` copies
        # that one file, which also means editing it rebuilds this derivation.
        # `bash` explicitly, because the file's `/usr/bin/env` shebang does not
        # resolve inside the sandbox.
        #
        # ⚠ `doInstallCheck` DOES NOT RUN WHEN CROSS-COMPILING, so a cross build
        # of this package is NOT covered by it. Native builds are.
        # ⚠ THE TWO SCRIPTS STAY SEPARATE AND MERGING THEM WOULD BREAK CI —
        # stated once, in `tests/cli-version-stamp.sh`'s header, because the
        # person who would merge them is editing that file.
        #
        # 🔴 IT IS ASSERTED ON THE BINARY'S OWN OUTPUT, NOT ON THE DERIVATION
        # NAME. The name is what was already right and already load-bearing (it
        # is how the installed revision was identified before this change, and it
        # still works); reading it here would re-assert nix's own naming and
        # would stay green for a binary with no `ldflags` at all — which is the
        # exact defect. `$out/bin/muster --version` is the only witness to
        # whether the override reached the artefact a consumer runs.
        doInstallCheck = true;
        installCheckPhase = ''
          runHook preInstallCheck
          bash ${./tests/verb-ledger.sh} "$out/bin/muster"
          bash ${./tests/cli-version-stamp.sh} "$out/bin/muster" ${pkgs.lib.escapeShellArg version}
          # The host role, under both its names, reports this revision (as
          # the muster-mirror package did: cmd/muster/roles_full.go,
          # hostRoleVersion).
          for h in "$out/bin/muster host" "$out/bin/muster-mirror"; do
            v="$($h -version)"
            case "$v" in
              "muster-mirror ${version} "*) ;;
              *) echo "$h -version printed '$v', want muster-mirror ${version}" >&2; exit 1 ;;
            esac
          done
          runHook postInstallCheck
        '';

        meta = with pkgs.lib; {
          description = "muster: the client for its JSON API, the host daemon (muster host, also muster-mirror) and the server";
          homepage = "https://github.com/ZacxDev/muster";
          license = licenses.mit;
          mainProgram = "muster";
          platforms = platforms.unix;
        };
      };

      # 🔴 THE IMAGE CARRIES BUSYBOX AND DECLARES `PATH`, AND NEITHER IS
      # DECORATION. `buildLayeredImage` with `contents` set to the binary alone
      # produces an image with NO `PATH` and no `sh` — so `kubectl exec … -- sh`
      # and every `docker run --entrypoint sh` lands on "executable file not
      # found in $PATH" against an image that otherwise starts and works. For a
      # one-shot migration tool that is exactly when you need a shell: the run
      # failed and you want to look at the database.
      #
      # 🔴 CA ROOTS TOO, AND THE FAILURE WITHOUT THEM IS A CONFUSING ONE. A
      # managed Postgres reached over TLS (`sslmode=require`) needs a trust
      # store, and this image ships no `/etc` of its own — so the failure is a
      # certificate-verification error on a DSN that is entirely correct.
      #
      # ⚠ `Cmd` NAMES THE BINARY BY ABSOLUTE STORE PATH. `/bin/muster-migrate`
      # would also resolve, and that is the reason not to use it: the entrypoint
      # would then depend on `contents` placing the package's `bin/` at the image
      # root AND on `PATH`, so a change to either turns a wiring mistake into a
      # container that does not start.
      # 🔴 THE `muster-mirror` ALIAS: the SAME derivation (an attrset update, so
      # drvPath and outPath are `muster`'s and nothing builds twice) with
      # `meta.mainProgram = "muster-mirror"`. Downstream modules run
      # `lib.getExe <the muster-mirror package>` as a systemd ExecStart; with
      # `muster`'s own mainProgram that would start the CLIENT. bin/muster-mirror
      # is the argv[0]-dispatch symlink, so getExe runs `muster host`.
      # `checks.getexe` pins it.
      mkMirrorAlias = pkgs:
        let m = mkMuster pkgs;
        in m // { meta = m.meta // { mainProgram = "muster-mirror"; }; };

      mkMigrateImage = pkgs:
        let migrate = mkMigrate pkgs;
        in
        pkgs.dockerTools.buildLayeredImage {
          name = "muster-migrate";
          tag = version;
          contents = [ migrate pkgs.busybox pkgs.cacert ];

          config = {
            Cmd = [ "${pkgs.lib.getExe migrate}" ];
            Env = [
              "PATH=/bin"
              "SSL_CERT_FILE=${pkgs.cacert}/etc/ssl/certs/ca-bundle.crt"
            ];
            User = "65532:65532";
            WorkingDir = "/";
          };
        };
    in
    {
      packages = forAll (pkgs:
        {
          muster-migrate = mkMigrate pkgs;
          # 🔴 `muster` IS AN ADDITION AND `default` IS UNTOUCHED, WHICH IS A
          # DECISION AND NOT AN OVERSIGHT. See the note on `apps` below: the two
          # `default`s resolve a bare `nix run`/`nix build` of this flake, moving
          # one alone gives one name two binaries, and nothing about shipping the
          # one binary asks for the flake's unnamed entry point to change
          # meaning. Consumers address it by name.
          muster = mkMuster pkgs;
          # Aliases of the one binary, for consumers pinned to the names it had
          # before it was one: the SAME derivation, so nothing builds twice.
          muster-cli = mkMuster pkgs;
          muster-mirror = mkMirrorAlias pkgs;
          default = mkMigrate pkgs;
        }
        // nixpkgs.lib.optionalAttrs
          (builtins.elem pkgs.stdenv.hostPlatform.system linuxSystems)
          {
            migrate-image = mkMigrateImage pkgs;
          });

      # 🔴 `apps.default` AND `packages.default` MOVE TOGETHER OR NOT AT ALL.
      # `nix run github:…/muster` resolves `apps.default` FIRST and only falls
      # back to `packages.default`'s `mainProgram`, so flipping one alone gives
      # ONE name two binaries — which one you get depends on the command you ran.
      apps = forAll (pkgs: {
        default = {
          type = "app";
          program = "${nixpkgs.lib.getExe (mkMigrate pkgs)}";
        };
        muster-migrate = {
          type = "app";
          program = "${nixpkgs.lib.getExe (mkMigrate pkgs)}";
        };
        # `nix run github:ZacxDev/muster#muster -- task ls` (and `#muster-cli`,
        # its alias).
        #
        # ⚠ `getExe` RESOLVES THROUGH `meta.mainProgram` (`muster`), stated
        # explicitly in `mkMuster`, so the aliases' attribute names never
        # become a path.
        muster = {
          type = "app";
          program = "${nixpkgs.lib.getExe (mkMuster pkgs)}";
        };
        muster-cli = {
          type = "app";
          program = "${nixpkgs.lib.getExe (mkMuster pkgs)}";
        };
        # `nix run …#muster-mirror` runs the host role: the alias's getExe is
        # its muster-mirror symlink (argv[0] dispatch).
        muster-mirror = {
          type = "app";
          program = "${nixpkgs.lib.getExe (mkMirrorAlias pkgs)}";
        };
      });

      checks = forAll (pkgs: {
        muster-migrate = mkMigrate pkgs;
        # The same derivation as `packages.muster`, so this costs nothing
        # beyond making it part of `nix flake check` — which is what the `nix` CI
        # job runs. Its `checkPhase` and its verb-ledger `installCheckPhase` are
        # the substance; this attribute is only how they get collected.
        muster = mkMuster pkgs;
        # 🔴 `lib.getExe` OF EACH PACKAGE NAME RUNS WHAT THE NAME PROMISES, read
        # off the BUILT output: muster-mirror's is bin/muster-mirror and answers
        # as the host role (a downstream module's ExecStart); muster's and
        # muster-cli's are bin/muster, the client. A getExe that resolved to the
        # wrong binary fails here, not on a host whose service runs the client.
        # 🔴 READ FROM THE EXPORTED `self.packages`, never the constructors: a
        # check built from mkMirrorAlias would stay green (same drvPath) if the
        # exported attribute were pointed at mkMuster.
        getexe = let
          exe = nixpkgs.lib.getExe;
          exported = self.packages.${pkgs.stdenv.hostPlatform.system};
          mirror = exe exported.muster-mirror;
          cli = exe exported.muster;
          cliAlias = exe exported.muster-cli;
        in pkgs.runCommand "muster-getexe-check" { } ''
          set -eu
          [ "${baseNameOf mirror}" = muster-mirror ] || { echo "getExe muster-mirror is ${mirror}" >&2; exit 1; }
          [ "${baseNameOf cli}" = muster ] || { echo "getExe muster is ${cli}" >&2; exit 1; }
          [ "${baseNameOf cliAlias}" = muster ] || { echo "getExe muster-cli is ${cliAlias}" >&2; exit 1; }
          v="$(${mirror} -version)"
          case "$v" in
            "muster-mirror "*) ;;
            *) echo "${mirror} -version printed '$v', want the host role (muster-mirror …)" >&2; exit 1 ;;
          esac
          for c in ${cli} ${cliAlias}; do
            "$c" --version | grep -q '^muster version' || { echo "$c --version is not the client" >&2; exit 1; }
          done
          touch "$out"
        '';
      });

      devShells = forAll (pkgs: {
        default = pkgs.mkShell {
          packages = [
            # The same toolchain the package and the CI job use — see
            # `buildGoPinned` above for why it is pinned rather than inherited.
            (goPinned pkgs)
            pkgs.git
            pkgs.python3
            # For `make test-db` and the compose file.
            pkgs.docker-client
            # `psql` / `pg_dump`: the schema comparison in CONTRIBUTING.md needs
            # both, and a shell that tells you to run them should carry them.
            pkgs.postgresql_16
          ];
          # 🔴 EVERY GATE, SPELLED OUT VERBATIM, so there is no gap between what
          # the shell says and what CI runs.
          shellHook = ''
            echo "muster dev shell."
            echo
            echo "while you iterate, the tests your change touches (vet, test; red on any skip or on no tests run):"
            echo "    scripts/check-fast -race ./internal/<package> -run '^TestName\$'"
            echo "start the test database (prints the two exports you need):"
            echo "    make test-db"
            echo "the Go suite, with the database REQUIRED rather than skipped:"
            echo "    MUSTER_TEST_REQUIRE_DB=1 go test -race -cover ./..."
            echo "build and vet:"
            echo "    go build ./... && go vet ./..."
            echo "and the leak gate, which must pass before any push —"
            echo "the self-test runs FIRST, and a scanner that cannot go red is testing nothing:"
            echo "    python3 tests/leakscan.py --self-test && python3 tests/leakscan.py"
          '';
        };
      });
    };
}
