# Architecture

An extension runs in one image inside a TEE: fcc-node and the extension, side by side.
fcc-node holds the TEE's key, talks to the outside, and signs every result; the extension holds the application's logic.
The rules each side follows are in the [extension contract](extension-contract.md); this page shows how the pieces fit.

## The image

```mermaid
flowchart LR
  proxy[fcc-proxy] <-->|"actions, results"| node
  operator[operator] -->|"config, :5500"| node
  subgraph image[the image]
    launcher["launcher, PID 1, root"] -->|starts| node["fcc-node, root"]
    launcher -->|starts| ext["extension, 65532"]
    node -->|"POST /action, GET /state<br/>:8889, loopback"| ext
    ext -->|"sign, decrypt, POST /result<br/>:8888, loopback"| node
  end
```

| Process | Runs as | Why |
|---|---|---|
| the launcher | root, PID 1 | it starts the two others under different users |
| fcc-node | root | Confidential Space's attestation socket is root-only |
| the extension | a non-root user (65532 in the template), no supplementary groups, no capabilities | it never needs the attestation socket or fcc-node's memory |

Both children run with `no_new_privs`, so no program they start gains privileges.
The launcher gives fcc-node its whole environment, and the extension only `EXTENSION_PORT`, `SIGN_PORT`, `LOG_LEVEL`, `CHAIN_ID`, `EXTENSION_ID` and the names its `--env` lists.
When either child exits, the launcher stops the other and exits non-zero; on SIGTERM it stops both and exits 0 once both obey.
Confidential Space then reboots the VM or not, by its restart policy; either way the next fcc-node has a new key and a new TEE identity.

The extension's user can be set at all because Confidential Space starts the container with `CAP_SETUID` and `CAP_SETGID`.
That is checked in its launcher's source, not yet on a production machine.

The same image runs on every Confidential Space machine, AMD SEV and Intel TDX alike: its hash doesn't depend on the hardware, and its binaries are built for any amd64 CPU.
Keep them so: leave `GOAMD64` at its default, and build no C code with `-march=native`.
A `GOAMD64=v4` binary needs AVX-512, which the AMD Milan CPUs of N2D machines lack, so it won't start on them.
Machines with an NVIDIA H100 GPU are Intel TDX too, and attest as `GCP_INTEL_TDX`, but the image carries no GPU libraries.

## Ports

| Port | Listens | Reachable | For |
|---|---|---|---|
| 5500 | fcc-node | from outside | configuring fcc-node |
| `SIGN_PORT`, 8888 | fcc-node | loopback only | the extension's calls: sign or decrypt with the TEE's key or a wallet key it holds, post a result |
| `EXTENSION_PORT`, 8889 | the extension | loopback only | fcc-node's calls: `POST /action`, `GET /state` |

fcc-node reads its settings from the environment at start: the proxy URL, the initial owner, the extension ID, the chain ID and the governance.
The operator sets them through the launch policy, which lists the variables an operator may set.
Whoever reaches port 5500 can set the proxy URL at any time, and each of the others once, if the launch policy left it unset.
Until the proxy URL is set, fcc-node fetches nothing.

## Two ways in

fcc-node pulls actions from fcc-proxy's queues, calls the extension, signs the result, and posts it back to fcc-proxy, where the caller reads it.

```mermaid
sequenceDiagram
  participant caller
  participant chain
  participant proxy as fcc-proxy
  participant node as fcc-node
  participant ext as extension
  alt instruction
    caller->>chain: the extension's contract
    chain->>proxy: the instruction
    node->>proxy: fetch
    note over node: checks the data providers' signatures and threshold
  else direct action
    caller->>proxy: POST /direct
    node->>proxy: fetch
  end
  node->>ext: POST /action
  ext-->>node: the result
  node->>proxy: the signed result
  caller->>proxy: read the result
```

| | Instruction | Direct action |
|---|---|---|
| starts at | the extension's contract, which pays the fee | fcc-proxy's `POST /direct`, if its operator enables it |
| checked by fcc-node | the data providers' signatures and threshold | only that its op type isn't a system one, `F_` |
| who may send it | anyone the contract lets through | anyone holding fcc-proxy's API key, or anyone if the key is optional: the extension authorizes it |
| reaches the extension as | `instruction`, tag `threshold` | `direct`, tag `submit` |

## A result's life

An answer to `POST /action` must arrive within 2 s.
Work that takes longer answers at once with status 2, pending, and posts the rest through the sign port's `POST /result`, which fcc-node signs and forwards.

```mermaid
sequenceDiagram
  participant node as fcc-node
  participant ext as extension
  participant proxy as fcc-proxy
  node->>ext: POST /action
  ext-->>node: status 2, pending
  node->>proxy: pending
  ext->>node: POST /result, status 4 and up: partial
  node->>proxy: partial
  ext->>node: POST /result, status 0 or 1: final
  node->>proxy: final
```

fcc-proxy keeps the highest status for each action, and a final result is never replaced.
A restart in between leaves the action pending forever, so callers time out.
The statuses and what fcc-node signs are in the [extension contract](extension-contract.md#statuses).
