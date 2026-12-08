# Owners

Who holds an extension's roles, and how to move them before production.
In tests, one EOA holds every role, and `fce` signs with it.
In production, a Safe or a contract should hold the roles that matter: the extension owner, the contract's owner and each wallet project's owner.
[`examples/owners`](../examples/owners/README.md) has the scripts and the contract this page uses, tested on a fork of Coston2.

`fce` is a development tool: it signs only with its keystore account, so once a Safe or a contract holds a role, that holder makes the role's calls itself.

## 1. The roles

| Role | Holds | Moves by | Renounceable |
|---|---|---|---|
| Contract owner | the extension's contract: the project fee, withdrawals, `setExtensionId`, its own owner calls, and on a `PersistentBase` contract `setStorageKey`, `setStoreUrl`, `setWriter` and `freeze` ([contracts.md §4](contracts.md#4-the-owners)) | `transferOwnership`, then `acceptOwnership` from the next owner (OpenZeppelin `Ownable2Step`) | yes, but renouncing a `PersistentBase` contract's ends every future writer handover |
| Extension owner | the extension in the registry: its versions, contracts, governance, key types, allowlists, emergency pausers, bans, operator | `ExtensionManager.proposeNewOwner`, then `confirmOwnership` from the next owner, who must be an allowed extension owner | no |
| Extension operator | only the machine path lists, which direct backups of wallet keys use | `setExtensionOperator`, by the extension owner | — |
| Machine owners | registering machines, each machine they register | the extension owner's allowlist: listed, or everyone; a machine moves by `MachineManager.proposeNewOwner`, then `confirmOwnership` from the next owner, who must be an allowed machine owner | — |
| Wallet project owner | a project and its wallets: creating them, their admins, keys, backups and pausing | `WalletProjectManager.proposeNewOwner`, then `confirmOwnership` from the next owner, who must be an allowed project owner of the extension | no |
| Wallet admins | per wallet: EOA keys in every key's configuration the TEE receives | set by the project owner while the wallet is being created | — |

Who may become an owner:

- **Extension owner:** whoever calls `ExtensionManager.register`, if Flare's governance allows it as an extension owner.
  Coston2 allows every address.
- **Wallet project owner:** whoever calls `createProject`, if the extension owner allows it (`OwnerAllowlist.addAllowedTeeWalletProjectOwners`, or `allowAllTeeWalletProjectOwners`).

## 2. Which holder

