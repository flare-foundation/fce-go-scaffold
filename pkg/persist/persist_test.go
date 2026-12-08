package persist

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/accounts"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/flare-foundation/fce-go-scaffold/internal/fakenode"
	"github.com/flare-foundation/fce-go-scaffold/pkg/extension"
	"github.com/flare-foundation/fce-go-scaffold/pkg/node"
	"github.com/flare-foundation/go-flare-common/pkg/tee/instruction"
	"github.com/flare-foundation/go-flare-common/pkg/tee/structs/wallet"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	testChain    = big.NewInt(114)
	testContract = common.HexToAddress("0x00000000000000000000000000000000c0ffee01")
)

// kv is a Machine of "key=value" operations; "refuse" is refused.
type kv struct {
	mu sync.Mutex
	m  map[string]string
}

func newKV() *kv { return &kv{m: map[string]string{}} }

func (s *kv) Apply(_ context.Context, op []byte) (Change, error) {
	k, v, ok := strings.Cut(string(op), "=")
	if !ok || k == "" {
		return nil, errors.New("refused")
	}
	return &kvChange{s: s, k: k, v: v}, nil
}

func (s *kv) Reset(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m = map[string]string{}
	return nil
}

func (s *kv) snapshot() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.m)
}

type kvChange struct {
	s    *kv
	k, v string
}

func (c *kvChange) Commit() error {
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	c.s.m[c.k] = c.v
	return nil
}

func (c *kvChange) Rollback() error { return nil }

// stubStore serves the store protocol over TLS from a map; serve, when set,
// replaces what GET answers.
type stubStore struct {
	*httptest.Server

	mu      sync.Mutex
	blobs   map[string][]byte
	failPut bool
	serve   func(id string, blob []byte) (int, []byte)
}

func newStubStore(t *testing.T) *stubStore {
	t.Helper()
	s := &stubStore{blobs: map[string][]byte{}}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.Close)
	return s
}

func (s *stubStore) handle(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/log/")
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.Method {
	case http.MethodPut:
		b, err := io.ReadAll(r.Body)
		if err != nil || s.failPut {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		s.blobs[id] = b
		w.WriteHeader(http.StatusCreated)
	case http.MethodGet:
		b, ok := s.blobs[id]
		status := http.StatusOK
		if !ok {
			status = http.StatusNotFound
		}
		if s.serve != nil {
			status, b = s.serve(id, b)
		}
		w.WriteHeader(status)
		w.Write(b) //nolint:errcheck,gosec // test server
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *stubStore) url() string { return s.URL + "/log" }

func (s *stubStore) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.blobs)
}

// signPort serves a fake sign port and returns a client for it.
func signPort(t *testing.T) *node.Client {
	t.Helper()
	srv := httptest.NewServer(fakenode.New())
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)
	return node.New(port)
}

func newLog(t *testing.T, keys Keys, m Machine, s *stubStore) *Log {
	t.Helper()
	return New(keys, m, WithTransport(s.Client().Transport))
}

func activatePayload(t *testing.T, pos Position, storeURL string) []byte {
	t.Helper()
	b, err := activateArgs.Pack(testChain, testContract, pos.Epoch, pos.Seq, pos.Head, fakenode.WalletID(), fakenode.WalletKeyID, storeURL)
	require.NoError(t, err)
	return b
}

// activate sends ACTIVATE and runs its restore, if any.
func activate(t *testing.T, l *Log, pos Position, storeURL string) error {
	t.Helper()
	ctx := context.Background()
	_, run, err := l.activate(ctx, &instruction.DataFixed{OriginalMessage: activatePayload(t, pos, storeURL)})
	if err != nil || run == nil {
		return err
	}
	_, err = run(ctx, nil)
	return err
}

func write(t *testing.T, l *Log, ops ...string) Checkpoint {
	t.Helper()
	var cp Checkpoint
	for _, op := range ops {
		var err error
		cp, err = l.Write(context.Background(), []byte(op))
		require.NoError(t, err)
	}
	return cp
}

