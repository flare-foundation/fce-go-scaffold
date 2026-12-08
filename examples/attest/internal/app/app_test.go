package app

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"fmt"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/accounts"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/flare-foundation/fcc-node/pkg/types"
	"github.com/flare-foundation/go-flare-common/pkg/tee/op"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Fixed test keys, so signatures and fixtures are deterministic.
var (
	issuerKey   = mustKey("attest issuer")
	otherKey    = mustKey("another issuer")
	issuerAddr  = crypto.PubkeyToAddress(issuerKey.PublicKey)
	otherIssuer = crypto.PubkeyToAddress(otherKey.PublicKey)
)

func mustKey(seed string) *ecdsa.PrivateKey {
	k, err := crypto.ToECDSA(crypto.Keccak256([]byte(seed)))
	if err != nil {
		panic(err)
	}
	return k
}

func issuePlain(by, subject common.Address, name, value string) string {
	return fmt.Sprintf(`{"tag":%q,"issuer":%q,"subject":%q,"name":%q,"value":%q}`, issueTag, by.Hex(), subject.Hex(), name, value)
}

func revokePlain(by, subject common.Address, name string) string {
	return fmt.Sprintf(`{"tag":%q,"issuer":%q,"subject":%q,"name":%q}`, revokeTag, by.Hex(), subject.Hex(), name)
}

// attestation is the JSON an issuer posts, ct signed by key for cmd at this chain and contract, in epoch 1.
func attestation(t *testing.T, key *ecdsa.PrivateKey, cmd op.Command, counter uint64, ct []byte) []byte {
	t.Helper()
	return attestationFor(t, key, cmd, testChain, testContract, 1, counter, ct)
}

func attestationFor(t *testing.T, key *ecdsa.PrivateKey, cmd op.Command, chain *big.Int, contract common.Address, epoch, counter uint64, ct []byte) []byte {
	t.Helper()
	b, err := digestArgs.Pack(OPTypeAttest.Hash(), cmd.Hash(), chain, contract, epoch, counter, ct)
	require.NoError(t, err)
	sig, err := crypto.Sign(accounts.TextHash(crypto.Keccak256(b)), key)
	require.NoError(t, err)
	sig[crypto.RecoveryIDOffset] += 27
	out, err := json.Marshal(attestMessage{Counter: counter, Ciphertext: ct, Signature: sig})
	require.NoError(t, err)
	return out
}

func setIssuerPayload(t *testing.T, nonce uint64, addr common.Address, allowed bool) []byte {
	t.Helper()
	b, err := setIssuerArgs.Pack(nonce, addr, allowed)
	require.NoError(t, err)
	return b
}

func askPayload(t *testing.T, id uint64, subject common.Address, name, value string) []byte {
	t.Helper()
	b, err := askArgs.Pack(id, subject, name, value)
	require.NoError(t, err)
	return b
}

// written checks a write's final result and returns the position its checkpoint names.
func written(t *testing.T, res types.ActionResult) (uint64, common.Hash) {
	t.Helper()
	require.Equal(t, uint8(1), res.Status, res.Log)
	v, err := writeArgs.Unpack(res.Data)
	require.NoError(t, err)
	return checkpoint(t, as[uint64](t, v[1]), as[uint64](t, v[2]), as[[32]byte](t, v[3]), as[[]byte](t, v[4]))
}

func setIssuer(t *testing.T, h *harness, nonce uint64, addr common.Address, allowed bool) types.ActionResult {
	t.Helper()
	return h.done(OPTypeAttest, OPCommandSetIssuer, setIssuerPayload(t, nonce, addr, allowed))
}

// direct posts a direct action and returns its final result.
func direct(t *testing.T, h *harness, cmd op.Command, msg []byte) types.ActionResult {
	t.Helper()
	res := h.sendAction(types.Direct, OPTypeAttest, cmd, msg)
	if res.Status == 2 {
		return h.final(res)
	}
	return res
}

// issue attests as key's issuer, signed for h's epoch.
func issue(t *testing.T, h *harness, key *ecdsa.PrivateKey, counter uint64, subject common.Address, name, value string) types.ActionResult {
	t.Helper()
	ct := encrypt(t, issuePlain(crypto.PubkeyToAddress(key.PublicKey), subject, name, value))
	return direct(t, h, OPCommandIssue, attestationFor(t, key, OPCommandIssue, testChain, testContract, h.epoch, counter, ct))
}

