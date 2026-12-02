package app

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/crypto/ecies"
	"github.com/flare-foundation/fcc-node/pkg/types"
	"github.com/flare-foundation/fce-go-scaffold/conformance"
	"github.com/flare-foundation/fce-go-scaffold/internal/fakenode"
	"github.com/flare-foundation/fce-go-scaffold/pkg/extension"
	"github.com/flare-foundation/fce-go-scaffold/pkg/node"
	"github.com/flare-foundation/fce-go-scaffold/pkg/persist"
	"github.com/flare-foundation/go-flare-common/pkg/logger"
	"github.com/flare-foundation/go-flare-common/pkg/tee/instruction"
	"github.com/flare-foundation/go-flare-common/pkg/tee/op"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	testChain    = big.NewInt(114)
	testContract = common.HexToAddress("0x00000000000000000000000000000000c0ffee01")
	alice        = common.HexToAddress("0x00000000000000000000000000000000000A11cE")
	bob          = common.HexToAddress("0x0000000000000000000000000000000000000B0b")
)

// The ABI of persist's ops, as PersistentBase builds and takes them.
var (
	activateArgs = abi.Arguments{
		{Type: abiType("uint256")}, {Type: abiType("address")}, {Type: abiType("uint64")}, {Type: abiType("uint64")},
		{Type: abiType("bytes32")}, {Type: abiType("bytes32")}, {Type: abiType("uint64")}, {Type: abiType("string")},
	}
	positionArgs      = abi.Arguments{{Type: abiType("uint64")}, {Type: abiType("uint64")}, {Type: abiType("bytes32")}}
	checkpointArgs    = append(positionArgs[:3:3], abi.Argument{Type: abiType("bytes")})
	writeArgs         = append(abi.Arguments{{Type: abiType("bytes")}}, checkpointArgs...)
	checkpointMsgArgs = abi.Arguments{
		{Type: abiType("bytes32")}, {Type: abiType("uint256")}, {Type: abiType("address")},
		{Type: abiType("uint64")}, {Type: abiType("uint64")}, {Type: abiType("bytes32")},
	}
)

// harness is one TEE: the extension's handlers, served as fcc-node calls them,
// over a fake sign port that records posted results.
type harness struct {
	t     *testing.T
	node  *fakenode.Node
	srv   *extension.Server
	ids   atomic.Uint64
	epoch uint64 // the last activation's, once it succeeded
}

func newHarness(t *testing.T, store *stubStore) *harness {
	t.Helper()
	n := fakenode.New()
	hs := httptest.NewServer(n)
	t.Cleanup(hs.Close)
	u, err := url.Parse(hs.URL)
	require.NoError(t, err)
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)

	s := extension.New(extension.WithSignPort(port), extension.WithLogger(logger.Nop{}))
	var opts []persist.Option
	if store != nil {
		opts = append(opts, persist.WithTransport(store.Client().Transport))
	}
	require.NoError(t, Register(s, node.New(port), opts...))
	return &harness{t: t, node: n, srv: s}
}

// send sends an instruction and returns its immediate result.
func (h *harness) send(opType op.Type, opCommand op.Command, payload []byte) types.ActionResult {
	h.t.Helper()
	return h.sendAction(types.Instruction, opType, opCommand, payload)
}

func (h *harness) sendAction(ch types.ActionType, opType op.Type, opCommand op.Command, payload []byte) types.ActionResult {
	h.t.Helper()
	var msg []byte
	var err error
	tag := types.Threshold
	if ch == types.Instruction {
		msg, err = json.Marshal(instruction.DataFixed{OPType: opType.Hash(), OPCommand: opCommand.Hash(), OriginalMessage: payload})
	} else {
		tag = types.Submit
		msg, err = json.Marshal(types.DirectInstruction{OPType: opType.Hash(), OPCommand: opCommand.Hash(), Message: payload})
	}
	require.NoError(h.t, err)
	var id common.Hash
	binary.BigEndian.PutUint64(id[24:], h.ids.Add(1))
	body, err := json.Marshal(types.Action{Data: types.ActionData{ID: id, Type: ch, SubmissionTag: tag, Message: msg}})
	require.NoError(h.t, err)

	rec := httptest.NewRecorder()
	h.srv.ServeHTTP(rec, httptest.NewRequestWithContext(h.t.Context(), http.MethodPost, "/action", bytes.NewReader(body)))
	require.Equal(h.t, http.StatusOK, rec.Code)
	var res types.ActionResult
	require.NoError(h.t, json.Unmarshal(rec.Body.Bytes(), &res))
	return res
}

// final waits for the final result a pending action posts.
func (h *harness) final(pending types.ActionResult) types.ActionResult {
	h.t.Helper()
	require.Equal(h.t, uint8(2), pending.Status, pending.Log)
	var out types.ActionResult
	require.Eventually(h.t, func() bool {
		for _, r := range h.node.Results() {
			if r.ID == pending.ID && r.Status < 2 {
				out = r
				return true
			}
		}
		return false
	}, 10*time.Second, 5*time.Millisecond)
	return out
}

// done sends an instruction and returns its final result, waiting if pending.
func (h *harness) done(opType op.Type, opCommand op.Command, payload []byte) types.ActionResult {
	h.t.Helper()
	res := h.send(opType, opCommand, payload)
	if res.Status == 2 {
		return h.final(res)
	}
	return res
}

