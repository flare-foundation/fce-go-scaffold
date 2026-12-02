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

const (
	// maxNumber caps nonces and counters: SQLite's integers are signed.
	maxNumber = math.MaxInt64
	// writeTimeout bounds a write: storing it, then signing.
	writeTimeout = time.Minute
)

// setIssuerArgs is abi.encode(nonce, issuer, allowed), as the contract's setIssuer
// builds it, and SET_ISSUER's answer before the checkpoint.
var setIssuerArgs = abi.Arguments{
	{Name: "nonce", Type: abiType("uint64")},
	{Name: "issuer", Type: abiType("address")},
	{Name: "allowed", Type: abiType("bool")},
}

// setIssuer allows or removes an issuer, in the background. The contract
// numbers its calls: instructions may arrive out of order, so each issuer
// takes only a nonce above the last it took. Removing an issuer voids its
// attestations; allowing it again restores them. It answers pending, then
// abi.encode(abi.encode(nonce, issuer, allowed), epoch, seq, head, signature).
func (a *attest) setIssuer(_ context.Context, i *instruction.DataFixed) ([]byte, extension.Run, error) {
	var p struct {
		Nonce   uint64
		Issuer  common.Address
		Allowed bool
	}
	if err := payload.DecodeABI(setIssuerArgs, i.OriginalMessage, &p); err != nil {
		return nil, nil, extension.PublicError("invalid payload", err)
	}
	if p.Nonce == 0 || p.Nonce > maxNumber || p.Issuer == (common.Address{}) {
		return nil, nil, extension.PublicError("invalid payload", errors.New("out of range"))
	}
	if _, err := a.log.Deployment(); err != nil {
		return nil, nil, err
	}
	o := operation{Kind: kindSetIssuer, Issuer: p.Issuer, Number: p.Nonce, Allowed: p.Allowed}
	return a.write(o, i.OriginalMessage)
}

// write returns the Run logging o, answering answer with the checkpoint.
func (a *attest) write(o operation, answer []byte) ([]byte, extension.Run, error) {
	op, err := o.pack()
	if err != nil {
		return nil, nil, extension.PublicError("encoding the operation", err)
	}
	return nil, func(ctx context.Context, _ *extension.Progress) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, writeTimeout)
		defer cancel()
		cp, err := a.log.Write(ctx, op)
		if err != nil {
			return nil, err
		}
		return cp.Pack(answer)
	}, nil
}
