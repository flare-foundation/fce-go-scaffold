<div align="center">
  <a href="https://flare.network/" target="blank">
    <img src="https://content.flare.network/Flare-2.svg" width="300" alt="Flare Logo" />
  </a>
  <br />
  <a href="CONTRIBUTING.md">Contributing</a>
  ·
  <a href="SECURITY.md">Security</a>
  ·
  <a href="CHANGELOG.md">Changelog</a>
</div>

# FCC extension scaffold

The starting point for building a Flare Confidential Compute (FCC) extension: an application that runs in a TEE beside fcc-node, reached through its own contract on chain, or through direct actions.
The separate [tooling repo](https://github.com/flare-foundation/fce-tooling) deploys and registers extensions, for development and testing, not for operating one in production: there a Safe or a contract holds the extension's roles, as [docs/owners.md](docs/owners.md) describes.
[docs/production.md](docs/production.md) drafts running a machine in production.

> **Work in progress.**
> The library, the template, five examples, the owners contracts, the shared contract base, the reproducible image and the docs are in place, and the tooling repo deploys and registers extensions on a chain, runs test machines of them, sets up wallets on those or on other machines of the extension, copies wallet keys between them, and sends them instructions and direct actions; restoring a wallet key from the data providers' backup comes later.

## What it gives you

- The [rules](docs/rules.md) an extension follows, each with what enforces it, and the [assumptions](docs/assumptions.md) behind them: who can do what.
- A template to turn into your extension, and examples, most showing more than one concept.
- A Go library for what every extension needs: serving fcc-node, calling its sign port, decoding payloads strictly.
- A base for the extension's entrypoint contract: sending instructions, fees, checking a TEE's signature.
- A reproducible image: fcc-node and the extension under a launcher, the same hash from the same code.
- The [extension contract](docs/extension-contract.md): the wire rules in any language, which `fce conformance` checks.

## Start

Fork the repository, then work in `template/`: [forking](docs/fork.md) says what a fork changes and what it leaves, and the [extension guide](docs/extension-guide.md) guides you from the template to your own extension.
The [glossary](docs/glossary.md) defines the terms the docs use.

## Layout

- `pkg/`: the Go library every extension uses.
  - `pkg/extension` serves the extension's API to fcc-node: a handler per op pair, answering at once or through a background job.
  - `pkg/node` calls fcc-node's sign port, to sign or decrypt with the TEE key, or with a wallet key the TEE holds.
  - `pkg/payload` decodes the extension's own payloads strictly: ABI only in its canonical encoding, JSON without unknown, miscased or repeated names.
  - `pkg/persist` keeps an extension's state beyond the TEE: a log of its operations, encrypted with a key derived from a wallet key, in an outside store.
- `template/`: the minimal extension a fork turns into its own; see its [README](template/README.md).
- `examples/`: small extensions, laid out as the template, most showing more than one concept: [`direct`](examples/direct/README.md) provisions secrets through direct actions: authorized, safe to replay, encrypted to the TEE; runs hidden auctions, with bids encrypted to the TEE through its contract and the winner signed for it; and reports its admin as state, which its contract checks; [`external-api`](examples/external-api/README.md) fetches a price from three APIs over TLS, past fcc-node's 2 s, with partial results, and signs it for its contract to check; [`wallets`](examples/wallets/README.md) signs EVM transactions with a wallet key fcc-node keeps in the TEE, for a signer the wallet's project owner names, numbered by its contract; [`capsule`](examples/capsule/README.md) keeps time capsules that outlive the TEE, in SQLite, logged encrypted to an outside store and read back by the next TEE, and released by its contract once their owners stop checking in; [`attest`](examples/attest/README.md) keeps private attestations the same way, issued through encrypted direct actions, and answers yes or no, signed, for its contract to take once the answer rests on committed state.
  [`owners`](examples/owners/README.md) is no extension: contracts and scripts that hand an extension's roles to a Safe or a contract, as [docs/owners.md](docs/owners.md) explains.
  None of them is production-ready or audited: they show concepts, and each README's warning says what it leaves out.
- `sol/`: the shared Solidity base every extension's entrypoint contract inherits, and `PersistentBase`, its extension for `pkg/persist`, with their tests and the mock FlareTeeManager extensions test against.
- `docs/`: [the docs](docs/README.md): architecture, assumptions, rules, the Go and contract guides, direct actions, testing, owners, a draft on production, forking, the extension contract, and a [glossary](docs/glossary.md).
- `conformance/`: the format of each extension's conformance fixtures, which `fce`, the tooling repo's CLI, checks the extension against.
- `internal/`: test helpers: a fake sign port, and the check that keeps an extension's conformance fixtures current.
- `launcher/`: the language-agnostic PID 1 of the image; its own stdlib-only module.
- `fce-version`: the versions of `fce`, the tooling repo's CLI, this scaffold works with.
- `REPRODUCIBILITY.md`: what the image's hash depends on, and how to verify a registered one.

Forks leave the shared parts untouched: everything above but `template/` and `examples/`, and the `Makefile`, `.golangci.yml`, `renovate.json5` and the agent files.

## Requirements

- Go 1.27.4 or higher
- gcc, for the tests that run with cgo
- Foundry 1.7.1 or higher
- Docker with buildx, for the image: `make image`, `make repro` and `fce image-check`
- `fce`, the CLI of the [tooling repo](https://github.com/flare-foundation/fce-tooling), at a version `fce-version` names (`v0.2` is any v0.2.x), for conformance and the image checks

## Before you install or run anything

- Get the scaffold, `fce`, Go and Foundry only from their official sources: `github.com/flare-foundation`, go.dev and getfoundry.sh.
  Check the URL of any fork you start from.
- Install `fce` at a release tag once there is one; an untagged build warns that it is a development build.
- The repos pin everything they fetch: Go modules in `go.sum`, images by digest, contract dependencies in `soldeer.lock`.
  Review a change to those files like code.
- `fce` and the `make` targets build and run code, and `fce` signs with the keystore you give it: sign with a key that holds only test funds, never one with real funds.
- Report anything suspicious to `security at flare dot network`, as [SECURITY.md](SECURITY.md) says.

## Development

- `make lint`: golangci-lint (pinned in the Makefile), every module's `go.mod` must be tidy, forge fmt and forge lint for `sol/` and every extension's contracts, and `make drift`: each example's `Dockerfile` equals the template's outside its `# per extension:` blocks.
- `make test`: go test, every module, with cgo off, then on with the race detector; then forge test for `sol/` and every extension's contracts.
- `make test-fork`: forge test again, with the fork tests `make test` skips (`examples/owners`), on a fork of Coston2 or `FCE_FORK_URL`.
- `make tidy`: go mod tidy, every module.
- `make image`: build each extension's image as attested, load it as `fce/<dir>`, and print its config digest.
- `make repro`: build each image twice without cache; the config digests must match.

With `fce`, the tooling repo's CLI, at an extension directory:

- `fce conformance ./template`: build the extension and check it from the outside: its fixtures, then the rules every extension follows.
- `fce image-check ./template`: build its image with `make image`, then check it from the outside: Dockerfile, config, hadolint, binaries, a smoke run.
- `fce image ./template`: `make image`, for that extension.
- `fce repro ./template`: `make repro`, for that extension.

`fce` fails on recommendations too; the i-know-what-im-doing mode (`-i-know-what-im-doing`, or a file `fce-i-know-what-im-doing` in the extension's directory) turns them into warnings.

See [CONTRIBUTING.md](CONTRIBUTING.md) before opening a pull request.
