// SPDX-License-Identifier: MIT
pragma solidity ^0.8.28;

import { ExtensionBase } from "fcc-extension-scaffold/src/ExtensionBase.sol";
import { PersistentBase } from "fcc-extension-scaffold/src/PersistentBase.sol";

/// @title InstructionSender
/// @notice The attest example's entrypoint contract: private attestations that outlive any one
/// TEE. The owner names issuers; an issuer attests a subject's attribute, such as "over18" =
/// "true", through a direct action to the writer, encrypted, so the value stays in the TEE.
/// Anyone asks whether a subject holds a value; anyone submits the TEE's signed yes or no, which
/// this contract takes once the log position it was read at is committed.
/// @dev NOTE: the deployer owns this contract, with the issuers, the storage wallet, the writer,
/// the project fee and its withdrawal, and, through fce deploy, the extension in the registry,
/// which decides what code its machines run. Secure that key, or move both (for example to a
/// multisig), before production.
contract InstructionSender is PersistentBase {
    /// @notice The extension's op type, the Go side's OPTypeAttest.
    // forge-lint: disable-next-line(unsafe-typecast)
    bytes32 public constant OP_TYPE_ATTEST = bytes32("ATTEST");

    /// @notice SET_ISSUER, the Go side's OPCommandSetIssuer.
    // forge-lint: disable-next-line(unsafe-typecast)
    bytes32 public constant OP_COMMAND_SET_ISSUER = bytes32("SET_ISSUER");

    /// @notice ASK, the Go side's OPCommandAsk.
    // forge-lint: disable-next-line(unsafe-typecast)
    bytes32 public constant OP_COMMAND_ASK = bytes32("ASK");

    /// @notice The tag opening every answer the TEE signs, the Go side's answerTag: it keeps the
    /// signature from meaning anything else, such as a checkpoint.
    // forge-lint: disable-next-line(unsafe-typecast)
    bytes32 public constant ANSWER_TAG = bytes32("ATTEST_ANSWER_V1");

    /// @notice The longest attribute name, the Go side's MaxName: the TEE answers no to a longer one.
    uint256 public constant MAX_NAME = 64;

    /// @notice The longest attribute value, the Go side's MaxValue, unescaped: an issuer's value of
    /// characters JSON escapes may not fit the TEE's ciphertext cap.
    uint256 public constant MAX_VALUE = 256;

    /// @notice A request; epoch and seq: the log position its answer was read at.
    struct Request {
        address subject;
        bool answered;
        bool holds;
        uint64 epoch;
        uint64 seq;
        bytes32 question; // keccak256(abi.encode(name, value))
    }

    /// @notice The number of setIssuer calls: the last nonce sent.
    uint64 public issuerNonce;

    /// @notice The requests, by id, from 1.
    mapping(uint64 id => Request) public requests;

    /// @notice The number of requests: the last id.
    uint64 public requestCount;

    event IssuerSent(uint64 indexed nonce, address indexed issuer, bool allowed, bytes32 instructionId);
    event Asked(uint64 indexed id, address indexed subject, string name, string value, bytes32 instructionId);
    event Answered(uint64 indexed id, bool holds, uint64 epoch, uint64 seq);

    error ZeroIssuer();
    error ZeroSubject();
    error EmptyAttribute();
    error AttributeTooLong();
    error NoSuchRequest(uint64 id);
    error AlreadyAnswered(uint64 id);
    error NotCommitted(uint64 seq, uint64 committedSeq);

    constructor(address _flareTeeManager) ExtensionBase(_flareTeeManager) { }

    /// @notice Allows or removes an issuer. Removing one voids its attestations; allowing it again
    /// restores them. Calls are numbered: the TEE takes, per issuer, only a newer one, so call
    /// again to resend. Pay at least quoteWrite(OP_TYPE_ATTEST, OP_COMMAND_SET_ISSUER).
    /// @dev The TEE answers a checkpoint: commit it, or the change is lost at a handover.
    function setIssuer(address _issuer, bool _allowed)
        external
        payable
        onlyOwner
        chargesFees
        returns (bytes32 _instructionId)
    {
        require(_issuer != address(0), ZeroIssuer());
        uint64 nonce = ++issuerNonce;
        _instructionId = _sendToWriter(OP_TYPE_ATTEST, OP_COMMAND_SET_ISSUER, abi.encode(nonce, _issuer, _allowed));
        emit IssuerSent(nonce, _issuer, _allowed, _instructionId);
    }

    /// @notice Asks whether `_subject` holds `_name` = `_value`, attested by an issuer still
    /// allowed. The question is public, the attested values aren't. Pay at least
    /// quoteWrite(OP_TYPE_ATTEST, OP_COMMAND_ASK); then anyone submits the answer. A read: it goes
    /// on while frozen.
    function ask(address _subject, string calldata _name, string calldata _value)
        external
        payable
        chargesFees
        returns (uint64 _id, bytes32 _instructionId)
    {
        require(_subject != address(0), ZeroSubject());
        require(bytes(_name).length != 0 && bytes(_value).length != 0, EmptyAttribute());
        require(bytes(_name).length <= MAX_NAME && bytes(_value).length <= MAX_VALUE, AttributeTooLong());
        _id = ++requestCount;
        requests[_id] = Request({
            subject: _subject,
            answered: false,
            holds: false,
            epoch: 0,
            seq: 0,
            question: keccak256(abi.encode(_name, _value))
        });
        _instructionId = _sendReadToWriter(OP_TYPE_ATTEST, OP_COMMAND_ASK, abi.encode(_id, _subject, _name, _value));
        emit Asked(_id, _subject, _name, _value, _instructionId);
    }

    /// @notice Takes the writer's answer to a request: `_result` is ASK's result data,
    /// abi.encode(id, holds, epoch, seq, signature). It must be signed by the writer of the current
    /// epoch, read at a committed position: commit the writer's latest checkpoint first. An answer
    /// of an earlier epoch is refused; ask again. The first answer submitted wins, and records the
    /// position it was read at.
    function submitAnswer(bytes calldata _result) external {
        (uint64 id, bool holds, uint64 e, uint64 seq, bytes memory signature) =
            abi.decode(_result, (uint64, bool, uint64, uint64, bytes));
        Request storage r = requests[id];
        require(r.question != bytes32(0), NoSuchRequest(id));
        require(!r.answered, AlreadyAnswered(id));
        require(e == epoch, WrongEpoch(e, epoch));
        require(seq <= committedSeq, NotCommitted(seq, committedSeq));
        address signer = _teeSigner(answerDigest(id, holds, e, seq), signature);
        require(signer == writer, NotTheWriter(signer, writer));
        r.answered = true;
        r.holds = holds;
        r.epoch = e;
        r.seq = seq;
        emit Answered(id, holds, e, seq);
    }

    /// @notice The keccak256 of the message the writer signs for an answer:
    /// abi.encode(ANSWER_TAG, chainid, this contract, id, holds, epoch, seq).
    function answerDigest(uint64 _id, bool _holds, uint64 _epoch, uint64 _seq) public view returns (bytes32) {
        return keccak256(abi.encode(ANSWER_TAG, block.chainid, address(this), _id, _holds, _epoch, _seq));
    }
}