func freezeLog(t *testing.T, l *Log, epoch uint64) ([]byte, error) {
	t.Helper()
	b, err := freezeArgs.Pack(epoch)
	require.NoError(t, err)
	out, _, err := l.freeze(context.Background(), &instruction.DataFixed{OriginalMessage: b})
	return out, err
}

// checkpointSigner recovers who signed cp, as the contract's commit does.
func checkpointSigner(t *testing.T, cp Checkpoint) common.Address {
	t.Helper()
	msg, err := checkpointMessage(Deployment{ChainID: testChain, Contract: testContract}, cp.Position)
	require.NoError(t, err)
	sig := bytes.Clone(cp.Signature)
	require.Contains(t, []byte{27, 28}, sig[crypto.RecoveryIDOffset])
	sig[crypto.RecoveryIDOffset] -= 27
	pub, err := crypto.SigToPub(accounts.TextHash(crypto.Keccak256(msg)), sig)
	require.NoError(t, err)
	return crypto.PubkeyToAddress(*pub)
}

// A second TEE holding the wallet key reads the log back from the committed
// checkpoint, replays it, and writes on in its own epoch.
func TestRestoreOnAnotherTEE(t *testing.T) {
	t.Parallel()
	store, keys := newStubStore(t), signPort(t)
	a := newKV()
	la := newLog(t, keys, a, store)
	require.NoError(t, activate(t, la, Position{Epoch: 1}, store.url()))
	cp := write(t, la, "a=1", "b=2")
	assert.Equal(t, uint64(1), cp.Epoch)
	assert.Equal(t, uint64(2), cp.Seq)
	assert.Equal(t, fakenode.Address(), checkpointSigner(t, cp))

	b := newKV()
	lb := newLog(t, keys, b, store)
	require.NoError(t, activate(t, lb, Position{Epoch: 2, Seq: cp.Seq, Head: cp.Head}, store.url()))
	assert.Equal(t, map[string]string{"a": "1", "b": "2"}, b.snapshot())

	next := write(t, lb, "c=3")
	assert.Equal(t, Position{Epoch: 2, Seq: 3, Head: next.Head}, next.Position)
	assert.Equal(t, map[string]string{"a": "1", "b": "2", "c": "3"}, b.snapshot())

	// and a third replays records of both epochs
	c := newKV()
	require.NoError(t, activate(t, newLog(t, keys, c, store), Position{Epoch: 3, Seq: 3, Head: next.Head}, store.url()))
	assert.Equal(t, b.snapshot(), c.snapshot())
}

// Writes after the committed checkpoint are lost on a failover: the new TEE
// replays up to it only.
func TestUncommittedTailDropped(t *testing.T) {
	t.Parallel()
	store, keys := newStubStore(t), signPort(t)
	la := newLog(t, keys, newKV(), store)
	require.NoError(t, activate(t, la, Position{Epoch: 1}, store.url()))
	committed := write(t, la, "a=1", "b=2")
	write(t, la, "c=3")

	b := newKV()
	require.NoError(t, activate(t, newLog(t, keys, b, store), Position{Epoch: 2, Seq: committed.Seq, Head: committed.Head}, store.url()))
	assert.Equal(t, map[string]string{"a": "1", "b": "2"}, b.snapshot())
}

