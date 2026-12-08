# owners

Not an extension: contracts and scripts for handing an extension's roles to a Safe or a contract before production.
[docs/owners.md](../../docs/owners.md) explains the roles, the traps, and when to use which holder.

> [!WARNING]
> Examples, not audited contracts.
> Review them, and run each step on a fork of the chain first, before they hold a production extension's roles: a mistake can leave a role with no one able to act.

| File | What it does |
|---|---|
| [`script/Handover.s.sol`](contracts/script/Handover.s.sol) | the current owner's half of a handover: proposes the next owner of the extension and its contract, or of a project, and allows a project owner |
| [`script/SafeTx.s.sol`](contracts/script/SafeTx.s.sol) | has a Safe make one call, with approvals on chain: each signer runs `approve`, then anyone runs `exec`; no Safe app or service needed |
| [`src/WalletProjectOwner.sol`](contracts/src/WalletProjectOwner.sol) | a contract that owns a wallet project: creators its owner allows create wallets, pay for their keys and name their signers; a backup manager its owner names copies keys between machines; its owner can pause wallets and delete keys |
| [`script/DeployWalletProjectOwner.s.sol`](contracts/script/DeployWalletProjectOwner.s.sol) | deploys it |

The scripts find FlareTeeManager in Flare's contract registry; `FLARE_TEE_MANAGER` overrides it.

## Tests

The tests run on a fork of Coston2, against its real FlareTeeManager and Safe contracts; `make test` skips them, even when `FCE_FORK_URL` is set.
From the repository's root:

```bash
make test-fork
```

`FCE_FORK_URL` picks another chain.
A fork has no machine in production, so the tests mock what needs one: the fee quotes and FlareTeeManager's `addKey`, `confirmKey`, `enableWallet` and `deleteKey`.
To pause a wallet, they put it in production by setting its status in FlareTeeManager's storage.
Every other call is the real contract's, and an unmocked test shows that `addKey`, `confirmKey`, `enableWallet` and `deleteKey` reach it, refused only for want of a machine.

## Commands

Run them in `examples/owners/contracts`.
`--rpc-url coston2` is an alias in its `foundry.toml`; `--account` names a key in Foundry's keystore, as with `fce`.
Each `forge script` without `--broadcast` only simulates.

FlareTeeManager's address, for the calls a Safe makes:

```bash
cast call 0xaD67FE66660Fb8dFE9d6b1b4240d8650e30F6019 "getContractAddressByName(string)(address)" FlareTeeManager --rpc-url coston2
```

### A Safe

Safe's app creates one where it supports the chain.
Otherwise Safe's v1.4.1 factory does; `cast call` with the same arguments and `--from` your address first shows the address it will get:

```bash
cast send 0x4e1DCf7AD4e460CfD30791CCC4F9c8a4f820ec67 "createProxyWithNonce(address,bytes,uint256)" 0x29fcB43b46531BcA003ddC8FCB67FFE91900C762 "$(cast calldata "setup(address[],uint256,address,bytes,address,address,uint256,address)" "[<signer1>,<signer2>,<signer3>]" 2 0x0000000000000000000000000000000000000000 0x 0x0000000000000000000000000000000000000000 0x0000000000000000000000000000000000000000 0 0x0000000000000000000000000000000000000000)" <salt> --rpc-url coston2 --account <name>
```

This Safe has no fallback handler, which Safe's app expects; the scripts don't need one.

### The extension to a Safe

From the deployer, propose the Safe as the extension's owner and its contract's:

```bash
forge script script/Handover.s.sol:Handover --sig "extension(uint256,address,address)" <extensionId> <contract> <safe> --rpc-url coston2 --account <deployer> --broadcast
```

`Handover.extension` checks that `<contract>` is the extension's instructions sender; `0x0000000000000000000000000000000000000000` in its place proposes in the registry only.
The zero address as `<safe>` cancels both proposals.

Each signer approves the Safe's `confirmOwnership`, until the Safe's threshold; the `0` is the value in wei the Safe sends with the call:

