package app

import (
	"bytes"
	"context"
	"errors"
	"unicode/utf8"

	"github.com/ethereum/go-ethereum/accounts"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/flare-foundation/fcc-node/pkg/types"
	"github.com/flare-foundation/fce-go-scaffold/pkg/extension"
	"github.com/flare-foundation/fce-go-scaffold/pkg/payload"
	"github.com/flare-foundation/fce-go-scaffold/pkg/persist"
	"github.com/flare-foundation/go-flare-common/pkg/tee/op"
)

// The tags opening an attestation's plaintext, so no other ciphertext to the
// storage wallet's key, nor one for the other command, counts.
const (
	issueTag  = "ATTEST_ISSUE_V1"
	revokeTag = "ATTEST_REVOKE_V1"
)

const (
	// MaxName caps an attribute's name, in bytes.
	MaxName = 64
	// MaxValue caps an attribute's value, in bytes.
	MaxValue = 256
	// maxCiphertext caps an attestation's ciphertext: a plaintext of up to 1 KiB,
	// encrypted. JSON escaping grows a value, so one of up to MaxValue may not fit.
	maxCiphertext = 1024 + eciesOverhead
	// eciesOverhead is an ephemeral public key (65 bytes), an IV (16) and a MAC (32).
	eciesOverhead = 65 + 16 + 32
)

var errNotDecryptable = extension.PublicError("not decryptable", nil)

// attestMessage is the JSON an issuer posts to the writer's proxy, for ISSUE
// and REVOKE alike. The attestation is encrypted to the storage wallet's key:
// the payload passes the proxy.
type attestMessage struct {
	Counter    uint64        `json:"counter"`
	Ciphertext hexutil.Bytes `json:"ciphertext"`
	Signature  hexutil.Bytes `json:"signature"`
}

// The plaintexts. Subject and name are private too: they say who was attested
// what. Issuer must be the signer: no issuer signs another's ciphertext.
type (
	issuePlaintext struct {
		Tag     string         `json:"tag"`
		Issuer  common.Address `json:"issuer"`
		Subject common.Address `json:"subject"`
		Name    string         `json:"name"`
		Value   string         `json:"value"`
	}
	revokePlaintext struct {
		Tag     string         `json:"tag"`
		Issuer  common.Address `json:"issuer"`
		Subject common.Address `json:"subject"`
		Name    string         `json:"name"`
	}
)

var (
	// digestArgs is what an issuer signs: the keccak256 of abi.encode(opType,
	// opCommand, chainId, contract, epoch, counter, ciphertext), under EIP-191.
	// The log outlives the TEE, so it names the deployment, not the teeId; the
	// epoch keeps one lost at a handover, its counter with it, from replaying.
	digestArgs = abi.Arguments{
		{Name: "opType", Type: abiType("bytes32")},
		{Name: "opCommand", Type: abiType("bytes32")},
		{Name: "chainId", Type: abiType("uint256")},
		{Name: "contract", Type: abiType("address")},
		{Name: "epoch", Type: abiType("uint64")},
		{Name: "counter", Type: abiType("uint64")},
		{Name: "ciphertext", Type: abiType("bytes")},
	}
	// attestAnswerArgs is ISSUE's and REVOKE's answer, before the checkpoint:
	// abi.encode(issuer, counter). Results are public: it names no subject.
	attestAnswerArgs = abi.Arguments{
		{Name: "issuer", Type: abiType("address")},
		{Name: "counter", Type: abiType("uint64")},
	}
)

// issue attests subject's name = value, replacing what any issuer attested
// before, in the background. It must be signed for the current epoch, with a
// counter above the issuer's last: a replay is refused, in this epoch or a
// later one. It answers pending, then
// abi.encode(abi.encode(issuer, counter), epoch, seq, head, signature).
func (a *attest) issue(ctx context.Context, d *types.DirectInstruction) ([]byte, extension.Run, error) {
	signer, counter, plain, err := a.open(ctx, d.Message, OPCommandIssue)
	if err != nil {
		return nil, nil, err
	}
	var pt issuePlaintext
	if err := payload.DecodeJSON(plain, &pt); err != nil || pt.Tag != issueTag || pt.Issuer != signer ||
		!validAttribute(pt.Subject, pt.Name, pt.Value) {
		return nil, nil, errNotDecryptable
	}
	return a.attested(operation{Kind: kindIssue, Issuer: signer, Number: counter, Subject: pt.Subject, Name: pt.Name, Value: pt.Value})
}

