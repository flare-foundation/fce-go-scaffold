// SPDX-License-Identifier: MIT
pragma solidity ^0.8.28;

import { IWalletKeyManager } from "flare-periphery/src/coston2/IWalletKeyManager.sol";
import { IWalletManager } from "flare-periphery/src/coston2/IWalletManager.sol";
import { IWalletProjectManager } from "flare-periphery/src/coston2/IWalletProjectManager.sol";
import { ExtensionBase } from "./ExtensionBase.sol";

/// @title PersistentBase
/// @notice The base of an entrypoint contract whose extension keeps its state beyond any one TEE,
/// with the Go library pkg/persist: one TEE at a time, the writer, logs every change, encrypted
/// with a key only TEEs holding the storage wallet's key can derive, to an outside store; anyone
/// commits the checkpoints it signs here. The owner activates a writer from the last committed
/// checkpoint, each time in a new epoch, and freezes it before a handover.
/// @dev A shared part of the scaffold: forks leave it unchanged and merge fixes from upstream.
/// A handover: freeze(), commit the checkpoint the writer answers, then setWriter(next). Writes
/// after the last committed checkpoint are lost when the writer changes. From freeze to the next
/// setWriter, writes revert; while the next writer restores, it refuses them, fee kept.
/// The storage wallet signs nothing else: its signature is the log's key.
abstract contract PersistentBase is ExtensionBase {
    /// @notice The log's op type, the Go side's persist.OPType.
    // forge-lint: disable-next-line(unsafe-typecast)
    bytes32 public constant OP_TYPE_PERSIST = bytes32("PERSIST");

    /// @notice ACTIVATE, the Go side's persist.OPCommandActivate.
    // forge-lint: disable-next-line(unsafe-typecast)
    bytes32 public constant OP_COMMAND_ACTIVATE = bytes32("ACTIVATE");

    /// @notice FREEZE, the Go side's persist.OPCommandFreeze.
    // forge-lint: disable-next-line(unsafe-typecast)
    bytes32 public constant OP_COMMAND_FREEZE = bytes32("FREEZE");

    /// @notice The tag opening every checkpoint the writer signs, the Go side's checkpointTag.
    // forge-lint: disable-next-line(unsafe-typecast)
    bytes32 public constant CHECKPOINT_TAG = bytes32("FCE_PERSIST_CHECKPOINT_V1");

    /// @notice The storage wallet's key type: one key, one address, on every EVM chain.
    // forge-lint: disable-next-line(unsafe-typecast)
    bytes32 public constant KEY_TYPE_EVM = bytes32("EVM");

    /// @notice The storage wallet's signing algorithm: deterministic ECDSA, which the data keys rely on.
    // forge-lint: disable-next-line(unsafe-typecast)
    bytes32 public constant SIGNING_ALGO_ECDSA = bytes32("keccak256-secp256k1-ecdsa");

    /// @notice The storage wallet, set once: the log's keys derive from its key, so another wallet
    /// couldn't read it. Users also encrypt input to that key's public key.
    bytes32 public walletId;

    /// @notice The storage wallet's key id.
    uint64 public keyId;

    /// @notice The outside store's https URL; a change reaches the writer at the next setWriter.
    string public storeUrl;

    /// @notice The TEE that writes the log; 0 before the first setWriter.
    address public writer;

    /// @notice The current epoch, from 1; each setWriter starts the next.
    uint64 public epoch;

    /// @notice The last committed checkpoint: the log's length, and the id of its last record.
    uint64 public committedSeq;

    /// @notice See committedSeq.
    bytes32 public committedHead;

    /// @notice Whether freeze was sent in this epoch: the contract refuses writes until the next
    /// setWriter; the writer stops only if it answered the freeze.
    bool public frozen;

    event StorageKeySet(bytes32 indexed walletId, uint64 keyId);
    event StoreUrlSet(string url);
    event WriterSet(address indexed writer, uint64 indexed epoch, uint64 seq, bytes32 head, bytes32 instructionId);
    event FreezeSent(address indexed writer, uint64 indexed epoch, bytes32 instructionId);
    event Committed(uint64 indexed epoch, uint64 seq, bytes32 head);

    error StorageKeyAlreadySet(bytes32 walletId);
    error StorageKeyNotSet();
    error NotThisExtension(bytes32 walletId);
    error NotAnEvmSigningKey(bytes32 walletId);
    error StoreUrlNotSet();
    error NoWriter();
    error WrongEpoch(uint64 epoch, uint64 current);
    error NotNewer(uint64 seq, uint64 committed);
    error NotTheWriter(address signer, address writer);
    error NoSuchKey(bytes32 walletId, uint64 keyId);
    error Frozen();

    /// @notice Sets the storage wallet, once: a wallet of this extension's project, with an EVM key
    /// signing with keccak256-secp256k1-ecdsa; the key must exist.
    function setStorageKey(bytes32 _walletId, uint64 _keyId) external onlyOwner {
        require(walletId == bytes32(0), StorageKeyAlreadySet(walletId));
        bytes32 projectId = IWalletManager(flareTeeManager).getWalletProjectId(_walletId);
        require(
            IWalletProjectManager(flareTeeManager).getExtensionId(projectId) == extensionId, NotThisExtension(_walletId)
        );
        require(
            IWalletProjectManager(flareTeeManager).getKeyType(projectId) == KEY_TYPE_EVM
                && IWalletProjectManager(flareTeeManager).getSigningAlgo(projectId) == SIGNING_ALGO_ECDSA,
            NotAnEvmSigningKey(_walletId)
        );
        (, uint64[] memory keyIds,) = IWalletKeyManager(flareTeeManager).getWalletKeysInfo(_walletId);
        bool known;
        for (uint256 i; i < keyIds.length && !known; ++i) {
            known = keyIds[i] == _keyId;
        }
        require(known, NoSuchKey(_walletId, _keyId));
        walletId = _walletId;
        keyId = _keyId;
        emit StorageKeySet(_walletId, _keyId);
    }

    /// @notice Sets the store's URL, which the TEE requires to be https.
    function setStoreUrl(string calldata _url) external onlyOwner {
        storeUrl = _url;
        emit StoreUrlSet(_url);
    }

    /// @notice The price of setWriter(_teeId).
    function quoteSetWriter(address _teeId) external view returns (uint256) {
        address[] memory teeIds = new address[](1);
        teeIds[0] = _teeId;
        return _protocolFee(OP_TYPE_PERSIST, OP_COMMAND_ACTIVATE, teeIds) + projectFee;
    }

    /// @notice Makes `_teeId` the writer in a new epoch, from the last committed checkpoint: it
    /// reads the log back from the store, unless its own ends there. The TEE must hold the storage
    /// wallet's key. Pay at least quoteSetWriter(_teeId); the contract keeps any excess.
    /// @dev Checkpoints of earlier epochs no longer commit: commit the old writer's last one first.
    function setWriter(address _teeId) external payable onlyOwner chargesFees returns (bytes32 _instructionId) {
        require(walletId != bytes32(0), StorageKeyNotSet());
        require(bytes(storeUrl).length != 0, StoreUrlNotSet());
        writer = _teeId;
        frozen = false;
        uint64 e = ++epoch;
        _instructionId = _sendToWriter(
            OP_TYPE_PERSIST,
            OP_COMMAND_ACTIVATE,
            abi.encode(block.chainid, address(this), e, committedSeq, committedHead, walletId, keyId, storeUrl)
        );
        emit WriterSet(_teeId, e, committedSeq, committedHead, _instructionId);
    }

    /// @notice Stops the writer's writes for good in this epoch, for a handover; it answers its last
    /// checkpoint, signed, for commit. Pay at least quoteWrite(OP_TYPE_PERSIST, OP_COMMAND_FREEZE).
    function freeze() external payable onlyOwner chargesFees returns (bytes32 _instructionId) {
        frozen = true;
        _instructionId = _sendReadToWriter(OP_TYPE_PERSIST, OP_COMMAND_FREEZE, abi.encode(epoch));
        emit FreezeSent(writer, epoch, _instructionId);
    }

    /// @notice Commits a checkpoint the writer signed in the current epoch: anyone may, from a write's
    /// result or freeze's answer. A TEE that takes over replays the log up to the last committed one.
    function commit(uint64 _epoch, uint64 _seq, bytes32 _head, bytes calldata _signature) external {
        require(_epoch == epoch, WrongEpoch(_epoch, epoch));
        require(_seq > committedSeq, NotNewer(_seq, committedSeq));
        address signer = _teeSigner(checkpointDigest(_epoch, _seq, _head), _signature);
        require(signer == writer, NotTheWriter(signer, writer));
        committedSeq = _seq;
        committedHead = _head;
        emit Committed(_epoch, _seq, _head);
    }

    /// @notice The keccak256 of the message the writer signs for a checkpoint:
    /// abi.encode(CHECKPOINT_TAG, chainid, this contract, epoch, seq, head).
    function checkpointDigest(uint64 _epoch, uint64 _seq, bytes32 _head) public view returns (bytes32) {
        return keccak256(abi.encode(CHECKPOINT_TAG, block.chainid, address(this), _epoch, _seq, _head));
    }

    /// @notice The price of one instruction to the writer: the protocol fee plus projectFee.
    function quoteWrite(bytes32 _opType, bytes32 _opCommand) public view returns (uint256) {
        return _protocolFee(_opType, _opCommand, _writerIds()) + projectFee;
    }

    /// @dev Sends a write to the writer alone, inside a chargesFees function; refused while frozen,
    /// since the writer would refuse it after taking the fee. Reads go through _sendReadToWriter.
    function _sendToWriter(bytes32 _opType, bytes32 _opCommand, bytes memory _message) internal returns (bytes32) {
        require(!frozen, Frozen());
        return _send(_writerIds(), _opType, _opCommand, _message);
    }

    /// @dev Sends to the writer alone, frozen or not, inside a chargesFees function.
    function _sendReadToWriter(bytes32 _opType, bytes32 _opCommand, bytes memory _message) internal returns (bytes32) {
        return _send(_writerIds(), _opType, _opCommand, _message);
    }

    function _writerIds() internal view returns (address[] memory _teeIds) {
        require(writer != address(0), NoWriter());
        _teeIds = new address[](1);
        _teeIds[0] = writer;
    }
}
