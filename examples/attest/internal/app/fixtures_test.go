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
const fixtureStore = "https://store.invalid/attest"

// issueAliceCT is plainIssueAlice encrypted to the fake sign port's wallet key.
// Encryption is randomized, so it is a constant: regenerating it would change the fixtures.
var issueAliceCT = hexutil.MustDecode("0x04c1c0631f1d3f4635a1918a4df283370377a4c838e91968a170ae5575b4992c5df66e5a48a1b30c69ea43086e5a79200d29e1d8dfdf713c8344a25a7bf99090eac046afc7b828792ee1bb00e396178b09709b009cedf377bb0c164e2091d95118a16e9dbdd00095d99d3c3fca0dad53957c667af61539a4fd22a6886d9dff95afc47802e15b035a9b1e155a0f391a73ee2a914d40d89f0fae3de58238ed8e5d023099c9f019ecfef83de86ef1be5643a1db91788bfa2d1fdd198b1921c0b7276a06b18a6bfe2ab1f88187c5e4449f32a267cfc35e4e656b366226abbbe62ef0e660a9915d5432dce3f5f183cd4bd5e9f7cd0fedcfdf2422690b90cda1e52e5368c726dad9211511aa795e78db70f94b476fb2488037")

const plainIssueAlice = `{"tag":"ATTEST_ISSUE_V1","issuer":"0x4745f1B44e1cC140a999f43Cf90C081b4D1fB34D","subject":"0x00000000000000000000000000000000000A11cE","name":"over18","value":"true"}`

func TestCiphertexts(t *testing.T) {
	t.Parallel()
	got, err := signPort(t).DecryptWallet(t.Context(), fakenode.WalletID(), fakenode.WalletKeyID, issueAliceCT)
	require.NoError(t, err)
	assert.Equal(t, plainIssueAlice, string(got))
}

// fixtures are the golden cases `fce conformance` checks the binary against,
// in name order in one process. None reaches the store: the only write that
// passes the checks here is refused once frozen, before it writes.
func fixtures(t *testing.T) []conformance.Fixture {
	t.Helper()
	refused := func(log string) conformance.Expected {
		return conformance.Expected{Status: 0, Log: "error: " + log}
	}
	started, err := positionArgs.Pack(uint64(1), uint64(0), common.Hash{})
	require.NoError(t, err)
	issueAlice := attestation(t, issuerKey, OPCommandIssue, 1, issueAliceCT)

	fs := []conformance.Fixture{
		{
			Name: "01-ask-inactive", Description: "refuses everything but ACTIVATE until the contract names this TEE the writer",
			Channel: types.Instruction, OPType: OPTypeAttest, OPCommand: OPCommandAsk,
			Message: askPayload(t, 1, alice, "over18", "true"), Result: refused("not active"),
		},
		{
			Name: "02-issue-inactive", Description: "refuses an attestation before the activation, which names the deployment it is signed for",
			Channel: types.Direct, OPType: OPTypeAttest, OPCommand: OPCommandIssue, Message: issueAlice, Result: refused("not active"),
		},
		{
			Name: "03-activate", Description: "becomes the writer of epoch 1, with an empty log: it checks the storage wallet's key and derives the data key, reading nothing; sent again, the epoch is not newer",
			Channel: types.Instruction, OPType: persist.OPType, OPCommand: persist.OPCommandActivate,
			Message: activatePayload(t, 1, 0, common.Hash{}, fakenode.WalletID(), fixtureStore),
			Result:  conformance.Expected{Status: 1, Log: "ok", Data: started},
			Again:   &conformance.Expected{Status: 0, Log: "error: epoch not above the current", Data: []byte{}},
		},
		{
			Name: "04-ask", Description: "answers no, signed with the TEE key, read at epoch 1, record 0: nothing is attested yet",
			Channel: types.Instruction, OPType: OPTypeAttest, OPCommand: OPCommandAsk, Message: askPayload(t, 1, alice, "over18", "true"),
			Result: conformance.Expected{Status: 1, Log: "ok", Data: signedAnswer(t, 1, false, 1, 0)},
		},
		{
			Name: "05-issue-not-an-issuer", Description: "refuses an attestation signed by a key the owner hasn't made an issuer, before decrypting it",
			Channel: types.Direct, OPType: OPTypeAttest, OPCommand: OPCommandIssue, Message: issueAlice, Result: refused("not an issuer"),
		},
		{
			Name: "06-revoke-not-an-issuer", Description: "refuses a revocation from a key the owner hasn't made an issuer",
			Channel: types.Direct, OPType: OPTypeAttest, OPCommand: OPCommandRevoke,
			Message: attestation(t, issuerKey, OPCommandRevoke, 1, issueAliceCT), Result: refused("not an issuer"),
		},
		{
			Name: "07-issue-counter-zero", Description: "refuses counter 0: an issuer counts from 1",
			Channel: types.Direct, OPType: OPTypeAttest, OPCommand: OPCommandIssue,
			Message: attestation(t, issuerKey, OPCommandIssue, 0, issueAliceCT), Result: refused("invalid payload"),
		},
		{
			Name: "08-freeze", Description: "freezes epoch 1, answering its checkpoint signed with the TEE key: the empty log",
			Channel: types.Instruction, OPType: persist.OPType, OPCommand: persist.OPCommandFreeze, Message: freezePayload(t, 1),
			Result: conformance.Expected{Status: 1, Log: "ok", Data: signedCheckpoint(t, 1, 0, common.Hash{})},
		},
		{
			Name: "09-set-issuer-frozen", Description: "takes the owner's first setIssuer, then refuses to log it: the epoch is frozen",
			Channel: types.Instruction, OPType: OPTypeAttest, OPCommand: OPCommandSetIssuer, Message: setIssuerPayload(t, 1, issuerAddr, true),
			Result: conformance.Expected{Status: 2, Log: "pending"},
			Posts:  []conformance.Expected{refused("frozen")},
		},
		{
			Name: "10-ask-frozen", Description: "still answers once frozen: reads go on",
			Channel: types.Instruction, OPType: OPTypeAttest, OPCommand: OPCommandAsk, Message: askPayload(t, 2, alice, "over18", "true"),
			Result: conformance.Expected{Status: 1, Log: "ok", Data: signedAnswer(t, 2, false, 1, 0)},
		},
	}
	return fs
}

