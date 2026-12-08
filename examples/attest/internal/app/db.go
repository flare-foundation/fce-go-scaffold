package app

import (
	"context"
	"database/sql"
	"errors"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/flare-foundation/fce-go-scaffold/pkg/extension"
	"github.com/flare-foundation/fce-go-scaffold/pkg/payload"
	"github.com/flare-foundation/fce-go-scaffold/pkg/persist"
	_ "modernc.org/sqlite" // the "sqlite" driver, pure Go
)

const schema = `
CREATE TABLE issuers (
	issuer  BLOB PRIMARY KEY,
	allowed INTEGER NOT NULL,
	nonce   INTEGER NOT NULL, -- the last SET_ISSUER applied
	counter INTEGER NOT NULL  -- the last ISSUE or REVOKE applied
) STRICT;
CREATE TABLE attributes (
	subject BLOB NOT NULL,
	name    TEXT NOT NULL,
	value   TEXT NOT NULL,
	issuer  BLOB NOT NULL,
	PRIMARY KEY (subject, name)
) STRICT;`

// The kinds of operation the log holds.
var (
	kindSetIssuer = tag("SET_ISSUER")
	kindIssue     = tag("ISSUE")
	kindRevoke    = tag("REVOKE")
)

// opArgs is a logged operation: abi.encode(kind, issuer, number, allowed,
// subject, name, value). number is SET_ISSUER's nonce, or the issuer's counter.
var opArgs = abi.Arguments{
	{Name: "kind", Type: abiType("bytes32")},
	{Name: "issuer", Type: abiType("address")},
	{Name: "number", Type: abiType("uint64")},
	{Name: "allowed", Type: abiType("bool")},
	{Name: "subject", Type: abiType("address")},
	{Name: "name", Type: abiType("string")},
	{Name: "value", Type: abiType("string")},
}

// operation is a logged operation, decoded.
type operation struct {
	Kind    common.Hash
	Issuer  common.Address
	Number  uint64
	Allowed bool
	Subject common.Address
	Name    string
	Value   string
}

func (o operation) pack() ([]byte, error) {
	return opArgs.Pack(o.Kind, o.Issuer, o.Number, o.Allowed, o.Subject, o.Name, o.Value)
}

var (
	errInvalidOp    = extension.PublicError("invalid operation", nil)
	errUnavailable  = extension.PublicError("database unavailable", nil)
	errNonce        = extension.PublicError("nonce not above the last", nil)
	errNotIssuer    = extension.PublicError("not an issuer", nil)
	errCounter      = extension.PublicError("counter not above the last", nil)
	errNotIssuedYet = extension.PublicError("not attested by this issuer", nil)
)

// db is the issuers and their attestations, in an in-memory SQLite database:
// persist.Log serializes every use, so one connection serves them all.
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

// Apply stages an operation, checked against the state alone: the issuer's
// nonce and counter live here, so a replay is refused after a handover too.
func (d *db) Apply(ctx context.Context, op []byte) (persist.Change, error) {
	var o operation
	if err := payload.DecodeABI(opArgs, op, &o); err != nil || !o.valid() {
		return nil, errInvalidOp
	}
	// not ctx: a cancel would roll back in the background, after persist releases the lock
	tx, err := d.conn.BeginTx(context.WithoutCancel(ctx), nil)
	if err != nil {
		return nil, extension.PublicError(errUnavailable.Error(), err)
	}
	if err := apply(ctx, tx, o); err != nil {
		tx.Rollback() //nolint:errcheck,gosec // refused: nothing to keep
		return nil, err
	}
	return tx, nil
}

func (o operation) valid() bool {
	if o.Issuer == (common.Address{}) || o.Number == 0 || o.Number > maxNumber {
		return false
	}
	switch o.Kind {
	case kindSetIssuer:
		return o.Subject == (common.Address{}) && o.Name == "" && o.Value == ""
	case kindIssue:
		return !o.Allowed && validAttribute(o.Subject, o.Name, o.Value)
	case kindRevoke:
		return !o.Allowed && o.Value == "" && validAttribute(o.Subject, o.Name, "x")
	}
	return false
}

func apply(ctx context.Context, tx *sql.Tx, o operation) error {
	is, err := issuerOf(ctx, tx, o.Issuer)
	if err != nil {
		return err
	}
	if o.Kind == kindSetIssuer {
		if o.Number <= is.nonce {
			return errNonce
		}
		return exec(ctx, tx, `INSERT INTO issuers (issuer, allowed, nonce, counter) VALUES (?1, ?2, ?3, 0)
			ON CONFLICT (issuer) DO UPDATE SET allowed = ?2, nonce = ?3`, o.Issuer.Bytes(), o.Allowed, int64(o.Number))
	}

	if !is.allowed {
		return errNotIssuer
	}
	if o.Number <= is.counter {
		return errCounter
	}
	if err := exec(ctx, tx, `UPDATE issuers SET counter = ? WHERE issuer = ?`, int64(o.Number), o.Issuer.Bytes()); err != nil {
		return err
	}
	if o.Kind == kindIssue {
		return exec(ctx, tx, `INSERT INTO attributes (subject, name, value, issuer) VALUES (?1, ?2, ?3, ?4)
			ON CONFLICT (subject, name) DO UPDATE SET value = ?3, issuer = ?4`, o.Subject.Bytes(), o.Name, o.Value, o.Issuer.Bytes())
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM attributes WHERE subject = ? AND name = ? AND issuer = ?`,
		o.Subject.Bytes(), o.Name, o.Issuer.Bytes())
	if err != nil {
		return extension.PublicError(errUnavailable.Error(), err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errNotIssuedYet
	}
	return nil
}

func exec(ctx context.Context, tx *sql.Tx, query string, args ...any) error {
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return extension.PublicError(errUnavailable.Error(), err)
	}
	return nil
}

// Reset empties the database, before a replay.
func (d *db) Reset(ctx context.Context) error {
	_, err := d.conn.ExecContext(ctx, `DELETE FROM attributes; DELETE FROM issuers`)
	return err
}

type issuer struct {
	allowed        bool
	nonce, counter uint64
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// issuerOf returns an issuer's row; the zero issuer if there is none.
func issuerOf(ctx context.Context, q querier, addr common.Address) (issuer, error) {
	var is issuer
	var nonce, counter int64
	err := q.QueryRowContext(ctx, `SELECT allowed, nonce, counter FROM issuers WHERE issuer = ?`, addr.Bytes()).
		Scan(&is.allowed, &nonce, &counter)
	if errors.Is(err, sql.ErrNoRows) {
		return issuer{}, nil
	}
	if err != nil {
		return issuer{}, extension.PublicError(errUnavailable.Error(), err)
	}
	is.nonce, is.counter = uint64(nonce), uint64(counter) //nolint:gosec // stored from uint64s up to maxNumber
	return is, nil
}

// holds reports whether subject holds name = value, attested by an issuer
// still allowed. Only inside persist.Log's Read.
func (d *db) holds(ctx context.Context, subject common.Address, name, value string) (bool, error) {
	var n int
	err := d.conn.QueryRowContext(ctx, `SELECT count(*) FROM attributes a JOIN issuers i ON i.issuer = a.issuer
		WHERE a.subject = ? AND a.name = ? AND a.value = ? AND i.allowed`, subject.Bytes(), name, value).Scan(&n)
	if err != nil {
		return false, extension.PublicError(errUnavailable.Error(), err)
	}
	return n > 0, nil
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
