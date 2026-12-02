package persist

import (
	"bytes"
	"context"
	"errors"
	"math/big"
	"net/http"
	"slices"
	"sync/atomic"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/flare-foundation/fce-go-scaffold/pkg/extension"
	"github.com/flare-foundation/fce-go-scaffold/pkg/payload"
	"github.com/flare-foundation/go-flare-common/pkg/tee/instruction"
	"github.com/flare-foundation/go-flare-common/pkg/tee/op"
	"github.com/flare-foundation/go-flare-common/pkg/tee/structs/wallet"
)

// The log's op pair, both instructions from the contract's PersistentBase.
const (
	// OPType names the log's ops.
	OPType op.Type = "PERSIST"
	// OPCommandActivate makes this TEE the writer, from the last committed checkpoint.
	OPCommandActivate op.Command = "ACTIVATE"
	// OPCommandFreeze stops this TEE's writes for good in its epoch.
	OPCommandFreeze op.Command = "FREEZE"
)

// RestoreTimeout bounds reading the log back after an activation.
const RestoreTimeout = 10 * time.Minute

const (
	// restoreMemory caps the records a restore keeps from its walk back; it
	// fetches the others again to replay them.
	restoreMemory = 64 << 20
	// resetTimeout bounds emptying the state after a failed restore.
	resetTimeout = 30 * time.Second
)

// The key type and signing algorithm of the storage wallet's key, right-padded
// as the chain names them.
var (
	keyTypeEVM = tag("EVM")
	algoECDSA  = tag("keccak256-secp256k1-ecdsa")
)

// Refusals; their texts reach the public log.
var (
	errInvalid          = extension.PublicError("invalid payload", nil)
	errNotActive        = extension.PublicError("not active", nil)
	errRestoring        = extension.PublicError("restoring", nil)
	errFrozen           = extension.PublicError("frozen", nil)
	errEpoch            = extension.PublicError("epoch not above the current", nil)
	errNotEpoch         = extension.PublicError("not the current epoch", nil)
	errDeployment       = extension.PublicError("another deployment", nil)
	errNoKey            = extension.PublicError("storage key not on this TEE", nil)
	errNotEVM           = extension.PublicError("not an EVM signing key", nil)
	errNotDeterministic = extension.PublicError("wallet signatures not deterministic", nil)
	errSuperseded       = extension.PublicError("superseded by a newer activation", nil)
	errRestorePanic     = errors.New("panic")
)

// Keys signs with the TEE key and with a wallet key the TEE holds, as
// *node.Client does through the sign port.
type Keys interface {
	SignTEE(ctx context.Context, msg []byte) ([]byte, error)
	KeyInfo(ctx context.Context, walletID common.Hash, keyID uint64) (*wallet.IWalletKeyManagerKeyExistence, error)
	SignWallet(ctx context.Context, walletID common.Hash, keyID uint64, msg []byte) ([]byte, error)
}

// Machine is the extension's state. It applies an operation the same way when
// it is written and when the log is replayed onto a new TEE, so it decides
// from the operation and the state alone: no clock, no randomness, no outside
// call.
type Machine interface {
	// Apply checks op against the state and stages its changes, invisible
	// until the Change commits. A refusal changes nothing.
	Apply(ctx context.Context, op []byte) (Change, error)
	// Reset empties the state, before a replay.
	Reset(ctx context.Context) error
}

// Change is an operation's staged changes.
type Change interface {
	Commit() error
	Rollback() error
}

// Deployment is what ACTIVATE named: the chain, the contract, and the storage
// wallet's key.
type Deployment struct {
	ChainID  *big.Int
	Contract common.Address
	WalletID common.Hash
	KeyID    uint64
}

// Position is the end of the log: the epoch it is written in, the last
// record's number, from 1, and that record's id; Seq 0 and a zero Head for an
// empty log.
type Position struct {
	Epoch uint64
	Seq   uint64
	Head  common.Hash
}