func revoke(t *testing.T, h *harness, key *ecdsa.PrivateKey, counter uint64, subject common.Address, name string) types.ActionResult {
	t.Helper()
	ct := encrypt(t, revokePlain(crypto.PubkeyToAddress(key.PublicKey), subject, name))
	return direct(t, h, OPCommandRevoke, attestationFor(t, key, OPCommandRevoke, testChain, testContract, h.epoch, counter, ct))
}

// ask asks and returns the answer and the position it was read at, checking the
// TEE signed it as the contract's submitAnswer does.
func ask(t *testing.T, h *harness, id uint64, subject common.Address, name, value string) (bool, uint64) {
	t.Helper()
	res := h.send(OPTypeAttest, OPCommandAsk, askPayload(t, id, subject, name, value))
	require.Equal(t, uint8(1), res.Status, res.Log)
	return answer(t, id, res.Data)
}

func answer(t *testing.T, id uint64, data []byte) (bool, uint64) {
	t.Helper()
	v, err := answerArgs.Unpack(data)
	require.NoError(t, err)
	assert.Equal(t, id, v[0])
	holds, epoch, seq := as[bool](t, v[1]), as[uint64](t, v[2]), as[uint64](t, v[3])
	msg, err := answerMsgArgs.Pack(answerTag, testChain, testContract, id, holds, epoch, seq)
	require.NoError(t, err)
	assertTEESigned(t, msg, as[[]byte](t, v[4]))
	return holds, seq
}

func activated(t *testing.T, store *stubStore) *harness {
	t.Helper()
	h := newHarness(t, store)
	res := h.activate(1, 0, common.Hash{}, store.url())
	require.Equal(t, uint8(1), res.Status, res.Log)
	return h
}

func TestIssueAsk(t *testing.T) {
	t.Parallel()
	store := newStubStore(t)
	h := activated(t, store)

	seq, _ := written(t, setIssuer(t, h, 1, issuerAddr, true))
	assert.Equal(t, uint64(1), seq)
	holds, at := ask(t, h, 1, alice, "over18", "true")
	assert.False(t, holds)
	assert.Equal(t, uint64(1), at)

	res := issue(t, h, issuerKey, 1, alice, "over18", "true")
	seq, _ = written(t, res)
	assert.Equal(t, uint64(2), seq)
	v, err := writeArgs.Unpack(res.Data)
	require.NoError(t, err)
	got, err := attestAnswerArgs.Unpack(as[[]byte](t, v[0]))
	require.NoError(t, err)
	assert.Equal(t, []any{issuerAddr, uint64(1)}, got, "the issuer and counter, never the subject")

	holds, at = ask(t, h, 2, alice, "over18", "true")
	assert.True(t, holds)
	assert.Equal(t, uint64(2), at)
	for _, q := range [][3]string{{"over18", "false"}, {"over21", "true"}, {"over18", "TRUE"}} {
		holds, _ = ask(t, h, 3, alice, q[0], q[1])
		assert.False(t, holds, q)
	}
	holds, _ = ask(t, h, 3, bob, "over18", "true")
	assert.False(t, holds)

	written(t, revoke(t, h, issuerKey, 2, alice, "over18"))
	holds, _ = ask(t, h, 4, alice, "over18", "true")
	assert.False(t, holds)
}

// The latest attestation of a subject's attribute wins, whoever issued it;
// only its issuer revokes it.
func TestLatestWins(t *testing.T) {
	t.Parallel()
	store := newStubStore(t)
	h := activated(t, store)
	written(t, setIssuer(t, h, 1, issuerAddr, true))
	written(t, setIssuer(t, h, 2, otherIssuer, true))

	written(t, issue(t, h, issuerKey, 1, alice, "country", "SI"))
	written(t, issue(t, h, otherKey, 1, alice, "country", "AT"))
	holds, _ := ask(t, h, 1, alice, "country", "AT")
	assert.True(t, holds)
	holds, _ = ask(t, h, 2, alice, "country", "SI")
	assert.False(t, holds)

	assert.Equal(t, "error: not attested by this issuer", revoke(t, h, issuerKey, 2, alice, "country").Log)
	written(t, revoke(t, h, otherKey, 2, alice, "country"))
	holds, _ = ask(t, h, 3, alice, "country", "AT")
	assert.False(t, holds)
}

