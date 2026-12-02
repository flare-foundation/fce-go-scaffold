// Package persist keeps an extension's state beyond the TEE it runs in.
//
// The state changes only through operations. Each one is applied to the state
// in memory and appended, encrypted, to a log in an outside store the TEE
// reads and writes over https; the write answers a checkpoint the TEE signs,
// which anyone submits to the contract's commit. A new TEE holding the same
// wallet key, activated by the contract from the last committed checkpoint,
// reads the log back, checks every record against it, and replays them.
//
// The log is encrypted with a key per epoch, derived from the wallet key's
// signature over a fixed message: only a TEE holding the wallet key can read
// or extend it, and nothing wrapped needs storing. The contract starts a new
// epoch on every activation.
//
// The store is untrusted: records are addressed by their hash and each names
// the one before, so a committed checkpoint pins the whole log. The store can
// lose or withhold records, never forge, swap or roll one back unnoticed.
// Writes after the last committed checkpoint are lost if the TEE stops before
// a commit, and every restore fails if the store loses a committed record:
// keep copies.
//
// The storage wallet is the log's alone: its signature over the key message is
// the data key, so a wallet that also signs anything else, such as
// transactions or user-chosen bytes, can be made to give the key away. Use it
// otherwise only to decrypt.
//
// Writes and reads take turns: a write holds the log while the store takes the
// record, so a slow store delays every read; a read gives up with its ctx.
//
// An activation that reads the log back answers pending; a newer one
// supersedes it. A restore that fails leaves the TEE inactive, its state
// emptied, until a newer activation. Once an activation for a newer epoch
// arrives, even one refused, the TEE writes no more in its own: the contract
// no longer commits that epoch's checkpoints.
package persist
