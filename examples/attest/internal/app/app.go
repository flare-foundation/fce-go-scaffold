// Package app is the attest example: private attestations that outlive the
// TEE. The contract's owner names issuers; an issuer attests a subject's
// attribute, such as "over18" = "true", through a direct action encrypted to
// the storage wallet's key, so the value stays inside. A contract asks whether
// a subject holds a value, and the TEE answers yes or no, signed: only the
// answer is public.
//
// The attestations live in SQLite, in memory, and every change is logged to an
// outside store with pkg/persist, so the TEE that takes over reads them back.
// An answer names the log position it was read at, and the contract takes it
// only once that position is committed: it can't rest on a change a handover
// loses.
package app

import (
	"context"
	"fmt"

	"github.com/ethereum/go-ethereum/common"
	"github.com/flare-foundation/fce-go-scaffold/pkg/extension"
	"github.com/flare-foundation/fce-go-scaffold/pkg/persist"
	"github.com/flare-foundation/go-flare-common/pkg/tee/op"
)

// The extension's op pairs. Each pair belongs to one channel, instructions or
// direct actions, never both; the log adds persist's, both instructions.
const (
	// OPTypeAttest names the extension.
	OPTypeAttest op.Type = "ATTEST"
	// OPCommandSetIssuer arrives as an instruction: the owner allows or removes an issuer.
	OPCommandSetIssuer op.Command = "SET_ISSUER"
	// OPCommandIssue arrives as a direct action: an issuer attests an attribute.
	OPCommandIssue op.Command = "ISSUE"
	// OPCommandRevoke arrives as a direct action: an issuer revokes its attestation.
	OPCommandRevoke op.Command = "REVOKE"
	// OPCommandAsk arrives as an instruction: a contract asks whether a subject holds a value.
	OPCommandAsk op.Command = "ASK"
)

// Keys is what the extension needs of the sign port, as *node.Client does it:
// the log's keys, and the storage wallet's key decrypting an attestation.
type Keys interface {
	persist.Keys
	DecryptWallet(ctx context.Context, walletID common.Hash, keyID uint64, ciphertext []byte) ([]byte, error)
}

// Register registers the extension's handlers, and the log's, on s, which
// needs extension.WithSignPort: writes and restores run in the background.
func Register(s *extension.Server, keys Keys, opts ...persist.Option) error {
	db, err := openDB(context.Background())
	if err != nil {
		return fmt.Errorf("opening the database: %w", err)
	}
	a := &attest{db: db, keys: keys}
	a.log = persist.New(keys, db, opts...)
	a.log.Register(s)
	s.RegisterInstructionHandler(OPTypeAttest, OPCommandSetIssuer, a.setIssuer)
	s.RegisterDirectHandler(OPTypeAttest, OPCommandIssue, a.issue)
	s.RegisterDirectHandler(OPTypeAttest, OPCommandRevoke, a.revoke)
	s.RegisterInstructionHandler(OPTypeAttest, OPCommandAsk, a.ask)
	return nil
}

type attest struct {
	db   *db
	keys Keys
	log  *persist.Log
}
