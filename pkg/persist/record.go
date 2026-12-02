package persist

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/flare-foundation/fce-go-scaffold/pkg/payload"
)

// Tags open every message the package hashes or signs, so none means anything
// else: a wallet signature, a record's authenticated data, a checkpoint.
var (
	keyTag        = tag("FCE_PERSIST_KEY_V1")
	recordTag     = tag("FCE_PERSIST_RECORD_V1")
	checkpointTag = tag("FCE_PERSIST_CHECKPOINT_V1")
)

const nonceSize = 12 // AES-GCM's standard nonce, random per record

var (
	// keyArgs is what the wallet key signs to derive an epoch's data key:
	// abi.encode(keyTag, chainId, contract, walletId, keyId, epoch).
	keyArgs = abi.Arguments{
		{Name: "tag", Type: abiType("bytes32")},
		{Name: "chainId", Type: abiType("uint256")},
		{Name: "contract", Type: abiType("address")},
		{Name: "walletId", Type: abiType("bytes32")},
		{Name: "keyId", Type: abiType("uint64")},
		{Name: "epoch", Type: abiType("uint64")},
	}
	// recordArgs is a stored record: abi.encode(epoch, seq, prev, nonce, ciphertext).
	recordArgs = abi.Arguments{
		{Name: "epoch", Type: abiType("uint64")},
		{Name: "seq", Type: abiType("uint64")},
		{Name: "prev", Type: abiType("bytes32")},
		{Name: "nonce", Type: abiType("bytes")},
		{Name: "ciphertext", Type: abiType("bytes")},
	}
	// adArgs is a record's authenticated data: abi.encode(recordTag, chainId, contract, epoch, seq, prev).
	adArgs = abi.Arguments{
		{Name: "tag", Type: abiType("bytes32")},
		{Name: "chainId", Type: abiType("uint256")},
		{Name: "contract", Type: abiType("address")},
		{Name: "epoch", Type: abiType("uint64")},
		{Name: "seq", Type: abiType("uint64")},
		{Name: "prev", Type: abiType("bytes32")},
	}
	// checkpointMsgArgs is what the TEE signs for a checkpoint, the contract's checkpointDigest preimage:
	// abi.encode(checkpointTag, chainId, contract, epoch, seq, head).
	checkpointMsgArgs = abi.Arguments{
		{Name: "tag", Type: abiType("bytes32")},
		{Name: "chainId", Type: abiType("uint256")},
		{Name: "contract", Type: abiType("address")},
		{Name: "epoch", Type: abiType("uint64")},
		{Name: "seq", Type: abiType("uint64")},
		{Name: "head", Type: abiType("bytes32")},
	}
)

var errRecord = errors.New("record malformed")

// record is a stored record, decoded.
type record struct {
	Epoch      uint64
	Seq        uint64
	Prev       common.Hash
	Nonce      []byte
	Ciphertext []byte
}

// dataKey derives an epoch's data key: keccak256 of the wallet key's signature
// over keyArgs. The signature never leaves the TEE, so only a TEE holding the
// wallet key gets the key. It relies on the wallet key signing
// deterministically, as fcc-node's ECDSA does (RFC 6979).
func dataKey(ctx context.Context, keys Keys, dep Deployment, epoch uint64) ([]byte, error) {
	msg, err := keyArgs.Pack(keyTag, chainID(dep), dep.Contract, dep.WalletID, dep.KeyID, epoch)
	if err != nil {
		return nil, err
	}
	sig, err := keys.SignWallet(ctx, dep.WalletID, dep.KeyID, msg)
	if err != nil {
		return nil, err
	}
	if len(sig) != crypto.SignatureLength {
		return nil, fmt.Errorf("wallet signature of %d bytes", len(sig))
	}
	return crypto.Keccak256(sig), nil
}

// seal encrypts op as record seq of epoch, after prev, and encodes it for the store.
func seal(key []byte, dep Deployment, epoch, seq uint64, prev common.Hash, op []byte) ([]byte, error) {
	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	ad, err := adArgs.Pack(recordTag, chainID(dep), dep.Contract, epoch, seq, prev)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return recordArgs.Pack(epoch, seq, prev, nonce, aead.Seal(nil, nonce, op, ad))
}

// decodeRecord decodes a stored record, strictly.
func decodeRecord(blob []byte) (record, error) {
	var r record
	if err := payload.DecodeABI(recordArgs, blob, &r); err != nil || len(r.Nonce) != nonceSize || r.Seq == 0 {
		return record{}, errRecord
	}
	return r, nil
}

// open decrypts r, checking it is the record its header says, for dep.
func open(key []byte, dep Deployment, r record) ([]byte, error) {
	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	ad, err := adArgs.Pack(recordTag, chainID(dep), dep.Contract, r.Epoch, r.Seq, r.Prev)
	if err != nil {
		return nil, err
	}
	return aead.Open(nil, r.Nonce, r.Ciphertext, ad)
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// checkpointMessage is what the TEE signs for pos.
func checkpointMessage(dep Deployment, pos Position) ([]byte, error) {
	return checkpointMsgArgs.Pack(checkpointTag, chainID(dep), dep.Contract, pos.Epoch, pos.Seq, pos.Head)
}

func chainID(dep Deployment) *big.Int {
	if dep.ChainID == nil {
		return new(big.Int)
	}
	return dep.ChainID
}

func tag(s string) (h common.Hash) {
	copy(h[:], s)
	return h
}

func abiType(t string) abi.Type {
	typ, err := abi.NewType(t, "", nil)
	if err != nil {
		panic(err)
	}
	return typ
}