// A restore that can't check every record fails closed: the state stays empty,
// writes are refused, and a newer activation can try again.
func TestRestoreFailsClosed(t *testing.T) {
	t.Parallel()
	keys := signPort(t)
	setup := func(t *testing.T) (*stubStore, Checkpoint) {
		t.Helper()
		store := newStubStore(t)
		la := newLog(t, keys, newKV(), store)
		require.NoError(t, activate(t, la, Position{Epoch: 1}, store.url()))
		return store, write(t, la, "a=1", "b=2", "c=3")
	}
	forged := func(t *testing.T) []byte {
		t.Helper()
		key := make([]byte, 32)
		_, err := rand.Read(key)
		require.NoError(t, err)
		blob, err := seal(key, Deployment{ChainID: testChain, Contract: testContract}, 1, 1, common.Hash{}, []byte("x=forged"))
		require.NoError(t, err)
		return blob
	}

	for name, tc := range map[string]struct {
		tamper func(t *testing.T, s *stubStore, cp Checkpoint) Position
	}{
		"record missing": {func(_ *testing.T, s *stubStore, cp Checkpoint) Position {
			s.serve = func(string, []byte) (int, []byte) { return http.StatusNotFound, nil }
			return cp.Position
		}},
		"record altered": {func(_ *testing.T, s *stubStore, cp Checkpoint) Position {
			s.serve = func(_ string, b []byte) (int, []byte) {
				b = bytes.Clone(b)
				b[len(b)-1] ^= 1
				return http.StatusOK, b
			}
			return cp.Position
		}},
		"head of another length": {func(_ *testing.T, _ *stubStore, cp Checkpoint) Position {
			return Position{Seq: cp.Seq + 1, Head: cp.Head}
		}},
		"record not written with the wallet key": {func(t *testing.T, s *stubStore, _ Checkpoint) Position {
			t.Helper()
			blob := forged(t)
			id := crypto.Keccak256Hash(blob)
			s.blobs[id.Hex()] = blob
			return Position{Seq: 1, Head: id}
		}},
		"redirected": {func(_ *testing.T, s *stubStore, cp Checkpoint) Position {
			s.serve = func(string, []byte) (int, []byte) { return http.StatusFound, nil }
			return cp.Position
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store, cp := setup(t)
			store.mu.Lock()
			target := tc.tamper(t, store, cp)
			store.mu.Unlock()
			target.Epoch = 2

			b := newKV()
			lb := newLog(t, keys, b, store)
			err := activate(t, lb, target, store.url())
			require.Error(t, err)
			assert.Equal(t, "restore failed", err.Error())
			assert.Empty(t, b.snapshot())
			_, err = lb.Write(context.Background(), []byte("d=4"))
			assert.Equal(t, "not active", err.Error())

			// a newer activation from the real checkpoint succeeds
			store.mu.Lock()
			store.serve = nil
			store.mu.Unlock()
			require.NoError(t, activate(t, lb, Position{Epoch: 3, Seq: cp.Seq, Head: cp.Head}, store.url()))
			assert.Equal(t, map[string]string{"a": "1", "b": "2", "c": "3"}, b.snapshot())
		})
	}
}

func TestActivateRefusals(t *testing.T) {
	t.Parallel()
	store, keys := newStubStore(t), signPort(t)
	l := newLog(t, keys, newKV(), store)
	require.NoError(t, activate(t, l, Position{Epoch: 1}, store.url()))

	for name, tc := range map[string]struct {
		pos  Position
		url  string
		want string
	}{
		"same epoch":       {Position{Epoch: 1}, store.url(), "epoch not above the current"},
		"epoch 0":          {Position{}, store.url(), "invalid payload"},
		"seq without head": {Position{Epoch: 5, Seq: 1}, store.url(), "invalid payload"},
		"head without seq": {Position{Epoch: 5, Head: common.Hash{1}}, store.url(), "invalid payload"},
		"plain http":       {Position{Epoch: 5}, "http://store.example/log", "invalid store URL"},
		"no host":          {Position{Epoch: 5}, "https:///log", "invalid store URL"},
		"a query":          {Position{Epoch: 5}, "https://store.example/log?x=1", "invalid store URL"},
		"user info":        {Position{Epoch: 5}, "https://u:p@store.example/log", "invalid store URL"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := activate(t, l, tc.pos, tc.url)
			require.Error(t, err)
			assert.Equal(t, tc.want, err.Error())
		})
	}
}

func TestActivateKeyChecks(t *testing.T) {
	t.Parallel()
	store, keys := newStubStore(t), signPort(t)
	for name, tc := range map[string]struct {
		keys Keys
		want string
	}{
		"key not held":          {missingKey{keys}, "storage key not on this TEE"},
		"not an EVM key":        {otherKeyType{keys}, "not an EVM signing key"},
		"randomized signatures": {randomSigner{keys}, "wallet signatures not deterministic"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := activate(t, newLog(t, tc.keys, newKV(), store), Position{Epoch: 1}, store.url())
			require.Error(t, err)
			assert.Equal(t, tc.want, err.Error())
		})
	}
}

type missingKey struct{ *node.Client }

