package app

import (
	"context"
	"errors"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/flare-foundation/fce-go-scaffold/pkg/extension"
	"github.com/flare-foundation/fce-go-scaffold/pkg/payload"
	"github.com/flare-foundation/fce-go-scaffold/pkg/persist"
	"github.com/flare-foundation/go-flare-common/pkg/tee/instruction"
)

// answerTag opens every answer the TEE signs, the contract's ANSWER_TAG: it
// keeps the signature from meaning anything else, such as a checkpoint.
var answerTag = tag("ATTEST_ANSWER_V1")

var (
	// askArgs is abi.encode(requestId, subject, name, value), as the contract's ask builds it.
	askArgs = abi.Arguments{
		{Name: "requestID", Type: abiType("uint64")},
		{Name: "subject", Type: abiType("address")},
		{Name: "name", Type: abiType("string")},
		{Name: "value", Type: abiType("string")},
	}
	// answerArgs is ASK's answer, what the contract's submitAnswer takes:
	// abi.encode(requestId, holds, epoch, seq, signature).
	answerArgs = abi.Arguments{
		{Name: "requestID", Type: abiType("uint64")},
		{Name: "holds", Type: abiType("bool")},
		{Name: "epoch", Type: abiType("uint64")},
		{Name: "seq", Type: abiType("uint64")},
		{Name: "signature", Type: abiType("bytes")},
	}
	// answerMsgArgs is what the TEE signs:
	// abi.encode(answerTag, chainId, contract, requestId, holds, epoch, seq).
	answerMsgArgs = abi.Arguments{
		{Name: "tag", Type: abiType("bytes32")},
		{Name: "chainId", Type: abiType("uint256")},
		{Name: "contract", Type: abiType("address")},
		{Name: "requestID", Type: abiType("uint64")},
		{Name: "holds", Type: abiType("bool")},
		{Name: "epoch", Type: abiType("uint64")},
		{Name: "seq", Type: abiType("uint64")},
	}
)

// ask answers whether subject holds name = value, attested by an issuer still
// allowed, signed with the TEE key, with the log position it read at: the
// contract takes it once that position is committed. A read: it logs nothing.
// Only the contract sends ASK, so the request id stands for the question.
func (a *attest) ask(ctx context.Context, i *instruction.DataFixed) ([]byte, extension.Run, error) {
	var p struct {
		RequestID uint64
		Subject   common.Address
		Name      string
		Value     string
	}
	if err := payload.DecodeABI(askArgs, i.OriginalMessage, &p); err != nil {
		return nil, nil, extension.PublicError("invalid payload", err)
	}
	if p.RequestID == 0 {
		return nil, nil, extension.PublicError("invalid payload", errors.New("request 0"))
	}
	dep, err := a.log.Deployment()
	if err != nil {
		return nil, nil, err
	}
	var (
		pos   persist.Position
		holds bool
	)
	err = a.log.Read(ctx, func(at persist.Position) error {
		pos = at
		if !validAttribute(p.Subject, p.Name, p.Value) {
			return nil // never attested: holds stays false
		}
		var err error
		holds, err = a.db.holds(ctx, p.Subject, p.Name, p.Value)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	msg, err := answerMsgArgs.Pack(answerTag, dep.ChainID, dep.Contract, p.RequestID, holds, pos.Epoch, pos.Seq)
	if err != nil {
		return nil, nil, extension.PublicError("encoding the answer", err)
	}
	sig, err := a.log.Sign(ctx, msg)
	if err != nil {
		return nil, nil, extension.PublicError("signing the answer", err)
	}
	out, err := answerArgs.Pack(p.RequestID, holds, pos.Epoch, pos.Seq, sig)
	if err != nil {
		return nil, nil, extension.PublicError("encoding the answer", err)
	}
	return out, nil, nil
}
