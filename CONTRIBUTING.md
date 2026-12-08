# Contributing

Thank you for considering improving our source code.
All contributions are welcome.

## Issues

_Sensitive security-related issues should be reported as described in [SECURITY.md](SECURITY.md), not in an issue._

To share ideas, considerations, or concerns, open an issue.
Before filing an issue, make sure it has not been raised already.
In the issue, answer the following questions:

- What is the issue?
- Why is it an issue?
- How do you propose to change it?

If your fork needs a change in a [shared part](docs/fork.md#what-is-yours), propose it here instead of editing it in the fork.

### Pull request

Before opening a pull request, open an issue on why the request is needed.

To contribute: fork the repo, make your improvements, commit and open a pull request.
The maintainers will review the request.

The request must:

- Reference the relevant issue,
- Follow [GOAI.md](GOAI.md),
- Put every sentence on its own line in Markdown files,
- Be well documented,
- Be well tested,
- Compile,
- Pass all the tests,
- Pass all the linters,
- Be opened against the `main` branch.

## Setting the environment

Install what [README.md](README.md#requirements) lists.
Its [Development](README.md#development) section lists the `make` targets and the `fce` commands, and [Testing](docs/testing.md#before-a-change-lands) what to run before a pull request.
Run the `make` targets from the root: they cover both Go modules, the root and `launcher/`; [Go tests](docs/testing.md#go-tests) says what a plain `go test ./...` misses, and why every test runs with cgo off and on.
The Makefile pins golangci-lint and runs it with `go run`, so there is nothing to install.
The image targets create a pinned BuildKit builder on first use.

`fce-version` names the `fce` version the scaffold works with, such as `v0.0.3`, and `fce` refuses a scaffold that names another.
Both repos are tagged v0.0.x, where any release may break compatibility, so each scaffold release names the `fce` release it was tested with.
The scaffold's own extensions follow every recommendation: none has an `fce-i-know-what-im-doing` file, and the checks run without `-i-know-what-im-doing`.
The scaffold commits no deployment records, `<extension>/deployments/*.json`: every fork would inherit them, and `fce` would take the scaffold's deployment for the fork's.
Each example's `Dockerfile` equals `template/Dockerfile` outside its `# per extension:` blocks, and `make drift` checks it: a change to the template's goes into every example's.