func (missingKey) KeyInfo(context.Context, common.Hash, uint64) (*wallet.IWalletKeyManagerKeyExistence, error) {
	return nil, node.ErrNotFound
}

type otherKeyType struct{ *node.Client }

func (k otherKeyType) KeyInfo(ctx context.Context, w common.Hash, id uint64) (*wallet.IWalletKeyManagerKeyExistence, error) {
	info, err := k.Client.KeyInfo(ctx, w, id)
	if err != nil {
		return nil, err
	}
	info.SigningAlgo = tag("sha512half-secp256k1-ecdsa")
	return info, nil
}

type randomSigner struct{ *node.Client }

func (randomSigner) SignWallet(context.Context, common.Hash, uint64, []byte) ([]byte, error) {
	sig := make([]byte, crypto.SignatureLength)
	_, err := rand.Read(sig)
	return sig, err
}

// Freezing ends the epoch's writes for good; reads go on, and a newer
// activation of the same TEE, at the same position, keeps its state.
func TestFreeze(t *testing.T) {
	t.Parallel()
	store, keys := newStubStore(t), signPort(t)
	m := newKV()
	l := newLog(t, keys, m, store)
	require.NoError(t, activate(t, l, Position{Epoch: 1}, store.url()))
	cp := write(t, l, "a=1")

	_, err := freezeLog(t, l, 2)
	assert.Equal(t, "not the current epoch", err.Error())

	out, err := freezeLog(t, l, 1)
	require.NoError(t, err)
	again, err := freezeLog(t, l, 1)
	require.NoError(t, err)
	assert.Equal(t, out, again, "the same answer every time")
	want, err := checkpointArgs.Pack(cp.Epoch, cp.Seq, cp.Head, cp.Signature)
	require.NoError(t, err)
	assert.Equal(t, want, out, "the last write's checkpoint")

	_, err = l.Write(context.Background(), []byte("b=2"))
	assert.Equal(t, "frozen", err.Error())
	require.NoError(t, l.Read(t.Context(), func(pos Position) error {
		assert.Equal(t, cp.Position, pos)
		return nil
	}))

	require.NoError(t, activate(t, l, Position{Epoch: 2, Seq: cp.Seq, Head: cp.Head}, store.url()))
	assert.Equal(t, map[string]string{"a": "1"}, m.snapshot())
	assert.Equal(t, uint64(2), write(t, l, "b=2").Epoch)
}

// A refused or failed write changes nothing: not the state, not the position.
func TestWriteChangesNothingOnFailure(t *testing.T) {
	t.Parallel()
	store, keys := newStubStore(t), signPort(t)
	m := newKV()
	l := newLog(t, keys, m, store)

	_, err := l.Write(context.Background(), []byte("a=1"))
	assert.Equal(t, "not active", err.Error())

	require.NoError(t, activate(t, l, Position{Epoch: 1}, store.url()))
	cp := write(t, l, "a=1")

	_, err = l.Write(context.Background(), []byte("refuse"))
	require.Error(t, err)

	store.mu.Lock()
	store.failPut = true
	store.mu.Unlock()
	_, err = l.Write(context.Background(), []byte("b=2"))
	assert.Equal(t, "store unavailable", err.Error())

	assert.Equal(t, map[string]string{"a": "1"}, m.snapshot())
	require.NoError(t, l.Read(t.Context(), func(pos Position) error {
		assert.Equal(t, cp.Position, pos)
		return nil
	}))
	assert.Equal(t, 1, store.count())
}

// The data key is pinned for the fake sign port's wallet key: a change in its
// derivation, here or in the wallet signing, would make every stored log unreadable.
func TestDataKeyPinned(t *testing.T) {
	t.Parallel()
	dep := Deployment{ChainID: testChain, Contract: testContract, WalletID: fakenode.WalletID(), KeyID: fakenode.WalletKeyID}
	k, err := dataKey(context.Background(), signPort(t), dep, 1)
	require.NoError(t, err)
	assert.Equal(t, "0xf537317a63644299059770f92b68695133cbb0448aa3d180d62fb4f7659bfe0d", hexutil.Encode(k))
}

