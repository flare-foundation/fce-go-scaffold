// SPDX-License-Identifier: MIT
pragma solidity ^0.8.28;

import { Ownable, Ownable2Step } from "@openzeppelin-contracts/access/Ownable2Step.sol";
import { IOperationFees } from "flare-periphery/src/coston2/IOperationFees.sol";
import { PublicKey } from "flare-periphery/src/coston2/IPublicKey.sol";
import { Signature } from "flare-periphery/src/coston2/ISignature.sol";
import { IWalletKeyManager } from "flare-periphery/src/coston2/IWalletKeyManager.sol";
import { IWalletManager, MAX_WALLET_ADMINS, WALLET_OP_TYPE } from "flare-periphery/src/coston2/IWalletManager.sol";
import { IWalletProjectManager } from "flare-periphery/src/coston2/IWalletProjectManager.sol";
import { IWalletProjectPause } from "flare-periphery/src/coston2/IWalletProjectPause.sol";

/// @notice The call of an extension's contract, such as the wallets example's, that names who may
/// have a wallet sign; it accepts only the wallet's project owner.
interface IWalletSigners {
    function setSigner(bytes32 _walletId, address _signer) external;
}

/// @title WalletProjectOwner
/// @notice Owns a wallet project in place of a person. Creators its owner allows create wallets,
/// each with the admins its owner set; a creator pays for its wallet's key and names who may sign
/// with it.
/// @dev A wallet takes four steps: its creator calls createWallet; each admin calls
/// FlareTeeManager.confirmAdmin(walletId) from its own address; its creator calls addKey; then anyone
/// relays the TEE's signed key proof to confirmKey, which enables the wallet.
/// Its owner, typically a Safe, names a backup manager to copy keys between machines with
/// setBackupManager, can pause wallets and delete keys in an emergency, and can hand the project on
/// with proposeProjectOwner.
contract WalletProjectOwner is Ownable2Step {
    /// @notice The key type of a wallet that signs EVM transactions.
    // forge-lint: disable-next-line(unsafe-typecast)
    bytes32 public constant KEY_TYPE_EVM = bytes32("EVM");

    /// @notice The signing algorithm of a wallet that signs EVM transactions.
    // forge-lint: disable-next-line(unsafe-typecast)
    bytes32 public constant SIGNING_ALGO_ECDSA = bytes32("keccak256-secp256k1-ecdsa");

    /// @notice The command addKey sends the TEE, which its fee is for.
    // forge-lint: disable-next-line(unsafe-typecast)
    bytes32 public constant KEY_GENERATE = bytes32("KEY_GENERATE");

    /// @notice The command deleteKey sends the TEE, which its fee is for.
    // forge-lint: disable-next-line(unsafe-typecast)
    bytes32 public constant KEY_DELETE = bytes32("KEY_DELETE");

    /// @notice The FlareTeeManager diamond.
    address public immutable flareTeeManager;

    /// @notice The extension the project is on.
    uint256 public immutable extensionId;

    /// @notice The extension's contract, whose setSigner creators reach through this one.
    IWalletSigners public immutable extensionContract;

    /// @notice The project, once createProject has created it.
    bytes32 public projectId;

    /// @notice Who may create wallets.
    mapping(address creator => bool) public creators;

    /// @notice The creator of each wallet: who may add its key and name its signer, while allowed.
    mapping(bytes32 walletId => address) public creatorOf;

    /// @notice The admins each new wallet gets: EOA keys, as FlareTeeManager requires.
    PublicKey[] internal adminKeys;
    uint64 public adminsThreshold;

    event ProjectCreated(bytes32 indexed projectId);
    event CreatorSet(address indexed creator, bool allowed);
    event AdminsSet(PublicKey[] admins, uint64 threshold);
    event WalletCreated(bytes32 indexed walletId, address indexed creator);
    event WalletCreatorSet(bytes32 indexed walletId, address indexed creator);

    error ProjectExists();
    error NoProject();
    error InvalidAdmins();
    error NotCreator(address account);
    error NotWalletCreator(bytes32 walletId);
    error UnknownWallet(bytes32 walletId);
    error FeeTooLow(uint256 fee);
    error RefundFailed();
    error RenounceDisabled();

    modifier onlyWalletCreator(bytes32 _walletId) {
        require(msg.sender == creatorOf[_walletId] && creators[msg.sender], NotWalletCreator(_walletId));
        _;
    }

    /// @param _flareTeeManager The FlareTeeManager diamond's address.
    /// @param _extensionId The extension the project will be on.
    /// @param _extensionContract The extension's contract, with setSigner.
    constructor(address _flareTeeManager, uint256 _extensionId, address _extensionContract) Ownable(msg.sender) {
        flareTeeManager = _flareTeeManager;
        extensionId = _extensionId;
        extensionContract = IWalletSigners(_extensionContract);
    }

    /// @notice Always reverts: without an owner, the project could never be handed on or paused.
    function renounceOwnership() public pure override {
        revert RenounceDisabled();
    }

    /// @notice Creates the project, once. The extension's owner must first allow this contract as a
    /// wallet project owner (OwnerAllowlist.addAllowedTeeWalletProjectOwners).
    function createProject() external onlyOwner returns (bytes32 _projectId) {
        require(projectId == bytes32(0), ProjectExists());
        _projectId = IWalletProjectManager(flareTeeManager).createProject(extensionId, KEY_TYPE_EVM, SIGNING_ALGO_ECDSA);
        projectId = _projectId;
        emit ProjectCreated(_projectId);
    }

    /// @notice Allows or stops `_creator` creating wallets. A creator stopped can no longer add keys
    /// to its wallets or name their signers, until allowed again or setWalletCreator hands them on.
    function setCreator(address _creator, bool _allowed) external onlyOwner {
        creators[_creator] = _allowed;
        emit CreatorSet(_creator, _allowed);
    }

    /// @notice Hands `_walletId` to `_creator`, an allowed creator, such as after its creator is stopped.
    function setWalletCreator(bytes32 _walletId, address _creator) external onlyOwner {
        require(creatorOf[_walletId] != address(0), UnknownWallet(_walletId));
        require(creators[_creator], NotCreator(_creator));
        creatorOf[_walletId] = _creator;
        emit WalletCreatorSet(_walletId, _creator);
    }

    /// @notice Sets the admins wallets created from now on get; earlier wallets keep theirs.
    /// At most MAX_WALLET_ADMINS distinct keys, as FlareTeeManager.setAdmins requires.
    function setAdmins(PublicKey[] calldata _admins, uint64 _threshold) external onlyOwner {
        require(_threshold > 0 && _threshold <= _admins.length, InvalidAdmins());
        require(_admins.length <= MAX_WALLET_ADMINS, InvalidAdmins());
        for (uint256 i = 0; i < _admins.length; i++) {
            for (uint256 j = 0; j < i; j++) {
                require(_admins[j].x != _admins[i].x || _admins[j].y != _admins[i].y, InvalidAdmins());
            }
        }
        delete adminKeys;
        for (uint256 i = 0; i < _admins.length; i++) {
            adminKeys.push(_admins[i]);
        }
        adminsThreshold = _threshold;
        emit AdminsSet(_admins, _threshold);
    }

    /// @notice The admins new wallets get.
    function admins() external view returns (PublicKey[] memory _admins, uint64 _threshold) {
        return (adminKeys, adminsThreshold);
    }

    /// @notice Creates a wallet with the current admins; each must then confirm it.
    function createWallet() external returns (bytes32 _walletId) {
        require(creators[msg.sender], NotCreator(msg.sender));
        require(projectId != bytes32(0), NoProject());
        require(adminKeys.length > 0, InvalidAdmins());
        _walletId = IWalletManager(flareTeeManager).createWallet(projectId);
        IWalletManager(flareTeeManager).setAdmins(_walletId, adminKeys, adminsThreshold);
        creatorOf[_walletId] = msg.sender;
        emit WalletCreated(_walletId, msg.sender);
    }

    /// @notice What addKey costs on `_teeId`.
    function quoteAddKey(address _teeId) public view returns (uint256) {
        return _quote(KEY_GENERATE, _teeId);
    }

    /// @notice What deleteKey costs on `_teeId`.
    function quoteDeleteKey(address _teeId) public view returns (uint256) {
        return _quote(KEY_DELETE, _teeId);
    }

    /// @notice Has `_teeId`, a machine of the extension in production, generate the wallet's key.
    /// The first call closes the wallet's initialization, so every admin must have confirmed.
    /// Pays quoteAddKey and refunds the rest; the creator can claim the fee back if the TEE never
    /// runs the instruction. Callable again for another TEE until a key is confirmed; only the first
    /// key confirmed counts, so a key added meanwhile is lost with its fee. More machines get the key
    /// by restore.
    function addKey(bytes32 _walletId, address _teeId)
        external
        payable
        onlyWalletCreator(_walletId)
        returns (uint64 _keyId)
    {
        if (IWalletManager(flareTeeManager).getWalletStatus(_walletId) == IWalletManager.WalletStatus.CREATED) {
            IWalletManager(flareTeeManager).closeWalletInitialization(_walletId);
            IWalletKeyManager(flareTeeManager).setMultisigThreshold(_walletId, 1);
        }
        uint256 fee = quoteAddKey(_teeId);
        require(msg.value >= fee, FeeTooLow(fee));
        _keyId = IWalletKeyManager(flareTeeManager).addKey{ value: fee }(_teeId, _walletId, msg.sender);
        _refund(fee);
    }

    /// @notice Confirms a key from the TEE's signed proof, which FlareTeeManager checks, so anyone may
    /// relay it; enables the wallet on its first key.
    function confirmKey(IWalletKeyManager.KeyExistence calldata _proof, Signature calldata _signature) external {
        require(creatorOf[_proof.walletId] != address(0), UnknownWallet(_proof.walletId));
        IWalletKeyManager(flareTeeManager).confirmKey(_proof, _signature);
        if (IWalletManager(flareTeeManager).getWalletStatus(_proof.walletId) == IWalletManager.WalletStatus.INITIALIZED)
        {
            IWalletManager(flareTeeManager).enableWallet(_proof.walletId);
        }
    }

    /// @notice Names who may have the extension's contract sign with `_walletId`.
    function setSigner(bytes32 _walletId, address _signer) external onlyWalletCreator(_walletId) {
        extensionContract.setSigner(_walletId, _signer);
    }

    /// @notice Names who, besides this contract, may copy the project's keys to other machines:
    /// FlareTeeManager's directBackup, directRestore, backupRestore and cleanUpTeeIds, and confirmKey
    /// for a restored key, take the project owner or its backup manager; this contract's confirmKey
    /// relays any proof from anyone. The zero address removes it.
    function setBackupManager(address _backupManager) external onlyOwner {
        IWalletProjectManager(flareTeeManager).setBackupManager(projectId, _backupManager);
    }

    /// @notice Lets `_pausers` pause the project's wallets with FlareTeeManager.pauseWallets directly.
    function addPausers(address[] calldata _pausers) external onlyOwner {
        IWalletProjectPause(flareTeeManager).addWalletProjectPausers(projectId, _pausers);
    }

    function removePausers(address[] calldata _pausers) external onlyOwner {
        IWalletProjectPause(flareTeeManager).removeWalletProjectPausers(projectId, _pausers);
    }

    /// @notice Lets `_unpausers` unpause the project's wallets with FlareTeeManager.unpauseWallets
    /// directly.
    function addUnpausers(address[] calldata _unpausers) external onlyOwner {
        IWalletProjectPause(flareTeeManager).addWalletProjectUnpausers(projectId, _unpausers);
    }

    function removeUnpausers(address[] calldata _unpausers) external onlyOwner {
        IWalletProjectPause(flareTeeManager).removeWalletProjectUnpausers(projectId, _unpausers);
    }

    /// @notice Pauses wallets in production.
    function pauseWallets(bytes32[] calldata _walletIds) external onlyOwner {
        IWalletProjectPause(flareTeeManager).pauseWallets(_walletIds);
    }

    /// @notice Puts paused wallets back in production.
    function unpauseWallets(bytes32[] calldata _walletIds) external onlyOwner {
        IWalletProjectPause(flareTeeManager).unpauseWallets(_walletIds);
    }

    /// @notice Has `_teeId` delete key `_keyId` of `_walletId`, such as from a compromised machine.
    /// Pays quoteDeleteKey and refunds the rest to the owner, who can claim the fee back if the TEE
    /// never runs the instruction.
    function deleteKey(address _teeId, bytes32 _walletId, uint64 _keyId) external payable onlyOwner {
        uint256 fee = quoteDeleteKey(_teeId);
        require(msg.value >= fee, FeeTooLow(fee));
        IWalletKeyManager(flareTeeManager).deleteKey{ value: fee }(_teeId, _walletId, _keyId, msg.sender);
        _refund(fee);
    }

    /// @notice Proposes `_next` as the project's owner; `_next` must be an allowed wallet project owner
    /// and call WalletProjectManager.confirmOwnership. The zero address cancels.
    function proposeProjectOwner(address _next) external onlyOwner {
        IWalletProjectManager(flareTeeManager).proposeNewOwner(projectId, _next);
    }

    function _quote(bytes32 _command, address _teeId) internal view returns (uint256) {
        address[] memory teeIds = new address[](1);
        teeIds[0] = _teeId;
        return IOperationFees(flareTeeManager).calculateFeeByTeeIds(WALLET_OP_TYPE, _command, teeIds);
    }

    // FlareTeeManager keeps all it is sent
    function _refund(uint256 _fee) internal {
        if (msg.value > _fee) {
            (bool ok,) = msg.sender.call{ value: msg.value - _fee }("");
            require(ok, RefundFailed());
        }
    }
}