// signedAnswer is ASK's answer, signed by the fake sign port's TEE key.
func signedAnswer(t *testing.T, id uint64, holds bool, epoch, seq uint64) []byte {
	t.Helper()
	msg, err := answerMsgArgs.Pack(answerTag, testChain, testContract, id, holds, epoch, seq)
	require.NoError(t, err)
	b, err := answerArgs.Pack(id, holds, epoch, seq, teeSign(t, msg))
	require.NoError(t, err)
	return b
}

// signedCheckpoint is FREEZE's answer at a position, signed by the fake sign port's TEE key.
func signedCheckpoint(t *testing.T, epoch, seq uint64, head common.Hash) []byte {
	t.Helper()
	var tag common.Hash
	copy(tag[:], "FCE_PERSIST_CHECKPOINT_V1")
	msg, err := checkpointMsgArgs.Pack(tag, testChain, testContract, epoch, seq, head)
	require.NoError(t, err)
	b, err := checkpointArgs.Pack(epoch, seq, head, teeSign(t, msg))
	require.NoError(t, err)
	return b
}

func teeSign(t *testing.T, msg []byte) []byte {
	t.Helper()
	sig, err := signPort(t).SignTEE(t.Context(), msg)
	require.NoError(t, err)
	sig[crypto.RecoveryIDOffset] += 27
	return sig
}

func freezePayload(t *testing.T, epoch uint64) []byte {
	t.Helper()
	b, err := abi.Arguments{{Type: abiType("uint64")}}.Pack(epoch)
	require.NoError(t, err)
	return b
}

// TestFixtures keeps the committed fixtures in step with fixtures, and runs
// them as fce conformance does: `go test ./examples/attest/internal/app -update`
// rewrites them.
func TestFixtures(t *testing.T) {
	t.Parallel()
	fs := fixtures(t)
	require.NoError(t, golden.Check(fixturesDir, fs, *update))
	runFixtures(t, newHarness(t, nil), fs)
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