// runActivate sends ACTIVATE and returns its restore, if any, without running it.
func runActivate(t *testing.T, l *Log, pos Position, storeURL string) (extension.Run, error) {
	t.Helper()
	_, run, err := l.activate(context.Background(), &instruction.DataFixed{OriginalMessage: activatePayload(t, pos, storeURL)})
	return run, err
}

type panicky struct{ *kv }

func (p panicky) Apply(ctx context.Context, op []byte) (Change, error) {
	if string(op) == "boom=1" {
		panic("replay bug")
	}
	return p.kv.Apply(ctx, op)
}

// A restore that never ends, panics, or is cut short leaves the TEE inactive,
// its state emptied, and a newer activation takes it.
func TestRestoreNeverWedges(t *testing.T) {
	t.Parallel()
	keys := signPort(t)
	setup := func(t *testing.T, ops ...string) (*stubStore, Checkpoint) {
		t.Helper()
		store := newStubStore(t)
		la := newLog(t, keys, newKV(), store)
		require.NoError(t, activate(t, la, Position{Epoch: 1}, store.url()))
		return store, write(t, la, ops...)
	}

	t.Run("restore never started", func(t *testing.T) {
		t.Parallel()
		store, cp := setup(t, "a=1")
		b := newKV()
		lb := newLog(t, keys, b, store)
		dropped, err := runActivate(t, lb, Position{Epoch: 2, Seq: cp.Seq, Head: cp.Head}, store.url())
		require.NoError(t, err)
		require.NotNil(t, dropped)

		require.NoError(t, activate(t, lb, Position{Epoch: 3, Seq: cp.Seq, Head: cp.Head}, store.url()))
		assert.Equal(t, map[string]string{"a": "1"}, b.snapshot())
		// started late, the dropped one changes nothing
		_, err = dropped(context.Background(), nil)
		require.ErrorIs(t, err, errSuperseded)
		cp2 := write(t, lb, "b=2")
		assert.Equal(t, uint64(3), cp2.Epoch)
	})

	t.Run("restore running", func(t *testing.T) {
		t.Parallel()
		store, cp := setup(t, "a=1", "b=2")
		release := make(chan struct{})
		store.mu.Lock()
		store.serve = func(_ string, b []byte) (int, []byte) {
			<-release
			return http.StatusOK, b
		}
		store.mu.Unlock()
		b := newKV()
		lb := newLog(t, keys, b, store)
		first, err := runActivate(t, lb, Position{Epoch: 2, Seq: cp.Seq, Head: cp.Head}, store.url())
		require.NoError(t, err)
		done := make(chan error, 1)
		go func() {
			_, err := first(context.Background(), nil)
			done <- err
		}()
		require.Eventually(t, func() bool {
			require.NoError(t, lb.lock(t.Context()))
			defer lb.unlock()
			return lb.job != nil
		}, 5*time.Second, 10*time.Millisecond)

		second, err := runActivate(t, lb, Position{Epoch: 3, Seq: cp.Seq, Head: cp.Head}, store.url())
		require.NoError(t, err)
		close(release)
		_, err = second(context.Background(), nil)
		require.NoError(t, err)
		require.ErrorIs(t, <-done, errSuperseded)
		assert.Equal(t, map[string]string{"a": "1", "b": "2"}, b.snapshot())
		assert.Equal(t, uint64(3), write(t, lb, "c=3").Epoch)
	})

	t.Run("replay panics", func(t *testing.T) {
		t.Parallel()
		store, cp := setup(t, "a=1", "boom=1")
		b := panicky{newKV()}
		lb := newLog(t, keys, b, store)
		err := activate(t, lb, Position{Epoch: 2, Seq: cp.Seq, Head: cp.Head}, store.url())
		require.EqualError(t, err, "restore failed")
		assert.Empty(t, b.snapshot())
		_, err = lb.Deployment()
		require.EqualError(t, err, "not active")
		require.NoError(t, activate(t, lb, Position{Epoch: 3}, store.url()))
	})

	t.Run("replay cut short", func(t *testing.T) {
		t.Parallel()
		store, cp := setup(t, "a=1", "b=2", "c=3")
		ctx, cancel := context.WithCancel(context.Background())
		b := &cancelling{kv: newKV(), at: "c=3", cancel: cancel}
		lb := newLog(t, keys, b, store)
		run, err := runActivate(t, lb, Position{Epoch: 2, Seq: cp.Seq, Head: cp.Head}, store.url())
		require.NoError(t, err)
		_, err = run(ctx, nil)
		require.EqualError(t, err, "restore failed")
		assert.Empty(t, b.snapshot())
	})
}

