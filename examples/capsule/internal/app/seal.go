package app

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/flare-foundation/fce-go-scaffold/pkg/extension"
	"github.com/flare-foundation/fce-go-scaffold/pkg/payload"
	"github.com/flare-foundation/go-flare-common/pkg/tee/instruction"
)

// sealTag opens every seal's plaintext, so no other ciphertext to the storage
// wallet's key counts as a seal.
const sealTag = "CAPSULE_SEAL_V1"

const (
	// MaxMessage caps a capsule's message, in bytes.
	MaxMessage = 1024
	// maxCiphertext is the contract's MAX_CIPHERTEXT: a plaintext of up to 4 KiB, encrypted.
	maxCiphertext = 4096 + eciesOverhead
	// eciesOverhead is an ephemeral public key (65 bytes), an IV (16) and a MAC (32).
	eciesOverhead = 65 + 16 + 32
	// writeTimeout bounds a seal's write: storing it, then signing.
	writeTimeout = time.Minute
)

var (
	errNotDecryptable = extension.PublicError("not decryptable", nil)
	errNotOwner       = extension.PublicError("not the owner's", nil)
)

var (
	// sealArgs is abi.encode(id, owner, ciphertext), as the contract's seal builds it.
	sealArgs = abi.Arguments{
		{Name: "capsuleID", Type: abiType("uint64")},
		{Name: "owner", Type: abiType("address")},
		{Name: "ciphertext", Type: abiType("bytes")},
	}
	// sealAnswerArgs is SEAL's answer, before the checkpoint: abi.encode(id).
	sealAnswerArgs = abi.Arguments{{Name: "id", Type: abiType("uint64")}}
)

// sealPlaintext is what a user encrypts. The ciphertext is public on chain:
// naming the owner keeps anyone else from sealing a copy as their own, to
// release it early, and naming the chain and the contract keeps another
// capsule contract on the same storage key from taking it.
type sealPlaintext struct {
	Tag      string         `json:"tag"`
	ChainID  uint64         `json:"chainId"`
	Contract common.Address `json:"contract"`
	Owner    common.Address `json:"owner"`
	Message  string         `json:"message"`
}

// seal decrypts a capsule and, in the background, logs it. It answers pending,
// then abi.encode(abi.encode(id), epoch, seq, head, signature): the checkpoint
// to commit on the contract.
func (c *capsules) seal(ctx context.Context, i *instruction.DataFixed) ([]byte, extension.Run, error) {
	var p struct {
		CapsuleID  uint64
		Owner      common.Address
		Ciphertext []byte
	}
	if err := payload.DecodeABI(sealArgs, i.OriginalMessage, &p); err != nil {
		return nil, nil, extension.PublicError("invalid payload", err)
	}
	if p.CapsuleID == 0 || p.CapsuleID > math.MaxInt64 || len(p.Ciphertext) > maxCiphertext {
		return nil, nil, extension.PublicError("invalid payload", errors.New("out of range"))
	}
	dep, err := c.log.Deployment()
	if err != nil {
		return nil, nil, err
	}
	// anyone paying the fee gets here: a refusal never quotes the plaintext
	plain, err := c.keys.DecryptWallet(ctx, dep.WalletID, dep.KeyID, p.Ciphertext)
	if err != nil {
		return nil, nil, errNotDecryptable
	}
	var pt sealPlaintext
	if err := payload.DecodeJSON(plain, &pt); err != nil || pt.Tag != sealTag || len(pt.Message) > MaxMessage ||
		!dep.ChainID.IsUint64() || pt.ChainID != dep.ChainID.Uint64() || pt.Contract != dep.Contract {
		return nil, nil, errNotDecryptable
	}
	if pt.Owner != p.Owner {
		return nil, nil, errNotOwner
	}
	op, err := opArgs.Pack(sealKind, p.CapsuleID, p.Owner, pt.Message)
	if err != nil {
		return nil, nil, extension.PublicError("encoding the operation", err)
	}
	answer, err := sealAnswerArgs.Pack(p.CapsuleID)
	if err != nil {
		return nil, nil, extension.PublicError("encoding the answer", err)
	}
	return nil, func(ctx context.Context, _ *extension.Progress) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, writeTimeout)
		defer cancel()
		cp, err := c.log.Write(ctx, op)
		if err != nil {
			return nil, err
		}
		return cp.Pack(answer)
	}, nil
}