| Holder | When | How it acts |
|---|---|---|
| EOA | tests | signs its own transactions; `fce deploy` makes the deployer every owner |
| Safe | production, run by people | its signers approve each call; [§4](#4-handing-the-extension-to-a-safe), [§5](#5-handing-a-project-to-a-safe) |
| Custom contract | production, run by code | its own functions make the calls, under rules it enforces; [§6](#6-a-contract-as-project-owner), [§7](#7-a-custom-extension-owner-contract) |

The roles can differ: a Safe can own the extension while a contract owns a project.

## 3. Traps

- **No getter shows a proposed owner**, of an extension or of a project: watch the `NewOwnerProposed` events, or `cast call` `confirmOwnership` from the next owner to see whether it would pass.
- **Projects can't be listed**, per extension or per owner: keep each project's id, from its `ProjectCreated` event.
- **Allowlists are checked only at create, propose and confirm.**
  Removing an address from one takes nothing it already owns.
- **The two `confirmOwnership` check different lists:** an extension's checks Flare's extension-owner list; a project's checks the extension's own project-owner list.
  So before a project can move, the extension owner must allow its next owner.
- **`proposeNewOwner(…, address(0))` cancels a proposal**, and so does `Handover.extension` or `Handover.project` with the zero address as the next owner.
  Extension ownership can't be renounced; the contract's can.
- **A contract that holds a role must be able to make every call the role needs**, `confirmOwnership` to accept it, and `proposeNewOwner` to hand it on.
  An extension owner that can't call `proposeNewOwner` keeps the extension for good.
- **Wallet admins are EOA keys**, whoever owns the project, and each confirms each wallet from its own address before the wallet's initialization can close.
- **A handover keeps the helpers the old owner named:** a project keeps its backup manager, pausers and unpausers, and an extension its operator.
  The new owner replaces them: `setBackupManager`, `removeWalletProjectPausers` / `Unpausers`, `setExtensionOperator`, the zero address to remove.
- **`setNewTeeGovernanceSafe` copies a Safe's owners and threshold** when called: after the Safe changes, call it again.
- **A Safe approval is bound to the Safe's nonce:** another Safe transaction executed first voids it, and the signers approve again.

## 4. Handing the extension to a Safe

The deployer proposes the Safe as both the extension owner and the contract's owner; the Safe then accepts each.
The commands run in `examples/owners/contracts`, and [its README](../examples/owners/README.md#commands) has them in full.

1. Create the Safe: in Safe's app, where it supports the chain, or with Safe's factory.
   Safe's v1.3.0 and v1.4.1 contracts are at their usual addresses on Coston2.
2. From the deployer, `Handover.extension(extensionId, contract, safe)` proposes the Safe in both places; it checks that `contract` is the extension's instructions sender.
3. Each signer runs `SafeTx.approve` for `confirmOwnership(extensionId)` on FlareTeeManager, until the Safe's threshold; anyone then runs `SafeTx.exec`.
4. The same for `acceptOwnership()` on the extension's contract.

From then on the Safe makes the owner's calls through `SafeTx`, with the call's calldata (`cast calldata`), such as `addTeeVersion` for a new version.
`fce add-version`, `fce governance` and `fce disable-version` no longer work from the deployer, nor `fce wallet` on an extension whose wallets aren't enabled yet.

## 5. Handing a project to a Safe

1. The extension owner allows the Safe as a project owner: `Handover.allowProjectOwner(extensionId, safe)`, or through `SafeTx` if a Safe already owns the extension.
2. From the project's owner, `Handover.project(projectId, safe)`.
3. The Safe accepts: `confirmOwnership(projectId)` on FlareTeeManager, through `SafeTx`.

The Safe then makes the project's calls: creating wallets, setting their admins, adding and confirming keys, and naming a wallet's signer in the wallets example.
`SafeTx` takes the value the Safe sends with a call: `addKey`, `deleteKey` and the restores charge a fee, which the Safe pays from its own balance, so send it the fee first.
`fce wallet`, which signs as the project's owner, no longer works on the project.

`Handover.allowProjectOwner` lists the Safe even while the extension allows every project owner, so a later `disallowAllTeeWalletProjectOwners` doesn't strand the proposal.

## 6. A contract as project owner

A contract can own a project from the start: once the extension owner allows it, it calls `createProject` itself.
It can then apply one policy to every wallet, which no person has to remember.

`examples/owners`' [`WalletProjectOwner`](../examples/owners/contracts/src/WalletProjectOwner.sol) is one such contract:

- Its owner, typically a Safe, allows creators and sets the admins new wallets get.
- A creator creates a wallet; each admin confirms it from its own address; the creator then pays for the key on a machine in production.
- Anyone relays the TEE's signed proof of the key, which FlareTeeManager checks; the contract confirms the key and enables the wallet.
  Only the first key confirmed counts: FlareTeeManager confirms no other new key once the wallet is enabled, so more machines get the key by restore.
- Each wallet's creator names who may sign with it in the extension's contract, which takes only the project owner, so the contract forwards the call.
- Its owner names a backup manager, an EOA or a Safe, which copies keys to other machines itself: `directBackup`, `directRestore`, `backupRestore` and `cleanUpTeeIds` take the project owner or its backup manager.
  So does FlareTeeManager's `confirmKey`, but the contract's `confirmKey` relays any proof from anyone, a restored key's included: the TEE's signature is the only check.
- In an emergency, its owner pauses and unpauses wallets, and has a machine delete a key; it also lists pausers and unpausers, which pause and unpause directly, without waiting for a Safe's threshold.
- A creator its owner stops with `setCreator` can no longer add keys to its wallets or name their signers; `setWalletCreator` hands each wallet to another allowed creator.
- Its owner can hand the project on; it can't renounce the contract's ownership, which would leave the project with no one to hand it on or pause it.

Any project-owner contract needs:

- a way to call `createProject`, or `confirmOwnership` if it takes over a project;
- the wallet calls it uses: `createWallet`, `setAdmins`, `closeWalletInitialization`, `setMultisigThreshold`, `addKey`, `confirmKey`, `enableWallet`, and `setCosigners`, `setBackupManager` and the restores if it uses them;
- an emergency path: `deleteKey`, `pauseWallets` and `unpauseWallets`, and `addWalletProjectPausers` / `Unpausers` for others to pause directly;
- the native token for `addKey`, `deleteKey` and the restores, which charge a fee; the fee isn't refunded if overpaid, so quote it (`OperationFees.calculateFeeByTeeIds`);
- a relay for the key's proof: the TEE posts it to its proxy, and someone off chain passes it on;
- EOA admins;
- `proposeNewOwner`, to hand the project on.

## 7. A custom extension-owner contract

The extension owner decides what code the machines run, so the contract holding it decides that too.
No example contract is in `examples/owners`; this is what one must support, and a shape for it.

It becomes the owner by calling `register` itself, or `confirmOwnership` after the current owner proposes it.
No owner call is payable, so it needs no balance.

The calls it may need, by risk:

| Group | Calls |
|---|---|
| Code trust | `addTeeVersion`, `setExtensionContracts`, `setNewTeeGovernance` / `setNewTeeGovernanceSafe` (governance signs the machine path lists direct backups trust), `addSupportedKeyTypes` |
| Widening access | `addAllowedTeeMachineOwners`, `addAllowedTeeWalletProjectOwners`, `allowAllTeeMachineOwners`, `allowAllTeeWalletProjectOwners`, `setExtensionOperator`, `addExtensionEmergencyPausers` / `Unpausers` |
| Defensive | `disableCodeHashPlatforms` (for good; pauses that version's machines), `ban`, `emergencyPauseExtension`, the `remove…` and `disallowAll…` calls, `removeSupportedKeyTypes` |
| Restoring | `unban`, `emergencyUnpauseExtension` |
| Machine path lists | `createNewMachinePathList`, `addMachinePaths`, `finalizeMachinePathList`; the operator can call these too |
| Handing on | `proposeNewOwner` |

Listed emergency pausers and unpausers can also pause and unpause, so the pause needn't go through the contract.

A shape that fits:

- **A delay per call:** days for a new version, contracts or governance; hours for widening access; none for defensive calls.
  OpenZeppelin's `TimelockController` has one minimum delay for every call, so on its own it can't make a defensive call faster than a code change.
- **Two roles:** a proposer, typically a Safe, queues calls; a guardian, a Safe or a few EOAs, makes defensive calls at once and cancels queued ones.
- **Calls only to FlareTeeManager**, and optionally the extension's own contract, so one owner holds both.
- **Generic calls checked by selector**, with the longest delay for a selector it doesn't know: FlareTeeManager is a diamond Flare's governance can extend, and a contract with one function per call couldn't make a new one.
- **An event for each queued call**, so users see a new version before it applies and can leave.
- **`proposeNewOwner` always reachable**, on the slow path, so the extension can move to a better owner.
