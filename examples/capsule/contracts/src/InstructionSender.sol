// SPDX-License-Identifier: MIT
pragma solidity ^0.8.28;

import { ExtensionBase } from "fcc-extension-scaffold/src/ExtensionBase.sol";
import { PersistentBase } from "fcc-extension-scaffold/src/PersistentBase.sol";

/// @title InstructionSender
/// @notice The capsule example's entrypoint contract: time capsules that outlive any one TEE.
/// A user seals a message, encrypted to the storage wallet's key, and checks in now and then;
/// once they stop for longer than the capsule's period, anyone releases it, and the TEE answers
/// the message in public. The owner may release it any time.
/// The TEE logs every seal to the outside store; anyone commits the checkpoint a seal answers.
/// A seal not yet committed when the writer changes is lost: anyone sends it again, with resendSeal.
/// @dev NOTE: the deployer owns this contract, with the storage wallet, the writer, the project
/// fee and its withdrawal, and, through fce deploy, the extension in the registry, which decides
/// what code its machines run. Secure that key, or move both (for example to a multisig), before production.
contract InstructionSender is PersistentBase {
    /// @notice The extension's op type, the Go side's OPTypeCapsule.
    // forge-lint: disable-next-line(unsafe-typecast)
    bytes32 public constant OP_TYPE_CAPSULE = bytes32("CAPSULE");

    /// @notice SEAL, the Go side's OPCommandSeal.
    // forge-lint: disable-next-line(unsafe-typecast)
    bytes32 public constant OP_COMMAND_SEAL = bytes32("SEAL");

    /// @notice RELEASE, the Go side's OPCommandRelease.
    // forge-lint: disable-next-line(unsafe-typecast)
    bytes32 public constant OP_COMMAND_RELEASE = bytes32("RELEASE");

    /// @notice The largest ciphertext seal takes, the Go side's maxCiphertext: the TEE would refuse
    /// a larger one, and the fee isn't refunded.
    uint256 public constant MAX_CIPHERTEXT = 4209;

    /// @notice The shortest check-in period.
    uint64 public constant MIN_PERIOD = 1 hours;

    /// @notice The longest check-in period.
    uint64 public constant MAX_PERIOD = 3650 days;

    struct Capsule {
        address owner;
        uint64 period;
        uint64 releaseAt; // anyone may release it from then on
        bytes32 ciphertextHash; // what resendSeal sends again
    }

    /// @notice The capsules, by id, from 1.
    mapping(uint64 id => Capsule) public capsules;

    /// @notice The number of capsules sealed: the last id.
    uint64 public capsuleCount;

    event Sealed(uint64 indexed id, address indexed owner, uint64 releaseAt, bytes32 instructionId);
    event CheckedIn(uint64 indexed id, uint64 releaseAt);
    event Released(uint64 indexed id, bytes32 instructionId);

    error NoSuchCapsule(uint64 id);
    error NotTheOwner(uint64 id);
    error CiphertextTooLarge(uint256 size);
    error PeriodOutOfRange(uint64 period);
    error NotTheCiphertext(uint64 id);
    error NotYet(uint64 id, uint64 releaseAt);

    constructor(address _flareTeeManager) ExtensionBase(_flareTeeManager) { }

    /// @notice Seals a capsule: `_ciphertext` is the storage wallet key's ECIES encryption of the
    /// JSON {"tag":"CAPSULE_SEAL_V1","chainId":<this chain>,"contract":<this contract>,
    /// "owner":<the caller>,"message":<up to 1024 bytes>}, of at most 4096 bytes. Its length is
    /// public: pad the message to hide it. It releases `_period` after the last check-in.
    /// Pay at least quoteWrite(OP_TYPE_CAPSULE, OP_COMMAND_SEAL); the contract keeps any excess.
    /// @dev The TEE answers the capsule's checkpoint: commit it, or the seal is lost at a handover.
    function seal(bytes calldata _ciphertext, uint64 _period)
        external
        payable
        chargesFees
        returns (uint64 _id, bytes32 _instructionId)
    {
        require(_ciphertext.length <= MAX_CIPHERTEXT, CiphertextTooLarge(_ciphertext.length));
        require(_period >= MIN_PERIOD && _period <= MAX_PERIOD, PeriodOutOfRange(_period));
        _id = ++capsuleCount;
        uint64 releaseAt = uint64(block.timestamp) + _period;
        capsules[_id] = Capsule(msg.sender, _period, releaseAt, keccak256(_ciphertext));
        _instructionId = _sendSeal(_id, msg.sender, _ciphertext);
        emit Sealed(_id, msg.sender, releaseAt, _instructionId);
    }

    /// @notice Sends a capsule's seal again, the same ciphertext, as its owner's: the TEE wasn't the
    /// writer yet, the store was down, or the seal wasn't committed before a handover. Anyone may,
    /// so a capsule outlives its owner. The TEE refuses one it has. Pay at least
    /// quoteWrite(OP_TYPE_CAPSULE, OP_COMMAND_SEAL).
    function resendSeal(uint64 _id, bytes calldata _ciphertext)
        external
        payable
        chargesFees
        returns (bytes32 _instructionId)
    {
        Capsule storage c = capsules[_id];
        require(c.owner != address(0), NoSuchCapsule(_id));
        require(keccak256(_ciphertext) == c.ciphertextHash, NotTheCiphertext(_id));
        _instructionId = _sendSeal(_id, c.owner, _ciphertext);
        emit Sealed(_id, c.owner, c.releaseAt, _instructionId);
    }

    /// @notice Pushes a capsule's release a period from now, for its owner.
    function checkIn(uint64 _id) external {
        Capsule storage c = _ownCapsule(_id);
        c.releaseAt = uint64(block.timestamp) + c.period;
        emit CheckedIn(_id, c.releaseAt);
    }

    /// @notice Has the TEE answer a capsule's message, in public: anyone may once its owner stopped
    /// checking in, its owner any time. Sent again, it answers again. Pay at least
    /// quoteWrite(OP_TYPE_CAPSULE, OP_COMMAND_RELEASE).
    function release(uint64 _id) external payable chargesFees returns (bytes32 _instructionId) {
        Capsule storage c = capsules[_id];
        require(c.owner != address(0), NoSuchCapsule(_id));
        // a validator's few seconds don't matter against a period of an hour or more
        // forge-lint: disable-next-line(block-timestamp)
        require(msg.sender == c.owner || block.timestamp >= c.releaseAt, NotYet(_id, c.releaseAt));
        _instructionId = _sendReadToWriter(OP_TYPE_CAPSULE, OP_COMMAND_RELEASE, abi.encode(_id));
        emit Released(_id, _instructionId);
    }

    function _sendSeal(uint64 _id, address _owner, bytes calldata _ciphertext) internal returns (bytes32) {
        return _sendToWriter(OP_TYPE_CAPSULE, OP_COMMAND_SEAL, abi.encode(_id, _owner, _ciphertext));
    }

    function _ownCapsule(uint64 _id) internal view returns (Capsule storage _c) {
        _c = capsules[_id];
        require(_c.owner != address(0), NoSuchCapsule(_id));
        require(_c.owner == msg.sender, NotTheOwner(_id));
    }
}
