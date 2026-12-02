package app

import (
	"flag"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/flare-foundation/fcc-node/pkg/types"
	"github.com/flare-foundation/fce-go-scaffold/conformance"
	"github.com/flare-foundation/fce-go-scaffold/internal/fakenode"
	"github.com/flare-foundation/fce-go-scaffold/internal/golden"
	"github.com/flare-foundation/fce-go-scaffold/pkg/node"
	"github.com/flare-foundation/fce-go-scaffold/pkg/persist"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var update = flag.Bool("update", false, "rewrite the conformance fixtures")

// fixturesDir is the extension's conformance directory, relative to this package.
const fixturesDir = "../../conformance"

// fixtureStore is never reached: the fixtures run offline, so none writes.
const fixtureStore = "https://store.invalid/capsule"

// sealAliceCT is plainAlice encrypted to the fake sign port's wallet key.
// Encryption is randomized, so it is a constant: regenerating it would change the fixtures.
var sealAliceCT = hexutil.MustDecode("0x04bec8a6820824ac0f8f34bcef6be2a8b54914a4c3defcd396d8cb157df718f89bc7d535200a26e7a051d015771096208652b38b4f3421a9e36fdc799cec276e90d8ebe6ecb813bb05df3e621ebeaf58da35a197f9bdf32b71dfb3cb77a765d6329db571f533e1bcb0d2c08b6925c5277a6d3b14b3aedb378a2722ee2eff28aff0351ecd4ea7d4ad4fe05aa4d552d6cdd510aafbdf676e4897d237e6b71d239e4422e5be931bf699a94d67f6f7ae059a34c4a675ff1b2a650ba1c916fb0fcd159f862a86605801406bb084edf553d502e2d903596175d84335976c9a96bdd09ec6b7e98d22d0621d0260fe6c4389fbd36411ea5a6db9b827301499eda431114149d73f736a563b5c2f9d3db4d85c61c11260a2c0a8ea388158b876d62fe70a356d95a36cb75a8e309188871f7a36245422d0")

const plainAlice = `{"tag":"CAPSULE_SEAL_V1","chainId":114,"contract":"0x00000000000000000000000000000000C0FFEE01","owner":"0x00000000000000000000000000000000000A11cE","message":"the key is under the third stone"}`

func TestCiphertexts(t *testing.T) {
	t.Parallel()
	got, err := signPort(t).DecryptWallet(t.Context(), fakenode.WalletID(), fakenode.WalletKeyID, sealAliceCT)
	require.NoError(t, err)
	assert.Equal(t, plainAlice, string(got))
}

// fixtures are the golden cases `fce conformance` checks the binary against,
// in name order in one process. None reaches the store: a seal that passes the
// checks would, so the only one here is refused once frozen, before it writes.
func fixtures(t *testing.T) []conformance.Fixture {
	t.Helper()
	refused := func(log string) conformance.Expected {
		return conformance.Expected{Status: 0, Log: "error: " + log}
	}
	activate := activatePayload(t, 1, 0, common.Hash{}, fakenode.WalletID(), fixtureStore)
	started, err := positionArgs.Pack(uint64(1), uint64(0), common.Hash{})
	require.NoError(t, err)
	tampered := append([]byte{}, sealAliceCT...)
	tampered[len(tampered)-1] ^= 1

	fs := []conformance.Fixture{
		{
			Name: "01-release-inactive", Description: "refuses everything but ACTIVATE until the contract names this TEE the writer",
			OPType: OPTypeCapsule, OPCommand: OPCommandRelease, Message: releasePayload(t, 1), Result: refused("not active"),
		},
		{
			Name: "02-seal-inactive", Description: "refuses a seal before the activation, which names the storage wallet",
			OPType: OPTypeCapsule, OPCommand: OPCommandSeal, Message: sealPayload(t, 1, alice, sealAliceCT), Result: refused("not active"),
		},
		{
			Name: "03-activate", Description: "becomes the writer of epoch 1, with an empty log: it checks the storage wallet's key and derives the data key, reading nothing; sent again, the epoch is not newer",
			OPType: persist.OPType, OPCommand: persist.OPCommandActivate, Message: activate,
			Result: conformance.Expected{Status: 1, Log: "ok", Data: started},
			Again:  &conformance.Expected{Status: 0, Log: "error: epoch not above the current", Data: []byte{}},
		},
		{
			Name: "04-activate-another-wallet", Description: "refuses an activation naming another storage wallet",
			OPType: persist.OPType, OPCommand: persist.OPCommandActivate,
			Message: activatePayload(t, 2, 0, common.Hash{}, common.HexToHash("0x01"), fixtureStore), Result: refused("another deployment"),
		},
		{
			Name: "05-seal-not-decryptable", Description: "refuses a seal the storage wallet's key doesn't decrypt",
			OPType: OPTypeCapsule, OPCommand: OPCommandSeal, Message: sealPayload(t, 1, alice, tampered), Result: refused("not decryptable"),
		},
		{
			Name: "06-seal-copied", Description: "refuses alice's ciphertext sealed by bob, who would release it early",
			OPType: OPTypeCapsule, OPCommand: OPCommandSeal, Message: sealPayload(t, 1, bob, sealAliceCT), Result: refused("not the owner's"),
		},
		{
			Name: "07-release-unknown", Description: "refuses to release a capsule never sealed",
			OPType: OPTypeCapsule, OPCommand: OPCommandRelease, Message: releasePayload(t, 1), Result: refused("no such capsule"),
		},
		{
			Name: "08-freeze-another-epoch", Description: "refuses to freeze an epoch other than the current",
			OPType: persist.OPType, OPCommand: persist.OPCommandFreeze, Message: freezePayload(t, 2), Result: refused("not the current epoch"),
		},
		{
			Name: "09-freeze", Description: "freezes epoch 1, answering its checkpoint signed with the TEE key: the empty log; sent again, the same",
			OPType: persist.OPType, OPCommand: persist.OPCommandFreeze, Message: freezePayload(t, 1),
			Result: conformance.Expected{Status: 1, Log: "ok", Data: signedCheckpoint(t, 1, 0, common.Hash{})},
		},
		{
			Name: "10-seal-frozen", Description: "takes a valid seal, then refuses to log it: the epoch is frozen",
			OPType: OPTypeCapsule, OPCommand: OPCommandSeal, Message: sealPayload(t, 1, alice, sealAliceCT),
			Result: conformance.Expected{Status: 2, Log: "pending"},
			Posts:  []conformance.Expected{refused("frozen")},
		},
	}
	for i := range fs {
		fs[i].Channel = types.Instruction
	}
	return fs
}

// TestFixtures keeps the committed fixtures in step with fixtures, and runs
// them as fce conformance does: `go test ./examples/capsule/internal/app -update`
// rewrites them.
func TestFixtures(t *testing.T) {
	t.Parallel()
	fs := fixtures(t)
	require.NoError(t, golden.Check(fixturesDir, fs, *update))
	runFixtures(t, newHarness(t, nil), fs)
}

func freezePayload(t *testing.T, epoch uint64) []byte {
	t.Helper()
	b, err := abi.Arguments{{Type: abiType("uint64")}}.Pack(epoch)
	require.NoError(t, err)
	return b
}

// signedCheckpoint is FREEZE's answer at a position, signed by the fake sign port's TEE key.
func signedCheckpoint(t *testing.T, epoch, seq uint64, head common.Hash) []byte {
	t.Helper()
	var tag common.Hash
	copy(tag[:], "FCE_PERSIST_CHECKPOINT_V1")
	msg, err := digestArgs.Pack(tag, testChain, testContract, epoch, seq, head)
	require.NoError(t, err)
	sig, err := signPort(t).SignTEE(t.Context(), msg)
	require.NoError(t, err)
	sig[crypto.RecoveryIDOffset] += 27
	b, err := checkpointArgs.Pack(epoch, seq, head, sig)
	require.NoError(t, err)
	return b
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