```bash
forge script script/SafeTx.s.sol:SafeTx --sig "approve(address,address,uint256,bytes)" <safe> <flareTeeManager> 0 "$(cast calldata "confirmOwnership(uint256)" <extensionId>)" --rpc-url coston2 --account <signer> --broadcast
```

Then anyone executes it; a signer executing counts as its own approval:

```bash
forge script script/SafeTx.s.sol:SafeTx --sig "exec(address,address,uint256,bytes)" <safe> <flareTeeManager> 0 "$(cast calldata "confirmOwnership(uint256)" <extensionId>)" --rpc-url coston2 --account <name> --broadcast
```

The same two steps, with `<contract>` and `"$(cast calldata "acceptOwnership()")"`, make the Safe the contract's owner.
Execute one Safe transaction before approving the next ([docs/owners.md §3](../../docs/owners.md#3-traps)).

Any later owner call goes the same way, for example a new version: `"$(cast calldata "addTeeVersion(uint256,bytes32,bytes32,bytes32[])" …)"`.
A call that charges a fee, such as `addKey`, `deleteKey`, `directBackup` or `directRestore`, takes the fee in place of the `0`, from the Safe's own balance ([docs/owners.md §5](../../docs/owners.md#5-handing-a-project-to-a-safe)): send the Safe the fee first.
Pass exactly the quoted fee (`calculateFeeByTeeIds`) as the value: FlareTeeManager keeps any excess.

### A project to a Safe

The extension owner allows the Safe as a project owner (through `SafeTx` if a Safe owns the extension, with `addAllowedTeeWalletProjectOwners(uint256,address[])`).
The script lists the Safe even while the extension allows every project owner ([docs/owners.md §5](../../docs/owners.md#5-handing-a-project-to-a-safe)):

```bash
forge script script/Handover.s.sol:Handover --sig "allowProjectOwner(uint256,address)" <extensionId> <safe> --rpc-url coston2 --account <extensionOwner> --broadcast
```

The project's owner proposes it:

```bash
forge script script/Handover.s.sol:Handover --sig "project(bytes32,address)" <projectId> <safe> --rpc-url coston2 --account <projectOwner> --broadcast
```

The Safe accepts through `SafeTx`, with `"$(cast calldata "confirmOwnership(bytes32)" <projectId>)"` on `<flareTeeManager>`.
The zero address as `<safe>` cancels the proposal.

### A WalletProjectOwner

Deploy it; the broadcaster owns it:

```bash
EXTENSION_ID=<extensionId> EXTENSION_CONTRACT=<contract> forge script script/DeployWalletProjectOwner.s.sol:DeployWalletProjectOwner --rpc-url coston2 --account <owner> --broadcast
```

To hand it to a Safe, its owner proposes the Safe, and the Safe accepts through `SafeTx`, with `"$(cast calldata "acceptOwnership()")"` on `<walletProjectOwner>`:

```bash
cast send <walletProjectOwner> "transferOwnership(address)" <safe> --rpc-url coston2 --account <owner>
```

Its ownership can't be renounced ([docs/owners.md §6](../../docs/owners.md#6-a-contract-as-project-owner)).

Allow it as a project owner, as for a Safe above, with `<walletProjectOwner>` in place of `<safe>`.
The extension must also support the `EVM` key type; once, from the extension owner:

```bash
cast send <flareTeeManager> "addSupportedKeyTypes(uint256,bytes32[])" <extensionId> "[$(cast --format-bytes32-string EVM)]" --rpc-url coston2 --account <extensionOwner>
```

Then, from its owner, create the project, allow a creator, and set the admins: each admin's key, `cast wallet public-key --account <admin>`, split into its two 32-byte halves:

```bash
cast send <walletProjectOwner> "createProject()" --rpc-url coston2 --account <owner>
cast send <walletProjectOwner> "setCreator(address,bool)" <creator> true --rpc-url coston2 --account <owner>
cast send <walletProjectOwner> "setAdmins((bytes32,bytes32)[],uint64)" "[(<x1>,<y1>),(<x2>,<y2>)]" 2 --rpc-url coston2 --account <owner>
```

A wallet takes four steps.

1. The creator creates it; the wallet's id is the first topic after the signature of the `WalletCreated` log the contract emits, at `<walletProjectOwner>`:

   ```bash
   cast send <walletProjectOwner> "createWallet()" --rpc-url coston2 --account <creator>
   ```

2. Each admin confirms it:

   ```bash
   cast send <flareTeeManager> "confirmAdmin(bytes32)" <walletId> --rpc-url coston2 --account <admin>
   ```

3. The creator pays for its key on `<teeId>`, a machine of the extension in production; the contract refunds anything above the fee:

   ```bash
   cast call <walletProjectOwner> "quoteAddKey(address)(uint256)" <teeId> --rpc-url coston2
   cast send <walletProjectOwner> "addKey(bytes32,address)" <walletId> <teeId> --value <fee> --rpc-url coston2 --account <creator>
   ```

4. Anyone relays the key's proof to `confirmKey`, which enables the wallet.
   The TEE posts the `KEY_GENERATE` result to its proxy; its data is JSON: `keyExistence`, the ABI-encoded `IWalletKeyManager.KeyExistence`, and `signature`, the TEE's 65 bytes R ‖ S ‖ V with V 0 or 1, which `confirmKey` takes as `Signature(V + 27, R, S)`.

A wallet gets one generated key: of two `addKey` calls, only the key confirmed first counts, and the other's fee is lost ([docs/owners.md §6](../../docs/owners.md#6-a-contract-as-project-owner)).
More machines get the key by restore, through the backup manager below.

The creator then names who may sign with the wallet in the extension's contract:

```bash
cast send <walletProjectOwner> "setSigner(bytes32,address)" <walletId> <signer> --rpc-url coston2 --account <creator>
```

To copy keys to other machines, the owner names a backup manager, which then calls FlareTeeManager's `directBackup`, `directRestore`, `backupRestore` and `cleanUpTeeIds` itself; the zero address removes it:

```bash
cast send <walletProjectOwner> "setBackupManager(address)" <backupManager> --rpc-url coston2 --account <owner>
```

Anyone may confirm a restored key through the contract's `confirmKey`, which relays any proof the TEE signed, as for a generated key.

### An emergency

The owner lists pausers and unpausers, which call FlareTeeManager's `pauseWallets(bytes32[])` and `unpauseWallets(bytes32[])` directly, so a pause needn't wait for a Safe's threshold:

```bash
cast send <walletProjectOwner> "addPausers(address[])" "[<pauser>]" --rpc-url coston2 --account <owner>
cast send <walletProjectOwner> "addUnpausers(address[])" "[<unpauser>]" --rpc-url coston2 --account <owner>
cast send <flareTeeManager> "pauseWallets(bytes32[])" "[<walletId>]" --rpc-url coston2 --account <pauser>
```

`removePausers` and `removeUnpausers` take them off.

A creator the owner stops with `setCreator(<creator>, false)` can no longer add keys to its wallets or name their signers; the owner hands each of its wallets to another allowed creator:

```bash
cast send <walletProjectOwner> "setWalletCreator(bytes32,address)" <walletId> <newCreator> --rpc-url coston2 --account <owner>
```
The owner can also pause and unpause through the contract's `pauseWallets(bytes32[])` and `unpauseWallets(bytes32[])`; only a wallet in production pauses.

To have a machine delete a wallet's key, such as on a machine that is compromised, the owner pays the fee; the contract refunds anything above it:

```bash
cast call <walletProjectOwner> "quoteDeleteKey(address)(uint256)" <teeId> --rpc-url coston2
cast send <walletProjectOwner> "deleteKey(address,bytes32,uint64)" <teeId> <walletId> <keyId> --value <fee> --rpc-url coston2 --account <owner>
```