func (h *harness) activate(epoch, seq uint64, head common.Hash, storeURL string) types.ActionResult {
	h.t.Helper()
	res := h.done(persist.OPType, persist.OPCommandActivate, activatePayload(h.t, epoch, seq, head, fakenode.WalletID(), storeURL))
	if res.Status == 1 {
		h.epoch = epoch
	}
	return res
}

// freeze freezes the TEE and returns the checkpoint it answers, checked as the contract's commit checks it.
func (h *harness) freeze(epoch uint64) (uint64, common.Hash) {
	h.t.Helper()
	b, err := abi.Arguments{{Type: abiType("uint64")}}.Pack(epoch)
	require.NoError(h.t, err)
	res := h.send(persist.OPType, persist.OPCommandFreeze, b)
	require.Equal(h.t, uint8(1), res.Status, res.Log)
	v, err := checkpointArgs.Unpack(res.Data)
	require.NoError(h.t, err)
	return checkpoint(h.t, as[uint64](h.t, v[0]), as[uint64](h.t, v[1]), as[[32]byte](h.t, v[2]), as[[]byte](h.t, v[3]))
}

func activatePayload(t *testing.T, epoch, seq uint64, head, walletID common.Hash, storeURL string) []byte {
	t.Helper()
	b, err := activateArgs.Pack(testChain, testContract, epoch, seq, head, walletID, fakenode.WalletKeyID, storeURL)
	require.NoError(t, err)
	return b
}

// checkpoint checks the TEE signed it, as the contract's commit does, and returns seq and head.
func checkpoint(t *testing.T, epoch, seq uint64, head common.Hash, sig []byte) (uint64, common.Hash) {
	t.Helper()
	var tag common.Hash
	copy(tag[:], "FCE_PERSIST_CHECKPOINT_V1")
	msg, err := checkpointMsgArgs.Pack(tag, testChain, testContract, epoch, seq, head)
	require.NoError(t, err)
	assertTEESigned(t, msg, sig)
	return seq, head
}

// assertTEESigned checks the fake sign port's TEE key signed msg, as a contract's _teeSigner checks it.
func assertTEESigned(t *testing.T, msg, sig []byte) {
	t.Helper()
	require.Len(t, sig, crypto.SignatureLength)
	sig = bytes.Clone(sig)
	require.Contains(t, []byte{27, 28}, sig[crypto.RecoveryIDOffset])
	sig[crypto.RecoveryIDOffset] -= 27
	digest := crypto.Keccak256(append([]byte("\x19Ethereum Signed Message:\n32"), crypto.Keccak256(msg)...))
	pub, err := crypto.SigToPub(digest, sig)
	require.NoError(t, err)
	require.Equal(t, fakenode.Address(), crypto.PubkeyToAddress(*pub))
}

// as asserts v's type.
func as[T any](t *testing.T, v any) T {
	t.Helper()
	x, ok := v.(T)
	require.True(t, ok, "%T", v)
	return x
}

// runFixtures sends fs to h in order and checks each result as fce conformance does.
func runFixtures(t *testing.T, h *harness, fs []conformance.Fixture) {
	t.Helper()
	for _, f := range fs {
		res := h.sendAction(f.Channel, f.OPType, f.OPCommand, f.Message)
		expect(t, f.Name, f.Result, res)
		for _, p := range f.Posts {
			expect(t, f.Name+" post", p, h.final(res))
		}
		if f.Again != nil {
			expect(t, f.Name+" again", *f.Again, h.sendAction(f.Channel, f.OPType, f.OPCommand, f.Message))
		}
	}
}

func expect(t *testing.T, name string, want conformance.Expected, got types.ActionResult) {
	t.Helper()
	assert.Equal(t, want.Status, got.Status, name)
	assert.Equal(t, want.Log, got.Log, name)
	assert.Equal(t, hexutil.Encode(want.Data), hexutil.Encode(got.Data), name)
}

// stubStore serves the store protocol over TLS from a map.
type stubStore struct {
	*httptest.Server

	mu      sync.Mutex
	blobs   map[string][]byte
	failPut bool
}

func newStubStore(t *testing.T) *stubStore {
	t.Helper()
	s := &stubStore{blobs: map[string][]byte{}}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.Close)
	return s
}

func (s *stubStore) handle(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/attest/")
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
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Write(b) //nolint:errcheck,gosec // test server
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (s *stubStore) url() string { return s.URL + "/attest" }

// encrypt encrypts plaintext to the fake sign port's wallet key.
func encrypt(t *testing.T, plaintext string) []byte {
	t.Helper()
	ct, err := ecies.Encrypt(rand.Reader, walletPublicKey(t), []byte(plaintext), nil, nil)
	require.NoError(t, err)
	return ct
}

// walletPublicKey is the fake sign port's wallet key: anvil's second test account.
func walletPublicKey(t *testing.T) *ecies.PublicKey {
	t.Helper()
	k, err := crypto.HexToECDSA("59c6995e998f97a5a0044966f0945389dc9e86dae88c7a8412f4603b6b78690d")
	require.NoError(t, err)
	require.Equal(t, fakenode.WalletAddress(), crypto.PubkeyToAddress(k.PublicKey))
	return ecies.ImportECDSAPublic(&k.PublicKey)
}
