---
title: Development
description: Build, test and change Loom, its console, its website and this documentation.
weight: 40
keywords: [contribute, contributing, license, source code]
---
Loom is open source under the [Apache License 2.0](https://github.com/R-zin/Loom/blob/main/LICENSE), and so is what you contribute.

You need Go 1.26 or newer, and `make`. For some of the tests you also need Docker, Node.js 22, `jq`, or Python 3 with the package `requests`.

```sh
git clone https://github.com/R-zin/Loom.git
cd Loom
make
```

This checks the code, runs the tests, and puts the programs into `bin/`.

| Command | What it does |
| --- | --- |
| `make build` | Builds both programs |
| `make test` | Runs the tests in Go, with the race detector |
| `make test-web` | Tests the console, the website and this documentation in a browser |
| `make lint` | Runs [golangci-lint](https://golangci-lint.run) |
| `make fmt` | Formats the code |
| `make up` | Starts the trial setup with Docker: Loom, PostgreSQL, the fake API and Prometheus |
| `make smoke` | Tests that setup from the outside |
| `make down` | Stops it |
| `make env` | Writes the secrets for it to `.env`, unless there is one |
| `make skill` | Packs the [skill for coding agents](../guides/coding-agents.md) again, after a change to it |
| `make docs` | Builds this documentation |
| `make docs-preview` | Shows it at `http://localhost:1313/Loom/`, and follows your changes |

## Where things are

| Folder | What is in it |
| --- | --- |
| `cmd/` | the two programs |
| `internal/` | everything that they consist of. [Architecture](architecture.md#packages) describes each package |
| `test/e2e/` | tests of the whole program |
| `test/web/` | tests in a browser |
| `docs/` | this documentation |
| `website/` | the [website](https://loom-red-beta.vercel.app) |
| `skills/` | the skill for coding agents |
| `deploy/` | the smoke test, and the settings of Prometheus |

## Tests

Most tests are next to the code. Those in `test/e2e/` start the real program and send it requests. Behind it is the fake API, which notes every request that comes although it has told that key to wait. Loom may not cause a single one.

- **With PostgreSQL:** set `LOOM_TEST_POSTGRES_URL` to the address of an empty database. Without it, the tests use SQLite and memory only.
- **In a browser:** before the first `make test-web`, run `npm ci && npx playwright install chromium` in the folder `test/web/`.
- **How fast:** `go test ./test/e2e -run xxx -bench .`

For every pull request, GitHub runs all tests and looks for known vulnerabilities in the libraries.

## Change the code

- **Secrets** are of the type `secret.String`, which prints as `[REDACTED]`. Call `Reveal` only where the plain text is needed.
- **Tables** change only by adding a step to the list in `internal/storage/sql.go`. Never change an old step: databases remember by its number what they already have.
- **An error for callers** needs a code. Once it is out, programs depend on it, so do not rename it.
- **The skill and the documentation** repeat much of what is in the code: codes, fields, defaults, settings, scopes. The tests compare them, and tell you what you have forgotten.

## Change the console

It is in `internal/console/static/`: HTML, CSS and JavaScript, without a framework and without a build step. The files become a part of the program, so run `make build` and start Loom again to see a change.

## Change the website

It is in `website/`, and made in the same way. To see it:

```sh
python3 -m http.server -d website 8000
```

Its animations follow a small model of the pool in `website/js/pool.js`. If the default policy changes, that has to change, too.

## Change this documentation

The pages are Markdown files in `docs/content/`, and [Hugo](https://gohugo.io) turns them into a website. You need not install it, because `make docs-preview` does that.

Links name the file, so that they also work on GitHub:

```markdown
[Set a quota](../guides/keys.md#set-a-quota)
```

A link to a page or a heading that does not exist stops `make docs`.

**The examples are tested.** The kind of a block says how:

| Block | What the tests do |
| --- | --- |
| `bash` | They run it, after the steps of the quickstart. It may not fail |
| `sh` | Nothing. For commands that need more than Loom, such as Docker |
| `json {output=true}` | They compare it with what the block before has printed. IDs and times may differ |
| `text {output=true}` | The same for plain text. `…` stands for anything |
| `json service`, `json key`, `json operation`, `json policy`, `json caller` | They send it to Loom, which has to accept it |
| `json` | They check that it is valid JSON |
| `python`, `js` or `go` with an output | They run it as a whole program |

To run these tests alone:

```sh
go test ./test/e2e -run TestDocs
```

When a change arrives on `main`, GitHub builds the pages and publishes them.
