// Package app is the capsule example: time capsules that outlive the TEE.
// A user seals a message through the contract, encrypted to the storage
// wallet's key; the contract releases it once its owner stops checking in, and
// the TEE answers it then, in public.
//
// The capsules live in SQLite, in memory, and every seal is logged to an
// outside store with pkg/persist, so the TEE that takes over reads them back.
// A seal answers a checkpoint, which anyone commits on the contract; seals
// after the last committed checkpoint are lost at a handover.
package app

import (
	"context"
	"fmt"

	"github.com/ethereum/go-ethereum/common"
	"github.com/flare-foundation/fce-go-scaffold/pkg/extension"
	"github.com/flare-foundation/fce-go-scaffold/pkg/persist"
	"github.com/flare-foundation/go-flare-common/pkg/tee/op"
)

// The extension's op pairs, all instructions; the log adds persist's.
const (
	// OPTypeCapsule names the extension.
	OPTypeCapsule op.Type = "CAPSULE"
	// OPCommandSeal arrives as an instruction: a user seals a message.
	OPCommandSeal op.Command = "SEAL"
	// OPCommandRelease arrives as an instruction: the contract releases a capsule.
	OPCommandRelease op.Command = "RELEASE"
)

// Keys is what the extension needs of the sign port, as *node.Client does it:
// the log's keys, and the storage wallet's key decrypting a seal.
type Keys interface {
	persist.Keys
	DecryptWallet(ctx context.Context, walletID common.Hash, keyID uint64, ciphertext []byte) ([]byte, error)
}

// Register registers the extension's handlers, and the log's, on s, which
// needs extension.WithSignPort: a seal and a restore run in the background.
func Register(s *extension.Server, keys Keys, opts ...persist.Option) error {
	db, err := openDB(context.Background())
	if err != nil {
		return fmt.Errorf("opening the database: %w", err)
	}
	c := &capsules{db: db, keys: keys}
	c.log = persist.New(keys, db, opts...)
	c.log.Register(s)
	s.RegisterInstructionHandler(OPTypeCapsule, OPCommandSeal, c.seal)
	s.RegisterInstructionHandler(OPTypeCapsule, OPCommandRelease, c.release)
	return nil
}

type capsules struct {
	db   *db
	keys Keys
	log  *persist.Log
}