// Checkpoint is a Position the TEE signed, for the contract's commit.
type Checkpoint struct {
	Position
	// Signature is EIP-191 over keccak256(checkpointMessage), V 27 or 28.
	Signature []byte
}

type status int

const (
	inactive  status = iota // never activated, or a restore failed
	restoring               // reading the log back
	live                    // the writer
	frozen                  // the writer, frozen until a newer epoch, or the contract moved past its epoch
)

var (
	// activateArgs is ACTIVATE's payload, as PersistentBase.setWriter builds it:
	// abi.encode(chainId, contract, epoch, seq, head, walletId, keyId, storeUrl).
	activateArgs = abi.Arguments{
		{Name: "chainID", Type: abiType("uint256")},
		{Name: "contract", Type: abiType("address")},
		{Name: "epoch", Type: abiType("uint64")},
		{Name: "seq", Type: abiType("uint64")},
		{Name: "head", Type: abiType("bytes32")},
		{Name: "walletID", Type: abiType("bytes32")},
		{Name: "keyID", Type: abiType("uint64")},
		{Name: "storeURL", Type: abiType("string")},
	}
	// freezeArgs is FREEZE's payload: abi.encode(epoch).
	freezeArgs = abi.Arguments{{Name: "epoch", Type: abiType("uint64")}}
	// positionArgs is ACTIVATE's answer: abi.encode(epoch, seq, head).
	positionArgs = abi.Arguments{
		{Name: "epoch", Type: abiType("uint64")},
		{Name: "seq", Type: abiType("uint64")},
		{Name: "head", Type: abiType("bytes32")},
	}
	// checkpointArgs is FREEZE's answer, what the contract's commit takes:
	// abi.encode(epoch, seq, head, signature).
	checkpointArgs = append(slices.Clone(positionArgs), abi.Argument{Name: "signature", Type: abiType("bytes")})
	// writeArgs is a write's answer: abi.encode(answer, epoch, seq, head, signature).
	writeArgs = append(abi.Arguments{{Name: "answer", Type: abiType("bytes")}}, checkpointArgs...)
)

// Log is the extension's log. It is safe for concurrent use, and serializes
// every write and read.
type Log struct {
	keys   Keys
	m      Machine
	client *http.Client

	sem    chan struct{} // one slot: held to read or change what follows
	status status
	dep    Deployment
	store  Store
	pos    Position
	keyOf  map[uint64][]byte // data keys, by epoch
	gen    uint64            // accepted activations that read the log back
	cancel context.CancelFunc
	job    chan struct{} // closed once the running restore is done; nil if none runs

	view atomic.Pointer[Deployment] // dep unless inactive, read without sem
	seen atomic.Uint64              // the newest epoch an ACTIVATE named
	keep int                        // restoreMemory; lowered by tests
}

// Option configures a Log.
type Option func(*Log)

// WithTransport sets the store's transport; http.DefaultTransport by default.
func WithTransport(rt http.RoundTripper) Option {
	return func(l *Log) { l.client = newClient(rt) }
}

// New returns a Log of m's operations, inactive until the contract's ACTIVATE.
func New(keys Keys, m Machine, opts ...Option) *Log {
	l := &Log{keys: keys, m: m, client: newClient(http.DefaultTransport), sem: make(chan struct{}, 1), keyOf: map[uint64][]byte{}, keep: restoreMemory}
	for _, o := range opts {
		o(l)
	}
	return l
}

// Register registers ACTIVATE and FREEZE on s. An activation that reads the
// log back answers pending, so s needs extension.WithSignPort.
func (l *Log) Register(s *extension.Server) {
	s.RegisterInstructionHandler(OPType, OPCommandActivate, l.activate)
	s.RegisterInstructionHandler(OPType, OPCommandFreeze, l.freeze)
}

// lock takes the Log, unless ctx ends first.
func (l *Log) lock(ctx context.Context) error {
	select {
	case l.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return extension.PublicError("busy", ctx.Err())
	}
}

