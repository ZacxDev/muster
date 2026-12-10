# AGENTS.md

Guidance for coding agents in this repository ([agents.md](https://agents.md)
convention). An agent's change follows the same rules as anyone's; each link
goes to the file that owns its subject.

## Verifying a change

- **CI is the full check**: `.github/workflows/ci.yml` runs every job on each
  pull request; read the verdict there (`gh pr checks <number>`).
- **Locally, only the tests your change touches, once, at low priority**:
  `nice -n19 ionice -c3 go test -count=1 -race -run '^TestName$' ./internal/<package>/`.
  Count the `--- PASS` lines (`-v`): `[no tests to run]` and `--- SKIP` (a
  store test with no database) also exit 0 and tested nothing
  ([CONTRIBUTING.md](CONTRIBUTING.md#while-you-iterate-the-tests-your-change-touches)).
- Single gates, each also run by CI: `python3 tests/<name>_test.py`,
  `make deadcode`, `make leakscan`. `make help` lists the rest.

## Using muster

- **Install it, with a person**: [INSTALL.md](INSTALL.md). Download a
  release's own copy as a file (its top has the one prompt) and follow it.
- One machine: [docs/quickstart-local.md](docs/quickstart-local.md).
  Kubernetes: [docs/kubernetes.md](docs/kubernetes.md). Optional features:
  [docs/features.md](docs/features.md). Every setting:
  [docs/configuration.md](docs/configuration.md) (the server reads
  environment variables only). Is it working? `muster doctor`
  ([docs/cli.md](docs/cli.md#muster-doctor)).
- A command's own help (`muster --help`, `muster <verb> --help`,
  `muster-mirror -h`) is generated from the code and wins over any document.

## Rules no check enforces

- **This repository is public.** Run `make leakscan` before you push: no
  credentials, private hostnames or addresses, personal names or dates in code,
  commits or pull request text ([CONTRIBUTING.md](CONTRIBUTING.md#the-leak-gate)).
- **Tests must not load the machine**: no `-count` above 1, no repeat loops, no
  whole-package Postgres runs locally
  ([CONTRIBUTING.md](CONTRIBUTING.md#tests-that-do-not-load-the-machine)).
- **Security problems** are reported privately: [SECURITY.md](SECURITY.md).
- Building, testing and the gates: [CONTRIBUTING.md](CONTRIBUTING.md); running
  from source: [docs/development.md](docs/development.md).
