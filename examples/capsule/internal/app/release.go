package app

import (
	"context"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/flare-foundation/fce-go-scaffold/pkg/extension"
	"github.com/flare-foundation/fce-go-scaffold/pkg/payload"
	"github.com/flare-foundation/fce-go-scaffold/pkg/persist"
	"github.com/flare-foundation/go-flare-common/pkg/tee/instruction"
)

var errNoCapsule = extension.PublicError("no such capsule", nil)

var (
	// releaseArgs is abi.encode(id), as the contract's release builds it.
	releaseArgs = abi.Arguments{{Name: "id", Type: abiType("uint64")}}
	// releaseAnswerArgs is RELEASE's answer: abi.encode(id, owner, message).
	releaseAnswerArgs = abi.Arguments{
		{Name: "id", Type: abiType("uint64")},
		{Name: "owner", Type: abiType("address")},
		{Name: "message", Type: abiType("string")},
	}
)

// release answers a capsule's message, in public: only the contract sends
// RELEASE, once the capsule's owner stopped checking in, or asked. A read, so
// it is answered as often as it is sent, and logs nothing.
func (c *capsules) release(ctx context.Context, i *instruction.DataFixed) ([]byte, extension.Run, error) {
	var id uint64
	if err := payload.DecodeABI(releaseArgs, i.OriginalMessage, &id); err != nil {
		return nil, nil, extension.PublicError("invalid payload", err)
	}
	var (
		owner common.Address
		msg   string
	)
	err := c.log.Read(ctx, func(persist.Position) error {
		var err error
		owner, msg, err = c.db.capsule(ctx, id)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	out, err := releaseAnswerArgs.Pack(id, owner, msg)
	if err != nil {
		return nil, nil, extension.PublicError("encoding the answer", err)
	}
	return out, nil, nil
}