func (l *Log) unlock() { <-l.sem }

// setStatus sets the status, and what Deployment returns. l.sem must be held.
func (l *Log) setStatus(s status) {
	l.status = s
	if s == inactive {
		l.view.Store(nil)
		return
	}
	dep := l.dep
	l.view.Store(&dep)
}

// Write applies op and appends it to the log: the store holds it before the
// state changes. It answers the new position, signed. Refused by the Machine,
// or failing, it changes nothing.
func (l *Log) Write(ctx context.Context, op []byte) (Checkpoint, error) {
	if err := l.lock(ctx); err != nil {
		return Checkpoint{}, err
	}
	defer l.unlock()
	if l.status == live && l.seen.Load() > l.pos.Epoch {
		// the contract is past this epoch: its checkpoints can't commit
		l.setStatus(frozen)
	}
	switch l.status {
	case live:
	case frozen:
		return Checkpoint{}, errFrozen
	case restoring:
		return Checkpoint{}, errRestoring
	default:
		return Checkpoint{}, errNotActive
	}

	ch, err := l.m.Apply(ctx, op)
	if err != nil {
		return Checkpoint{}, err
	}
	cp, err := l.append(ctx, op)
	if err != nil {
		ch.Rollback() //nolint:errcheck,gosec // the write already failed; nothing was committed
		return Checkpoint{}, err
	}
	if err := ch.Commit(); err != nil {
		// stored but not applied: the position stays, and the next write takes the same number
		return Checkpoint{}, extension.PublicError("applying the operation", err)
	}
	l.pos = cp.Position
	return cp, nil
}

// append stores op as the next record and signs the position it ends at.
// l.sem must be held.
func (l *Log) append(ctx context.Context, op []byte) (Checkpoint, error) {
	key, err := l.key(ctx, l.pos.Epoch)
	if err != nil {
		return Checkpoint{}, extension.PublicError("deriving the data key", err)
	}
	seq := l.pos.Seq + 1
	blob, err := seal(key, l.dep, l.pos.Epoch, seq, l.pos.Head, op)
	if err != nil {
		return Checkpoint{}, extension.PublicError("sealing the record", err)
	}
	if len(blob) > MaxRecord {
		return Checkpoint{}, extension.PublicError("operation too large", nil)
	}
	id := crypto.Keccak256Hash(blob)
	if err := l.store.Put(ctx, id, blob); err != nil {
		return Checkpoint{}, extension.PublicError("store unavailable", err)
	}
	return l.sign(ctx, Position{Epoch: l.pos.Epoch, Seq: seq, Head: id})
}

// Read runs f with the log's position while no write runs, once the TEE is
// the writer, frozen or not.
func (l *Log) Read(ctx context.Context, f func(Position) error) error {
	if err := l.lock(ctx); err != nil {
		return err
	}
	defer l.unlock()
	switch l.status {
	case live, frozen:
		return f(l.pos)
	case restoring:
		return errRestoring
	default:
		return errNotActive
	}
}

// Deployment returns what the last ACTIVATE named; an error before one, or
// after a failed restore. It doesn't wait for a write.
func (l *Log) Deployment() (Deployment, error) {
	dep := l.view.Load()
	if dep == nil {
		return Deployment{}, errNotActive
	}
	return *dep, nil
}

// Pack encodes a write's answer for its result: abi.encode(answer, epoch, seq,
// head, signature), what the contract's commit takes after answer.
func (cp Checkpoint) Pack(answer []byte) ([]byte, error) {
	return writeArgs.Pack(answer, cp.Epoch, cp.Seq, cp.Head, cp.Signature)
}

// Sign signs msg with the TEE key for a contract to check: EIP-191 over
// keccak256(msg), V 27 or 28. Build msg yourself, opening with a tag of your
// own, never from bytes a user chose.
func (l *Log) Sign(ctx context.Context, msg []byte) ([]byte, error) {
	sig, err := l.keys.SignTEE(ctx, msg)
	if err != nil {
		return nil, err
	}
	sig[crypto.RecoveryIDOffset] += 27 // the sign port gives V 0 or 1; ecrecover wants 27 or 28
	return sig, nil
}