// Removing an issuer voids its attestations, and allowing it again restores
// them; an older SET_ISSUER arriving late is refused.
func TestRemoveIssuer(t *testing.T) {
	t.Parallel()
	store := newStubStore(t)
	h := activated(t, store)
	written(t, setIssuer(t, h, 1, issuerAddr, true))
	written(t, issue(t, h, issuerKey, 1, alice, "over18", "true"))

	written(t, setIssuer(t, h, 3, issuerAddr, false))
	holds, _ := ask(t, h, 1, alice, "over18", "true")
	assert.False(t, holds)
	assert.Equal(t, "error: not an issuer", issue(t, h, issuerKey, 2, bob, "over18", "true").Log)
	assert.Equal(t, "error: nonce not above the last", setIssuer(t, h, 2, issuerAddr, true).Log)

	written(t, setIssuer(t, h, 4, issuerAddr, true))
	holds, _ = ask(t, h, 2, alice, "over18", "true")
	assert.True(t, holds)
}

// A replayed attestation is refused, also by the next writer: it was signed for
// another epoch, and the counters are logged with the attestations. Records
// logged in epoch 1 replay in epoch 2.
func TestReplayAfterHandover(t *testing.T) {
	t.Parallel()
	store := newStubStore(t)
	a := activated(t, store)
	written(t, setIssuer(t, a, 1, issuerAddr, true))
	ct := encrypt(t, issuePlain(issuerAddr, alice, "over18", "true"))
	msg := attestation(t, issuerKey, OPCommandIssue, 1, ct)
	written(t, direct(t, a, OPCommandIssue, msg))
	assert.Equal(t, "error: counter not above the last", direct(t, a, OPCommandIssue, msg).Log)

	seq, head := a.freeze(1)
	b := newHarness(t, store)
	res := b.activate(2, seq, head, store.url())
	require.Equal(t, uint8(1), res.Status, res.Log)
	assert.Equal(t, "error: not an issuer", direct(t, b, OPCommandIssue, msg).Log)
	resigned := attestationFor(t, issuerKey, OPCommandIssue, testChain, testContract, 2, 1, ct)
	assert.Equal(t, "error: counter not above the last", direct(t, b, OPCommandIssue, resigned).Log)
	holds, at := ask(t, b, 1, alice, "over18", "true")
	assert.True(t, holds)
	assert.Equal(t, seq, at)
	written(t, issue(t, b, issuerKey, 2, bob, "over18", "true"))
}

// An attestation lost at a handover, uncommitted, its counter with it, doesn't
// replay on the next writer; its issuer signs it again for the new epoch.
func TestLostIssueAfterHandover(t *testing.T) {
	t.Parallel()
	store := newStubStore(t)
	a := activated(t, store)
	seq, head := written(t, setIssuer(t, a, 1, issuerAddr, true))
	ct := encrypt(t, issuePlain(issuerAddr, alice, "over18", "true"))
	lost := attestation(t, issuerKey, OPCommandIssue, 1, ct)
	written(t, direct(t, a, OPCommandIssue, lost))

	// the next writer starts at the committed checkpoint, before the ISSUE
	b := newHarness(t, store)
	res := b.activate(2, seq, head, store.url())
	require.Equal(t, uint8(1), res.Status, res.Log)
	holds, _ := ask(t, b, 1, alice, "over18", "true")
	assert.False(t, holds)
	assert.Equal(t, "error: not an issuer", direct(t, b, OPCommandIssue, lost).Log)

	written(t, direct(t, b, OPCommandIssue, attestationFor(t, issuerKey, OPCommandIssue, testChain, testContract, 2, 1, ct)))
	holds, _ = ask(t, b, 2, alice, "over18", "true")
	assert.True(t, holds)
}

// An issuer can't sign another issuer's ciphertext as its own.
func TestHijackRefused(t *testing.T) {
	t.Parallel()
	store := newStubStore(t)
	h := activated(t, store)
	written(t, setIssuer(t, h, 1, issuerAddr, true))
	written(t, setIssuer(t, h, 2, otherIssuer, true))
	for name, ct := range map[string][]byte{
		"issue":  encrypt(t, issuePlain(issuerAddr, alice, "over18", "true")),
		"revoke": encrypt(t, revokePlain(issuerAddr, alice, "over18")),
	} {
		cmd := OPCommandIssue
		if name == "revoke" {
			cmd = OPCommandRevoke
		}
		res := direct(t, h, cmd, attestation(t, otherKey, cmd, 1, ct))
		assert.Equal(t, "error: not decryptable", res.Log, name)
	}
	written(t, issue(t, h, otherKey, 1, alice, "over18", "true"))
}

