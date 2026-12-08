# Changelog

## [Unreleased]

## [v0.0.3] - 2026-12-08

### Added

- `pkg/persist` keeps an extension's state beyond the TEE: every operation is logged, encrypted with a key derived from a wallet key, to an outside store over https, and the next TEE holding that key reads it back up to the last checkpoint committed on chain.
  A newer activation supersedes a restore, a failed restore leaves the TEE inactive with its state emptied, and a TEE that receives an activation for a newer epoch writes no more in its own; `setWriter` doesn't stop the old writer, only a freeze it answers does.
- `sol/src/PersistentBase.sol`, the entrypoint contract's base for it: the storage wallet, the store's URL, the writer and its epochs, freezing, and committing checkpoints; writes revert while frozen, and the storage key must exist.
- The capsule example: time capsules in SQLite, through `pkg/persist`; a seal's plaintext names the chain and the contract, and anyone may send a lost seal again.
- The attest example: private attestations through `pkg/persist`, issued by direct actions signed for the epoch and naming their issuer, answered for the contract once committed, with the position each answer was read at.
- The SQLite driver `modernc.org/sqlite`, pure Go, which only the capsule and attest examples link: the driver alone changes no other image.
- `docs/owners.md`: who holds an extension's roles, and handing them to a Safe or a contract before production, with what a custom extension-owner contract must support.
- `examples/owners`, contracts only: scripts that hand the extension, its contract and wallet projects to a Safe with on-chain approvals, or cancel a handover with the zero address, the Safe sending a value for calls that charge a fee; and `WalletProjectOwner`, a contract that owns a wallet project for creators its owner allows, with a backup manager its owner names for restores, and pausers, pausing and key deletion for an emergency; a creator its owner stops loses its wallets until `setWalletCreator` hands them to another; its ownership can't be renounced.
- `make test-fork`: the forge tests on a fork of Coston2, or of `FCE_FORK_URL`; `make test` skips the fork tests, even when `FCE_FORK_URL` is set.

### Changed

- The README and every example's README say the examples aren't production-ready or audited; `direct` and `owners` gain the warning the others had.
- `fce-version` names `v0.0.3`: `fce` is tagged v0.0.x, so the `v0.2` of v0.0.2 matched no `fce` release.
- `payload.DecodeJSON` refuses a name that matches a field only in another case, a repeated name, and invalid UTF-8, through `encoding/json/v2`.
- `make lint` runs `make drift` too, so an example's Dockerfile that drifts from the template's fails it.
- Every image's hash changes: `pkg/payload` now uses `encoding/json/v2`.

## [v0.0.2] - 2026-11-27

### Changed

- **Breaking:** tee-node v0.0.30 is replaced by fcc-node v0.1.0, its renamed module, and go-flare-common is bumped to v1.6.1.
  A fork changes its own imports of `github.com/flare-foundation/tee-node/pkg/types` to `github.com/flare-foundation/fcc-node/pkg/types`, and takes the template's Dockerfile lines outside `# per extension:`, which build `/app/fcc-node`.
- **Breaking:** fcc-node's wire format changed: an action's `message` is a JSON object instead of hex, and a result's `data` is base64 instead of hex.
  The Go library follows it; an extension in another language follows the [extension contract](docs/extension-contract.md).
- fcc-node accepts each instruction once, so the operator can no longer deliver one again; it can still deliver one after a newer one.
- A job's partial results end at status 254, so `Progress.Post` errors on the 252nd: fcc-proxy keeps 255 for an instruction the data providers declined, and drops a 255 posted after any result.
- The docs name the proxy fcc-proxy, tee-proxy's new name from v0.1.0.
- `fce-version` names `v0.2`, the `fce` that speaks fcc-node's wire format.
- Every image's hash changes.

## [v0.0.1] - 2026-11-13