func (l *Log) sign(ctx context.Context, pos Position) (Checkpoint, error) {
	msg, err := checkpointMessage(l.dep, pos)
	if err != nil {
		return Checkpoint{}, extension.PublicError("encoding the checkpoint", err)
	}
	sig, err := l.Sign(ctx, msg)
	if err != nil {
		return Checkpoint{}, extension.PublicError("signing the checkpoint", err)
	}
	return Checkpoint{Position: pos, Signature: sig}, nil
}

// key returns epoch's data key. l.sem must be held.
func (l *Log) key(ctx context.Context, epoch uint64) ([]byte, error) {
	if k, ok := l.keyOf[epoch]; ok {
		return k, nil
	}
	k, err := dataKey(ctx, l.keys, l.dep, epoch)
	if err != nil {
		return nil, err
	}
	l.keyOf[epoch] = k
	return k, nil
}

// activation is ACTIVATE's payload, decoded.
type activation struct {
	ChainID  *big.Int
	Contract common.Address
	Epoch    uint64
	Seq      uint64
	Head     common.Hash
	WalletID common.Hash
	KeyID    uint64
	StoreURL string
}

// activate makes this TEE the writer of a new epoch, from the checkpoint the
// contract last committed. If its own log ends there, it keeps its state;
// otherwise it reads the log back from the store and replays it, answering
// pending until done; a newer activation supersedes that. Only the contract's
// owner gets here, through setWriter. It answers abi.encode(epoch, seq, head).
func (l *Log) activate(ctx context.Context, i *instruction.DataFixed) ([]byte, extension.Run, error) {
	var p activation
	if err := payload.DecodeABI(activateArgs, i.OriginalMessage, &p); err != nil {
		return nil, nil, extension.PublicError("invalid payload", err)
	}
	if p.Epoch == 0 || (p.Seq == 0) != (p.Head == common.Hash{}) {
		return nil, nil, errInvalid
	}
	// even refused, the contract is at p.Epoch: Write stops writing below it
	l.see(p.Epoch)
	store, err := newHTTPStore(p.StoreURL, l.client)
	if err != nil {
		return nil, nil, extension.PublicError("invalid store URL", err)
	}
	dep := Deployment{ChainID: p.ChainID, Contract: p.Contract, WalletID: p.WalletID, KeyID: p.KeyID}
	target := Position{Epoch: p.Epoch, Seq: p.Seq, Head: p.Head}
	answer, err := positionArgs.Pack(target.Epoch, target.Seq, target.Head)
	if err != nil {
		return nil, nil, extension.PublicError("encoding the answer", err)
	}

	if err := l.lock(ctx); err != nil {
		return nil, nil, err
	}
	defer l.unlock()
	switch {
	case p.Epoch <= l.pos.Epoch:
		return nil, nil, errEpoch
	case l.status != inactive && !sameDeployment(l.dep, dep):
		return nil, nil, errDeployment
	}
	// the sign port is on loopback, and only the owner gets here: l.sem stays held
	key, err := checkKey(ctx, l.keys, dep, p.Epoch)
	if err != nil {
		return nil, nil, err
	}

	if (l.status == live || l.status == frozen) && l.pos.Seq == target.Seq && l.pos.Head == target.Head {
		// this TEE wrote up to the committed checkpoint: nothing to read back
		l.keyOf[target.Epoch] = key
		l.store, l.pos = store, target
		l.setStatus(live)
		return answer, nil, nil
	}
	if l.status != restoring && target.Seq == 0 {
		if err := l.m.Reset(ctx); err != nil {
			l.setStatus(inactive)
			return nil, nil, extension.PublicError("resetting the state", err)
		}
		l.dep, l.store, l.keyOf, l.pos = dep, store, map[uint64][]byte{target.Epoch: key}, target
		l.setStatus(live)
		return answer, nil, nil
	}

	// a restore still running stops, and this one waits for it
	if l.cancel != nil {
		l.cancel()
	}
	j := restoreJob{gen: l.gen + 1, prev: l.job, store: store, dep: dep, key: key, target: target}
	l.gen, l.cancel, l.job = j.gen, nil, nil
	l.dep, l.store, l.keyOf, l.pos = dep, store, map[uint64][]byte{target.Epoch: key}, Position{Epoch: target.Epoch}
	l.setStatus(restoring)
	return answer, func(ctx context.Context, _ *extension.Progress) ([]byte, error) {
		if err := l.restore(ctx, j); err != nil {
			return nil, err
		}
		return answer, nil
	}, nil
}

