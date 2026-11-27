# Changelog

## [Unreleased]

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
