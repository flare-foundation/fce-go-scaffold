package app

import (
	"context"
	"database/sql"
	"errors"
	"math"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/flare-foundation/fce-go-scaffold/pkg/extension"
	"github.com/flare-foundation/fce-go-scaffold/pkg/payload"
	"github.com/flare-foundation/fce-go-scaffold/pkg/persist"
	_ "modernc.org/sqlite" // the "sqlite" driver, pure Go
)

const schema = `CREATE TABLE capsules (
	id      INTEGER PRIMARY KEY,
	owner   BLOB NOT NULL,
	message TEXT NOT NULL
) STRICT`

// sealKind opens a seal in the log; the first word of every operation names its kind.
var sealKind = func() (h common.Hash) {
	copy(h[:], "SEAL")
	return h
}()

// opArgs is a logged seal: abi.encode(kind, id, owner, message).
var opArgs = abi.Arguments{
	{Name: "kind", Type: abiType("bytes32")},
	{Name: "capsuleID", Type: abiType("uint64")},
	{Name: "owner", Type: abiType("address")},
	{Name: "message", Type: abiType("string")},
}

var errSealed = extension.PublicError("already sealed", nil)

// sealOp is a logged seal, decoded.
type sealOp struct {
	Kind      common.Hash
	CapsuleID uint64
	Owner     common.Address
	Message   string
}

// db is the capsules, in an in-memory SQLite database: persist.Log serializes
// every use, so one connection serves them all.
type db struct {
	conn *sql.Conn
}

var _ persist.Machine = &db{}

func openDB(ctx context.Context) (*db, error) {
	// in memory, a database lives as long as its connection
	sqlDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, err
	}
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return nil, err
	}
	// temporary tables and sorts in memory too: nothing in plaintext reaches the disk
	if _, err := conn.ExecContext(ctx, `PRAGMA temp_store = MEMORY`); err != nil {
		return nil, err
	}
	if _, err := conn.ExecContext(ctx, schema); err != nil {
		return nil, err
	}
	return &db{conn: conn}, nil
}

// Apply stages a seal: the capsule's id must be new.
func (d *db) Apply(ctx context.Context, op []byte) (persist.Change, error) {
	var o sealOp
	if err := payload.DecodeABI(opArgs, op, &o); err != nil || o.Kind != sealKind || o.CapsuleID == 0 || o.CapsuleID > math.MaxInt64 {
		return nil, extension.PublicError("invalid operation", err)
	}
	// not ctx: a cancel would roll back in the background, after persist releases the lock
	tx, err := d.conn.BeginTx(context.WithoutCancel(ctx), nil)
	if err != nil {
		return nil, extension.PublicError("database unavailable", err)
	}
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM capsules WHERE id = ?`, int64(o.CapsuleID)).Scan(new(int))
	switch {
	case err == nil:
		err = errSealed
	case errors.Is(err, sql.ErrNoRows):
		_, err = tx.ExecContext(ctx, `INSERT INTO capsules (id, owner, message) VALUES (?, ?, ?)`,
			int64(o.CapsuleID), o.Owner.Bytes(), o.Message)
		if err != nil {
			err = extension.PublicError("database unavailable", err)
		}
	default:
		err = extension.PublicError("database unavailable", err)
	}
	if err != nil {
		tx.Rollback() //nolint:errcheck,gosec // refused: nothing to keep
		return nil, err
	}
	return tx, nil
}

// Reset empties the database, before a replay.
func (d *db) Reset(ctx context.Context) error {
	_, err := d.conn.ExecContext(ctx, `DELETE FROM capsules`)
	return err
}

// capsule returns capsule id's owner and message; errNoCapsule if there is none.
// Only inside persist.Log's Read.
func (d *db) capsule(ctx context.Context, id uint64) (common.Address, string, error) {
	if id == 0 || id > math.MaxInt64 {
		return common.Address{}, "", errNoCapsule
	}
	var owner []byte
	var msg string
	err := d.conn.QueryRowContext(ctx, `SELECT owner, message FROM capsules WHERE id = ?`, int64(id)).Scan(&owner, &msg)
	if errors.Is(err, sql.ErrNoRows) {
		return common.Address{}, "", errNoCapsule
	}
	if err != nil {
		return common.Address{}, "", extension.PublicError("database unavailable", err)
	}
	return common.BytesToAddress(owner), msg, nil
}

func abiType(t string) abi.Type {
	typ, err := abi.NewType(t, "", nil)
	if err != nil {
		panic(err)
	}
	return typ
}