// see records that the contract reached epoch.
func (l *Log) see(epoch uint64) {
	for {
		old := l.seen.Load()
		if epoch <= old || l.seen.CompareAndSwap(old, epoch) {
			return
		}
	}
}

// checkKey checks the TEE holds dep's wallet key, an EVM signing key that
// signs deterministically, and returns epoch's data key.
func checkKey(ctx context.Context, keys Keys, dep Deployment, epoch uint64) ([]byte, error) {
	info, err := keys.KeyInfo(ctx, dep.WalletID, dep.KeyID)
	if err != nil {
		return nil, extension.PublicError(errNoKey.Error(), err)
	}
	if info.KeyType != keyTypeEVM || info.SigningAlgo != algoECDSA {
		return nil, errNotEVM
	}
	k1, err := dataKey(ctx, keys, dep, epoch)
	if err != nil {
		return nil, extension.PublicError("deriving the data key", err)
	}
	k2, err := dataKey(ctx, keys, dep, epoch)
	if err != nil {
		return nil, extension.PublicError("deriving the data key", err)
	}
	if !bytes.Equal(k1, k2) {
		return nil, errNotDeterministic
	}
	return k1, nil
}

// restoreJob is an activation's restore.
type restoreJob struct {
	gen    uint64
	prev   chan struct{} // the restore it superseded, if it runs
	store  Store
	dep    Deployment
	key    []byte // target.Epoch's data key
	target Position
}

// restore empties the state, reads the log back to j.target and replays it. It
// fails closed: on any error the state is emptied and the TEE waits for a
// newer activation.
func (l *Log) restore(ctx context.Context, j restoreJob) error {
	ctx, cancel := context.WithTimeout(ctx, RestoreTimeout)
	defer cancel()
	if err := l.lock(ctx); err != nil {
		return err
	}
	if l.gen != j.gen {
		l.unlock()
		return errSuperseded
	}
	done := make(chan struct{})
	defer close(done)
	l.cancel, l.job = cancel, done
	l.unlock()

	if j.prev != nil {
		select {
		case <-j.prev:
		case <-ctx.Done():
			// the superseded restore may still touch the state: leave it
			return l.settle(j, ctx.Err(), false)
		}
	}
	// only this job touches the store and the machine while restoring
	return l.settle(j, l.replayLog(ctx, j), true)
}

