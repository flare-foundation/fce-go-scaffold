package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/flare-foundation/fce-go-scaffold/pkg/persist"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// plaintext is a seal's plaintext for the test deployment, with edit applied to its fields.
func plaintext(owner common.Address, msg string, edit ...func(map[string]any)) string {
	m := map[string]any{"tag": sealTag, "chainId": testChain, "contract": testContract, "owner": owner, "message": msg}
	for _, e := range edit {
		e(m)
	}
	b, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// with sets a plaintext field; a nil v drops it.
func with(key string, v any) func(map[string]any) {
	return func(m map[string]any) {
		if v == nil {
			delete(m, key)
			return
		}
		m[key] = v
	}
}

func sealPayload(t *testing.T, id uint64, owner common.Address, ct []byte) []byte {
	t.Helper()
	b, err := sealArgs.Pack(id, owner, ct)
	require.NoError(t, err)
	return b
}

func releasePayload(t *testing.T, id uint64) []byte {
	t.Helper()
	b, err := releaseArgs.Pack(id)
	require.NoError(t, err)
	return b
}

// seal seals msg as owner's capsule id and returns the checkpoint it answers.
func seal(t *testing.T, h *harness, id uint64, owner common.Address, msg string) (uint64, common.Hash) {
	t.Helper()
	res := h.done(OPTypeCapsule, OPCommandSeal, sealPayload(t, id, owner, encrypt(t, plaintext(owner, msg))))
	require.Equal(t, uint8(1), res.Status, res.Log)
	v, err := writeArgs.Unpack(res.Data)
	require.NoError(t, err)
	answer, err := sealAnswerArgs.Unpack(as[[]byte](t, v[0]))
	require.NoError(t, err)
	assert.Equal(t, id, answer[0])
	return checkpoint(t, as[uint64](t, v[1]), as[uint64](t, v[2]), as[[32]byte](t, v[3]), as[[]byte](t, v[4]))
}

// released releases capsule id and returns its owner and message, or the refusal.
func released(t *testing.T, h *harness, id uint64) (common.Address, string, string) {
	t.Helper()
	res := h.send(OPTypeCapsule, OPCommandRelease, releasePayload(t, id))
	if res.Status != 1 {
		return common.Address{}, "", res.Log
	}
	v, err := releaseAnswerArgs.Unpack(res.Data)
	require.NoError(t, err)
	assert.Equal(t, id, v[0])
	return as[common.Address](t, v[1]), as[string](t, v[2]), ""
}

func TestSealRelease(t *testing.T) {
	t.Parallel()
	store := newStubStore(t)
	h := newHarness(t, store)
	require.Equal(t, uint8(1), h.activate(1, 0, common.Hash{}, store.url()).Status)

	seq, _ := seal(t, h, 1, alice, "the key is under the third stone")
	assert.Equal(t, uint64(1), seq)
	seq, _ = seal(t, h, 2, bob, "")
	assert.Equal(t, uint64(2), seq)

	owner, msg, refusal := released(t, h, 1)
	assert.Empty(t, refusal)
	assert.Equal(t, alice, owner)
	assert.Equal(t, "the key is under the third stone", msg)
	// a read: released as often as asked
	_, msg, _ = released(t, h, 1)
	assert.Equal(t, "the key is under the third stone", msg)
	owner, msg, _ = released(t, h, 2)
	assert.Equal(t, bob, owner)
	assert.Empty(t, msg)

	// whatever JSON escapes comes back as sealed
	odd := "line\nquote\" tab\t nul\x00 é ☃"
	seal(t, h, 3, alice, odd)
	_, msg, _ = released(t, h, 3)
	assert.Equal(t, odd, msg)

	_, _, refusal = released(t, h, 4)
	assert.Equal(t, "error: no such capsule", refusal)
}

// The next TEE reads the capsules back up to the committed checkpoint; a seal
// after it is lost.
func TestHandover(t *testing.T) {
	t.Parallel()
	store := newStubStore(t)
	a := newHarness(t, store)
	require.Equal(t, uint8(1), a.activate(1, 0, common.Hash{}, store.url()).Status)
	seal(t, a, 1, alice, "first")
	seq, head := seal(t, a, 2, bob, "second")
	seal(t, a, 3, alice, "never committed")

	b := newHarness(t, store)
	res := b.activate(2, seq, head, store.url())
	require.Equal(t, uint8(1), res.Status, res.Log)
	_, msg, _ := released(t, b, 2)
	assert.Equal(t, "second", msg)
	_, _, refusal := released(t, b, 3)
	assert.Equal(t, "error: no such capsule", refusal)

	// the new writer goes on from there: capsule 3 is free again
	seq, head = seal(t, b, 3, bob, "third")
	assert.Equal(t, uint64(3), seq)

	// and the one after it, through a freeze, reads both epochs
	fseq, fhead := b.freeze(2)
	assert.Equal(t, seq, fseq)
	assert.Equal(t, head, fhead)
	c := newHarness(t, store)
	res = c.activate(3, fseq, fhead, store.url())
	require.Equal(t, uint8(1), res.Status, res.Log)
	for id, want := range map[uint64]string{1: "first", 2: "second", 3: "third"} {
		_, msg, refusal := released(t, c, id)
		assert.Empty(t, refusal)
		assert.Equal(t, want, msg)
	}
}

// A freeze answers the same checkpoint every time, and ends the epoch's writes.
func TestFrozen(t *testing.T) {
	t.Parallel()
	store := newStubStore(t)
	h := newHarness(t, store)
	require.Equal(t, uint8(1), h.activate(1, 0, common.Hash{}, store.url()).Status)
	seq, head := seal(t, h, 1, alice, "m")

	fseq, fhead := h.freeze(1)
	assert.Equal(t, seq, fseq)
	assert.Equal(t, head, fhead)
	fseq, fhead = h.freeze(1)
	assert.Equal(t, seq, fseq)
	assert.Equal(t, head, fhead)

	res := h.done(OPTypeCapsule, OPCommandSeal, sealPayload(t, 2, alice, encrypt(t, plaintext(alice, "late"))))
	assert.Equal(t, "error: frozen", res.Log)
	_, msg, _ := released(t, h, 1)
	assert.Equal(t, "m", msg)
}

func TestSealRefusals(t *testing.T) {
	t.Parallel()
	store := newStubStore(t)
	h := newHarness(t, store)

	ct := encrypt(t, plaintext(alice, "m"))
	res := h.send(OPTypeCapsule, OPCommandSeal, sealPayload(t, 1, alice, ct))
	assert.Equal(t, "error: not active", res.Log)
	require.Equal(t, uint8(1), h.activate(1, 0, common.Hash{}, store.url()).Status)

	tampered := append([]byte{}, ct...)
	tampered[len(tampered)-1] ^= 1
	for name, tc := range map[string]struct {
		payload []byte
		log     string
	}{
		"copied":          {sealPayload(t, 1, bob, ct), "error: not the owner's"},
		"tampered":        {sealPayload(t, 1, alice, tampered), "error: not decryptable"},
		"anotherTag":      {sealPayload(t, 1, alice, encrypt(t, plaintext(alice, "m", with("tag", "AUCTION_BID_V1")))), "error: not decryptable"},
		"anotherChain":    {sealPayload(t, 1, alice, encrypt(t, plaintext(alice, "m", with("chainId", 14)))), "error: not decryptable"},
		"anotherContract": {sealPayload(t, 1, alice, encrypt(t, plaintext(alice, "m", with("contract", bob)))), "error: not decryptable"},
		"noChain":         {sealPayload(t, 1, alice, encrypt(t, plaintext(alice, "m", with("chainId", nil)))), "error: not decryptable"},
		"noContract":      {sealPayload(t, 1, alice, encrypt(t, plaintext(alice, "m", with("contract", nil)))), "error: not decryptable"},
		"unknownKey":      {sealPayload(t, 1, alice, encrypt(t, plaintext(alice, "m", with("x", 1)))), "error: not decryptable"},
		"tooLong":         {sealPayload(t, 1, alice, encrypt(t, plaintext(alice, strings.Repeat("a", MaxMessage+1)))), "error: not decryptable"},
		"idZero":          {sealPayload(t, 0, alice, ct), "error: invalid payload"},
		"trailing":        {append(sealPayload(t, 1, alice, ct), 0), "error: invalid payload"},
		"ciphertext":      {sealPayload(t, 1, alice, make([]byte, maxCiphertext+1)), "error: invalid payload"},
	} {
		res := h.send(OPTypeCapsule, OPCommandSeal, tc.payload)
		assert.Equal(t, uint8(0), res.Status, name)
		assert.Equal(t, tc.log, res.Log, name)
	}
	assert.Empty(t, store.blobs, "nothing refused is stored")

	// the longest message fits
	seal(t, h, 1, alice, strings.Repeat("a", MaxMessage))
	res = h.done(OPTypeCapsule, OPCommandSeal, sealPayload(t, 1, alice, ct))
	assert.Equal(t, "error: already sealed", res.Log)
}

// A seal the store doesn't take changes nothing; sent again, it goes through.
func TestSealStoreDown(t *testing.T) {
	t.Parallel()
	store := newStubStore(t)
	h := newHarness(t, store)
	require.Equal(t, uint8(1), h.activate(1, 0, common.Hash{}, store.url()).Status)

	store.mu.Lock()
	store.failPut = true
	store.mu.Unlock()
	payload := sealPayload(t, 1, alice, encrypt(t, plaintext(alice, "m")))
	res := h.done(OPTypeCapsule, OPCommandSeal, payload)
	assert.Equal(t, "error: store unavailable", res.Log)
	_, _, refusal := released(t, h, 1)
	assert.Equal(t, "error: no such capsule", refusal)

	store.mu.Lock()
	store.failPut = false
	store.mu.Unlock()
	res = h.done(OPTypeCapsule, OPCommandSeal, payload)
	assert.Equal(t, uint8(1), res.Status, res.Log)
	_, msg, _ := released(t, h, 1)
	assert.Equal(t, "m", msg)
}

func TestApplyRefusesMalformed(t *testing.T) {
	t.Parallel()
	d, err := openDB(t.Context())
	require.NoError(t, err)
	good, err := opArgs.Pack(sealKind, uint64(1), alice, "m")
	require.NoError(t, err)
	for name, op := range map[string][]byte{
		"empty":    nil,
		"trailing": append(good, 0),
		"kind":     must(opArgs.Pack(common.Hash{1}, uint64(1), alice, "m")),
		"idZero":   must(opArgs.Pack(sealKind, uint64(0), alice, "m")),
		"idHigh":   must(opArgs.Pack(sealKind, uint64(1)<<63, alice, "m")),
	} {
		_, err := d.Apply(t.Context(), op)
		assert.EqualError(t, err, "invalid operation", name)
	}
	ch, err := d.Apply(t.Context(), good)
	require.NoError(t, err)
	require.NoError(t, ch.Rollback())
	_, _, err = d.capsule(t.Context(), 1)
	require.ErrorIs(t, err, errNoCapsule, "rolled back")
}

// A write cancelled after Apply rolls back, and the in-memory database lives on:
// discarding the connection would empty it.
func TestDBSurvivesCancelledWrite(t *testing.T) {
	t.Parallel()
	d, err := openDB(t.Context())
	require.NoError(t, err)
	first, err := opArgs.Pack(sealKind, uint64(1), alice, "first")
	require.NoError(t, err)
	second, err := opArgs.Pack(sealKind, uint64(2), bob, "second")
	require.NoError(t, err)
	ch, err := d.Apply(t.Context(), first)
	require.NoError(t, err)
	require.NoError(t, ch.Commit())

	ctx, cancel := context.WithCancel(t.Context())
	_, err = d.Apply(ctx, second)
	require.NoError(t, err)
	cancel()
	// database/sql rolls back once ctx ends, in the background
	require.Eventually(t, func() bool {
		_, _, err := d.capsule(t.Context(), 2)
		return err != nil
	}, 5*time.Second, 5*time.Millisecond)
	_, _, err = d.capsule(t.Context(), 2)
	require.ErrorIs(t, err, errNoCapsule)

	owner, msg, err := d.capsule(t.Context(), 1)
	require.NoError(t, err)
	assert.Equal(t, alice, owner)
	assert.Equal(t, "first", msg)
	ch, err = d.Apply(t.Context(), second)
	require.NoError(t, err)
	require.NoError(t, ch.Commit())
	_, msg, err = d.capsule(t.Context(), 2)
	require.NoError(t, err)
	assert.Equal(t, "second", msg)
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

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

var _ persist.Machine = &db{}