// revoke removes the issuer's attestation of subject's name, in the
// background; it answers as issue does.
func (a *attest) revoke(ctx context.Context, d *types.DirectInstruction) ([]byte, extension.Run, error) {
	signer, counter, plain, err := a.open(ctx, d.Message, OPCommandRevoke)
	if err != nil {
		return nil, nil, err
	}
	var pt revokePlaintext
	if err := payload.DecodeJSON(plain, &pt); err != nil || pt.Tag != revokeTag || pt.Issuer != signer ||
		!validAttribute(pt.Subject, pt.Name, "x") {
		return nil, nil, errNotDecryptable
	}
	return a.attested(operation{Kind: kindRevoke, Issuer: signer, Number: counter, Subject: pt.Subject, Name: pt.Name})
}

func (a *attest) attested(o operation) ([]byte, extension.Run, error) {
	answer, err := attestAnswerArgs.Pack(o.Issuer, o.Number)
	if err != nil {
		return nil, nil, extension.PublicError("encoding the answer", err)
	}
	return a.write(o, answer)
}

// open authorizes an attestation and decrypts it: only an allowed issuer's,
// signed for the current epoch with a counter above its last, gets decrypted.
// The epoch is checked here only: a logged operation replays in any epoch.
func (a *attest) open(ctx context.Context, msg []byte, cmd op.Command) (common.Address, uint64, []byte, error) {
	var m attestMessage
	if err := payload.DecodeJSON(msg, &m); err != nil {
		return common.Address{}, 0, nil, extension.PublicError("invalid payload", err)
	}
	if m.Counter == 0 || m.Counter > maxNumber || len(m.Ciphertext) > maxCiphertext {
		return common.Address{}, 0, nil, extension.PublicError("invalid payload", errors.New("out of range"))
	}
	dep, err := a.log.Deployment()
	if err != nil {
		return common.Address{}, 0, nil, err
	}
	signer, err := a.authorize(ctx, dep, cmd, m)
	if err != nil {
		return common.Address{}, 0, nil, err
	}
	plain, err := a.keys.DecryptWallet(ctx, dep.WalletID, dep.KeyID, m.Ciphertext)
	if err != nil {
		return common.Address{}, 0, nil, errNotDecryptable
	}
	return signer, m.Counter, plain, nil
}

// authorize returns who signed m for cmd in the log's current epoch, if an
// allowed issuer with a counter below m's: a fast refusal, as Apply checks
// again, in the log's order.
func (a *attest) authorize(ctx context.Context, dep persist.Deployment, cmd op.Command, m attestMessage) (common.Address, error) {
	var signer common.Address
	err := a.log.Read(ctx, func(at persist.Position) error {
		b, err := digestArgs.Pack(OPTypeAttest.Hash(), cmd.Hash(), dep.ChainID, dep.Contract, at.Epoch, m.Counter, []byte(m.Ciphertext))
		if err != nil {
			return extension.PublicError("invalid payload", err)
		}
		if signer, err = recoverSigner(crypto.Keccak256Hash(b), m.Signature); err != nil {
			return errNotIssuer
		}
		is, err := issuerOf(ctx, a.db.conn, signer)
		switch {
		case err != nil:
			return err
		case !is.allowed:
			return errNotIssuer
		case m.Counter <= is.counter:
			return errCounter
		}
		return nil
	})
	return signer, err
}

// recoverSigner returns who signed digest under EIP-191, as cast wallet sign
// and eth_sign do: V is 27 or 28, or 0 or 1.
func recoverSigner(digest common.Hash, sig []byte) (common.Address, error) {
	if len(sig) != crypto.SignatureLength {
		return common.Address{}, errors.New("not a 65-byte signature")
	}
	s := bytes.Clone(sig)
	if s[crypto.RecoveryIDOffset] >= 27 {
		s[crypto.RecoveryIDOffset] -= 27
	}
	pub, err := crypto.SigToPub(accounts.TextHash(digest[:]), s)
	if err != nil {
		return common.Address{}, err
	}
	return crypto.PubkeyToAddress(*pub), nil
}

func validAttribute(subject common.Address, name, value string) bool {
	return subject != (common.Address{}) &&
		name != "" && len(name) <= MaxName && utf8.ValidString(name) &&
		value != "" && len(value) <= MaxValue && utf8.ValidString(value)
}