// replayLog empties the state and replays the log onto it.
func (l *Log) replayLog(ctx context.Context, j restoreJob) (err error) {
	defer func() {
		if recover() != nil {
			// the panic value isn't kept: it may carry secrets
			err = errRestorePanic
		}
	}()
	if err := l.m.Reset(ctx); err != nil {
		return err
	}
	ids, kept, err := walk(ctx, j.store, j.target, l.keep)
	if err != nil {
		return err
	}
	keys := map[uint64][]byte{j.target.Epoch: j.key}
	for i, id := range ids {
		blob := kept[id]
		if blob == nil {
			if blob, err = j.store.Get(ctx, id); err != nil {
				return err
			}
			if crypto.Keccak256Hash(blob) != id {
				return errRecord
			}
		}
		delete(kept, id)
		r, err := decodeRecord(blob)
		if err != nil {
			return err
		}
		if r.Seq != uint64(i)+1 {
			return errRecord
		}
		key, ok := keys[r.Epoch]
		if !ok {
			if key, err = dataKey(ctx, l.keys, j.dep, r.Epoch); err != nil {
				return err
			}
			keys[r.Epoch] = key
		}
		op, err := open(key, j.dep, r)
		if err != nil {
			return err
		}
		ch, err := l.m.Apply(ctx, op)
		if err != nil {
			return err
		}
		if err := ch.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// settle ends j's restore: live at its target, or, on err, inactive with the
// state emptied if reset. A superseded restore changes nothing.
func (l *Log) settle(j restoreJob, err error, reset bool) error {
	l.sem <- struct{}{} // never gives up: the status must settle
	defer l.unlock()
	if l.gen != j.gen {
		return errSuperseded
	}
	l.cancel, l.job = nil, nil
	if err != nil {
		if reset {
			ctx, cancel := context.WithTimeout(context.Background(), resetTimeout)
			l.m.Reset(ctx) //nolint:errcheck,gosec // best effort: the TEE stays inactive either way
			cancel()
		}
		l.setStatus(inactive)
		return extension.PublicError("restore failed", err)
	}
	l.pos = j.target
	l.setStatus(live)
	return nil
}

// walk walks the log back from target's head to its first record, checking
// each links to the one before. It returns the ids first to last, and the
// newest records up to keep bytes, by id.
func walk(ctx context.Context, s Store, target Position, keep int) ([]common.Hash, map[common.Hash][]byte, error) {
	ids := make([]common.Hash, target.Seq)
	kept := map[common.Hash][]byte{}
	size := 0
	id, epoch := target.Head, target.Epoch
	for seq := target.Seq; seq > 0; seq-- {
		blob, err := s.Get(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		r, err := decodeRecord(blob)
		if err != nil {
			return nil, nil, err
		}
		// epochs only grow along the log, and the target's is newer than any record
		if r.Seq != seq || r.Epoch >= target.Epoch || r.Epoch > epoch {
			return nil, nil, errRecord
		}
		ids[seq-1] = id
		if size += len(blob); size <= keep {
			kept[id] = blob
		}
		id, epoch = r.Prev, r.Epoch
	}
	if id != (common.Hash{}) {
		return nil, nil, errRecord
	}
	return ids, kept, nil
}

// freeze stops writes for good in the current epoch, for a handover: it
// answers the final checkpoint, signed, abi.encode(epoch, seq, head,
// signature), the same every time. Reads go on. Only the contract's owner gets
// here, through freeze.
func (l *Log) freeze(ctx context.Context, i *instruction.DataFixed) ([]byte, extension.Run, error) {
	var epoch uint64
	if err := payload.DecodeABI(freezeArgs, i.OriginalMessage, &epoch); err != nil {
		return nil, nil, extension.PublicError("invalid payload", err)
	}

	if err := l.lock(ctx); err != nil {
		return nil, nil, err
	}
	defer l.unlock()
	switch {
	case l.status == restoring:
		return nil, nil, errRestoring
	case l.status != live && l.status != frozen:
		return nil, nil, errNotActive
	case epoch != l.pos.Epoch:
		return nil, nil, errNotEpoch
	}
	cp, err := l.sign(ctx, l.pos)
	if err != nil {
		return nil, nil, err
	}
	out, err := checkpointArgs.Pack(cp.Epoch, cp.Seq, cp.Head, cp.Signature)
	if err != nil {
		return nil, nil, extension.PublicError("encoding the answer", err)
	}
	l.setStatus(frozen)
	return out, nil, nil
}

func sameDeployment(a, b Deployment) bool {
	return a.ChainID.Cmp(b.ChainID) == 0 && a.Contract == b.Contract && a.WalletID == b.WalletID && a.KeyID == b.KeyID
}