func TestAttestRefusals(t *testing.T) {
	t.Parallel()
	store := newStubStore(t)
	h := newHarness(t, store)
	ct := encrypt(t, issuePlain(issuerAddr, alice, "over18", "true"))
	assert.Equal(t, "error: not active", direct(t, h, OPCommandIssue, attestation(t, issuerKey, OPCommandIssue, 1, ct)).Log)
	res := h.send(OPTypeAttest, OPCommandAsk, askPayload(t, 1, alice, "over18", "true"))
	assert.Equal(t, "error: not active", res.Log)
	require.Equal(t, uint8(1), h.activate(1, 0, common.Hash{}, store.url()).Status)

	assert.Equal(t, "error: not an issuer", direct(t, h, OPCommandIssue, attestation(t, issuerKey, OPCommandIssue, 1, ct)).Log)
	written(t, setIssuer(t, h, 1, issuerAddr, true))

	tampered := append([]byte{}, ct...)
	tampered[len(tampered)-1] ^= 1
	for name, tc := range map[string]struct {
		cmd op.Command
		msg []byte
		log string
	}{
		"stranger":        {OPCommandIssue, attestation(t, otherKey, OPCommandIssue, 1, ct), "error: not an issuer"},
		"anotherContract": {OPCommandIssue, attestationFor(t, issuerKey, OPCommandIssue, testChain, common.Address{1}, 1, 1, ct), "error: not an issuer"},
		"anotherChain":    {OPCommandIssue, attestationFor(t, issuerKey, OPCommandIssue, big.NewInt(14), testContract, 1, 1, ct), "error: not an issuer"},
		"anotherEpoch":    {OPCommandIssue, attestationFor(t, issuerKey, OPCommandIssue, testChain, testContract, 2, 1, ct), "error: not an issuer"},
		"signedAsRevoke":  {OPCommandIssue, attestation(t, issuerKey, OPCommandRevoke, 1, ct), "error: not an issuer"},
		"issueAsRevoke":   {OPCommandRevoke, attestation(t, issuerKey, OPCommandRevoke, 1, ct), "error: not decryptable"},
		"tampered":        {OPCommandIssue, attestation(t, issuerKey, OPCommandIssue, 1, tampered), "error: not decryptable"},
		"unknownField":    {OPCommandIssue, attestation(t, issuerKey, OPCommandIssue, 1, encrypt(t, `{"tag":"ATTEST_ISSUE_V1","issuer":"`+issuerAddr.Hex()+`","subject":"`+alice.Hex()+`","name":"a","value":"b","x":1}`)), "error: not decryptable"},
		"noIssuer":        {OPCommandIssue, attestation(t, issuerKey, OPCommandIssue, 1, encrypt(t, issuePlain(common.Address{}, alice, "a", "b"))), "error: not decryptable"},
		"noSubject":       {OPCommandIssue, attestation(t, issuerKey, OPCommandIssue, 1, encrypt(t, issuePlain(issuerAddr, common.Address{}, "a", "b"))), "error: not decryptable"},
		"emptyValue":      {OPCommandIssue, attestation(t, issuerKey, OPCommandIssue, 1, encrypt(t, issuePlain(issuerAddr, alice, "a", ""))), "error: not decryptable"},
		"counterZero":     {OPCommandIssue, attestation(t, issuerKey, OPCommandIssue, 0, ct), "error: invalid payload"},
		"notJSON":         {OPCommandIssue, []byte("0x00"), "error: invalid payload"},
		"shortSignature":  {OPCommandIssue, []byte(`{"counter":1,"ciphertext":"0x00","signature":"0x00"}`), "error: not an issuer"},
		"largeCiphertext": {OPCommandIssue, attestation(t, issuerKey, OPCommandIssue, 1, make([]byte, maxCiphertext+1)), "error: invalid payload"},
		"revokeNothing":   {OPCommandRevoke, attestation(t, issuerKey, OPCommandRevoke, 1, encrypt(t, revokePlain(issuerAddr, alice, "over18"))), "error: not attested by this issuer"},
	} {
		res := direct(t, h, tc.cmd, tc.msg)
		assert.Equal(t, uint8(0), res.Status, name)
		assert.Equal(t, tc.log, res.Log, name)
	}

	// none of them used the counter
	written(t, direct(t, h, OPCommandIssue, attestation(t, issuerKey, OPCommandIssue, 1, ct)))

	for name, payload := range map[string][]byte{
		"requestZero": askPayload(t, 0, alice, "a", "b"),
		"trailing":    append(askPayload(t, 1, alice, "a", "b"), 0),
	} {
		res := h.send(OPTypeAttest, OPCommandAsk, payload)
		assert.Equal(t, "error: invalid payload", res.Log, name)
	}
	assert.Equal(t, "error: invalid payload", setIssuer(t, h, 0, issuerAddr, true).Log)
	assert.Equal(t, "error: invalid payload", setIssuer(t, h, 2, common.Address{}, true).Log)
}

