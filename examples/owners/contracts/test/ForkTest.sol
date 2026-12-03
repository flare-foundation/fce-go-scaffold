// SPDX-License-Identifier: MIT
pragma solidity ^0.8.28;

import { Ownable, Ownable2Step } from "@openzeppelin-contracts/access/Ownable2Step.sol";
import { IExtensionManager } from "flare-periphery/src/coston2/IExtensionManager.sol";
import { ITeeExtensionStateVerifier } from "flare-periphery/src/coston2/ITeeExtensionStateVerifier.sol";
import { IWalletManager } from "flare-periphery/src/coston2/IWalletManager.sol";
import { IWalletProjectManager } from "flare-periphery/src/coston2/IWalletProjectManager.sol";
import { Test } from "forge-std/src/Test.sol";
import { ManagerScript } from "../script/ManagerScript.sol";
import { SafeTx } from "../script/SafeTx.s.sol";
import { ISafe } from "../src/ISafe.sol";
import { IWalletSigners } from "../src/WalletProjectOwner.sol";

interface ISafeSetup {
    function setup(
        address[] calldata _owners,
        uint256 _threshold,
        address _to,
        bytes calldata _data,
        address _fallbackHandler,
        address _paymentToken,
        uint256 _payment,
        address payable _paymentReceiver
    ) external;
}

interface ISafeProxyFactory {
    function createProxyWithNonce(address _singleton, bytes memory _initializer, uint256 _saltNonce)
        external
        returns (address);
}

/// @notice Stands in for an extension's contract: Ownable2Step, with the wallets example's setSigner.
contract ExtensionContract is Ownable2Step, IWalletSigners {
    address public immutable manager;
    mapping(bytes32 walletId => address) public signers;

    error OnlyProjectOwner(bytes32 walletId);

    constructor(address _manager) Ownable(msg.sender) {
        manager = _manager;
    }

    function setSigner(bytes32 _walletId, address _signer) external {
        bytes32 projectId = IWalletManager(manager).getWalletProjectId(_walletId);
        require(msg.sender == IWalletProjectManager(manager).getOwner(projectId), OnlyProjectOwner(_walletId));
        signers[_walletId] = _signer;
    }
}

/// @notice A fork of the chain at FCE_FORK_URL, with its real FlareTeeManager and Safe contracts;
/// skipped unless FCE_FORK_URL is set (make test-fork sets it).
abstract contract ForkTest is Test {
    // Safe v1.4.1 and v1.3.0, at their usual addresses
    ISafeProxyFactory internal constant SAFE_FACTORY = ISafeProxyFactory(0x4e1DCf7AD4e460CfD30791CCC4F9c8a4f820ec67);
    address internal constant SAFE_L2 = 0x29fcB43b46531BcA003ddC8FCB67FFE91900C762;
    ISafeProxyFactory internal constant SAFE_FACTORY_130 =
        ISafeProxyFactory(0xa6B71E26C5e0845f74c812102Ca7114b6a896AB2);
    address internal constant SAFE_L2_130 = 0x3E5c63644E683549055b9Be8653de26E0B4CD36E;
    // forge-lint: disable-next-line(unsafe-typecast)
    bytes32 internal constant KEY_TYPE_EVM = bytes32("EVM");

    address internal manager;
    address internal deployer = makeAddr("deployer");
    ExtensionContract internal ext;
    uint256 internal extensionId;
    SafeTx internal safeTx;

    function setUp() public virtual {
        string memory url = vm.envOr("FCE_FORK_URL", string(""));
        if (bytes(url).length == 0) {
            vm.skip(true, "FCE_FORK_URL not set: make test-fork");
            return;
        }
        vm.createSelectFork(url);
        manager = new Lookup().manager();
        safeTx = new SafeTx();

        vm.startPrank(deployer);
        ext = new ExtensionContract(manager);
        extensionId = IExtensionManager(manager).register(ITeeExtensionStateVerifier(address(0)), address(ext));
        vm.stopPrank();
    }

    function _newSafe(address[] memory _owners, uint256 _threshold) internal returns (ISafe) {
        return _newSafe(SAFE_FACTORY, SAFE_L2, _owners, _threshold);
    }

    function _newSafe(ISafeProxyFactory _factory, address _singleton, address[] memory _owners, uint256 _threshold)
        internal
        returns (ISafe)
    {
        bytes memory init = abi.encodeCall(
            ISafeSetup.setup, (_owners, _threshold, address(0), "", address(0), address(0), 0, payable(address(0)))
        );
        return ISafe(_factory.createProxyWithNonce(_singleton, init, uint256(keccak256(abi.encode(_owners)))));
    }

    // SafeTx's approvals: threshold-many owners approve, a non-owner executes
    function _safeCall(ISafe _safe, address _to, uint256 _value, bytes memory _data) internal {
        bytes32 hash = safeTx.txHash(_safe, _to, _value, _data);
        address[] memory owners = _safe.getOwners();
        for (uint256 i = 0; i < _safe.getThreshold(); i++) {
            vm.prank(owners[i]);
            _safe.approveHash(hash);
        }
        bytes memory sigs = safeTx.signatures(_safe, hash, address(this));
        assertTrue(_safe.execTransaction(_to, _value, _data, 0, 0, 0, 0, address(0), payable(address(0)), sigs));
    }

    function _one(address _a) internal pure returns (address[] memory _out) {
        _out = new address[](1);
        _out[0] = _a;
    }

    function _keyTypes() internal pure returns (bytes32[] memory _out) {
        _out = new bytes32[](1);
        _out[0] = KEY_TYPE_EVM;
    }
}

contract Lookup is ManagerScript { }