// cancelling cancels the restore at op, and empties itself only under a live ctx,
// as database/sql does.
type cancelling struct {
	*kv
	at     string
	cancel context.CancelFunc
}

func (c *cancelling) Apply(ctx context.Context, op []byte) (Change, error) {
	if string(op) == c.at {
		c.cancel()
		return nil, ctx.Err()
	}
	return c.kv.Apply(ctx, op)
}

func (c *cancelling) Reset(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.kv.Reset(ctx)
}

// A restore keeping fewer records than the log holds fetches the others again.
func TestRestoreBeyondMemory(t *testing.T) {
	t.Parallel()
	store, keys := newStubStore(t), signPort(t)
	la := newLog(t, keys, newKV(), store)
	require.NoError(t, activate(t, la, Position{Epoch: 1}, store.url()))
	cp := write(t, la, "a=1", "b=2", "c=3")

	b := newKV()
	lb := newLog(t, keys, b, store)
	lb.keep = 1
	gets := 0
	store.mu.Lock()
	store.serve = func(_ string, blob []byte) (int, []byte) {
		gets++
		return http.StatusOK, blob
	}
	store.mu.Unlock()
	require.NoError(t, activate(t, lb, Position{Epoch: 2, Seq: cp.Seq, Head: cp.Head}, store.url()))
	assert.Equal(t, map[string]string{"a": "1", "b": "2", "c": "3"}, b.snapshot())
	store.mu.Lock()
	assert.Equal(t, 6, gets)
	store.mu.Unlock()
}

// An ACTIVATE for a newer epoch stops this TEE's writes, even refused: the
// contract no longer commits its epoch's checkpoints.
func TestNewerEpochStopsWrites(t *testing.T) {
	t.Parallel()
	store, keys := newStubStore(t), signPort(t)
	l := newLog(t, keys, newKV(), store)
	require.NoError(t, activate(t, l, Position{Epoch: 1}, store.url()))
	cp := write(t, l, "a=1")

	err := activate(t, l, Position{Epoch: 2, Seq: cp.Seq, Head: cp.Head}, "http://example.com/log")
	require.EqualError(t, err, "invalid store URL")
	_, err = l.Write(context.Background(), []byte("b=2"))
	require.EqualError(t, err, "frozen")
	require.NoError(t, l.Read(t.Context(), func(pos Position) error {
		assert.Equal(t, cp.Position, pos)
		return nil
	}))
	// the next activation, from its committed checkpoint, makes it the writer again
	require.NoError(t, activate(t, l, Position{Epoch: 3, Seq: cp.Seq, Head: cp.Head}, store.url()))
	assert.Equal(t, uint64(3), write(t, l, "b=2").Epoch)
}

// Deployment doesn't wait for a write a slow store holds up, and Read gives up
// with its ctx.
func TestSlowStoreBlocksNothingElse(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	store, keys := newStubStore(t), signPort(t)
	l := newLog(t, keys, newKV(), store)
	require.NoError(t, activate(t, l, Position{Epoch: 1}, store.url()))
	slow := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		store.handle(w, r)
	}))
	t.Cleanup(slow.Close)
	t.Cleanup(func() { close(release) })
	l.store = &httpStore{base: slow.URL + "/log", client: newClient(slow.Client().Transport)}

	go l.Write(context.Background(), []byte("a=1")) //nolint:errcheck // held up until the test ends
	require.Eventually(t, func() bool { return len(l.sem) == 1 }, 5*time.Second, 10*time.Millisecond)

	dep, err := l.Deployment()
	require.NoError(t, err)
	assert.Equal(t, testContract, dep.Contract)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	require.EqualError(t, l.Read(ctx, func(Position) error { return nil }), "busy")
}