func TestApplyRefusesMalformed(t *testing.T) {
	t.Parallel()
	d, err := openDB(t.Context())
	require.NoError(t, err)
	for name, o := range map[string]operation{
		"kind":            {Kind: tag("OTHER"), Issuer: issuerAddr, Number: 1},
		"noIssuer":        {Kind: kindSetIssuer, Number: 1},
		"numberZero":      {Kind: kindSetIssuer, Issuer: issuerAddr},
		"numberHigh":      {Kind: kindSetIssuer, Issuer: issuerAddr, Number: maxNumber + 1},
		"setWithSubject":  {Kind: kindSetIssuer, Issuer: issuerAddr, Number: 1, Subject: alice},
		"issueAllowed":    {Kind: kindIssue, Issuer: issuerAddr, Number: 1, Allowed: true, Subject: alice, Name: "a", Value: "b"},
		"issueNoValue":    {Kind: kindIssue, Issuer: issuerAddr, Number: 1, Subject: alice, Name: "a"},
		"revokeWithValue": {Kind: kindRevoke, Issuer: issuerAddr, Number: 1, Subject: alice, Name: "a", Value: "b"},
	} {
		b, err := o.pack()
		require.NoError(t, err)
		_, err = d.Apply(t.Context(), b)
		assert.EqualError(t, err, "invalid operation", name)
	}
	_, err = d.Apply(t.Context(), hexutil.MustDecode("0x00"))
	assert.EqualError(t, err, "invalid operation")
}

// A write cancelled after Apply stays staged until persist rolls it back, and the
// in-memory database lives on: discarding the connection would empty it.
func TestDBSurvivesCancelledWrite(t *testing.T) {
	t.Parallel()
	d, err := openDB(t.Context())
	require.NoError(t, err)
	op, err := operation{Kind: kindSetIssuer, Issuer: issuerAddr, Number: 1, Allowed: true}.pack()
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	ch, err := d.Apply(ctx, op)
	require.NoError(t, err)
	cancel()
	// no background rollback: the explicit one finds the tx open
	require.NoError(t, ch.Rollback())
	is, err := issuerOf(t.Context(), d.conn, issuerAddr)
	require.NoError(t, err)
	assert.Equal(t, issuer{}, is)

	ch, err = d.Apply(t.Context(), op)
	require.NoError(t, err)
	require.NoError(t, ch.Commit())
	is, err = issuerOf(t.Context(), d.conn, issuerAddr)
	require.NoError(t, err)
	assert.Equal(t, issuer{allowed: true, nonce: 1}, is)
}

// Nothing in plaintext reaches the disk: the database and its temporary storage are in memory.
func TestDBInMemory(t *testing.T) {
	t.Parallel()
	d, err := openDB(t.Context())
	require.NoError(t, err)
	var store int
	require.NoError(t, d.conn.QueryRowContext(t.Context(), `PRAGMA temp_store`).Scan(&store))
	assert.Equal(t, 2, store, "MEMORY")
	var seq int
	var name, file string
	require.NoError(t, d.conn.QueryRowContext(t.Context(), `PRAGMA database_list`).Scan(&seq, &name, &file))
	assert.Empty(t, file, "no file")
}
