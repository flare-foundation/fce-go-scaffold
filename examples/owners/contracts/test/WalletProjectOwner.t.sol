// SPDX-License-Identifier: MIT
pragma solidity ^0.8.28;

import { Ownable } from "@openzeppelin-contracts/access/Ownable.sol";
import { IExtensionManager } from "flare-periphery/src/coston2/IExtensionManager.sol";
import { IMachineManager } from "flare-periphery/src/coston2/IMachineManager.sol";
import { IOperationFees } from "flare-periphery/src/coston2/IOperationFees.sol";
import { IOwnerAllowlist } from "flare-periphery/src/coston2/IOwnerAllowlist.sol";
import { PublicKey } from "flare-periphery/src/coston2/IPublicKey.sol";
import { Signature } from "flare-periphery/src/coston2/ISignature.sol";
import { ITeeCommonErrors } from "flare-periphery/src/coston2/ITeeCommonErrors.sol";
import { IWalletKeyManager } from "flare-periphery/src/coston2/IWalletKeyManager.sol";
import { IWalletManager, WALLET_OP_TYPE } from "flare-periphery/src/coston2/IWalletManager.sol";
import { IWalletProjectManager } from "flare-periphery/src/coston2/IWalletProjectManager.sol";
import { IWalletProjectPause } from "flare-periphery/src/coston2/IWalletProjectPause.sol";
import { Vm } from "forge-std/src/Vm.sol";
import { ISafe } from "../src/ISafe.sol";
import { WalletProjectOwner } from "../src/WalletProjectOwner.sol";
import { ForkTest } from "./ForkTest.sol";

/// @dev A fork has no machine in production, so the fee quotes and FlareTeeManager's addKey,
/// confirmKey, enableWallet and deleteKey are mocked where a test needs them to pass, and a wallet
/// reaches production by setting its status in storage; the rest is the real contract.
contract WalletProjectOwnerTest is ForkTest {
    uint256 internal constant FEE = 0.01 ether;

    WalletProjectOwner internal wpo;
    address internal owner = makeAddr("owner");
    address internal creator = makeAddr("creator");
    address internal stranger = makeAddr("stranger");
    address internal tee = makeAddr("tee");
    Vm.Wallet internal admin1;
    Vm.Wallet internal admin2;

    function setUp() public override {
        super.setUp();
        vm.prank(deployer);
        IExtensionManager(manager).addSupportedKeyTypes(extensionId, _keyTypes());
        vm.prank(owner);
        wpo = new WalletProjectOwner(manager, extensionId, address(ext));
        vm.prank(deployer);
        IOwnerAllowlist(manager).addAllowedTeeWalletProjectOwners(extensionId, _one(address(wpo)));

        admin1 = vm.createWallet("admin1");
        admin2 = vm.createWallet("admin2");
        PublicKey[] memory admins = new PublicKey[](2);
        admins[0] = _key(admin1);
        admins[1] = _key(admin2);
        vm.startPrank(owner);
        wpo.createProject();
        wpo.setCreator(creator, true);
        wpo.setAdmins(admins, 2);
        vm.stopPrank();
        vm.deal(creator, 1 ether);
    }

    function _key(Vm.Wallet memory _w) internal pure returns (PublicKey memory) {
        return PublicKey(bytes32(_w.publicKeyX), bytes32(_w.publicKeyY));
    }

    function _createWallet() internal returns (bytes32 _walletId) {
        vm.prank(creator);
        _walletId = wpo.createWallet();
    }

    function _confirmAdmins(bytes32 _walletId) internal {
        vm.prank(admin1.addr);
        IWalletManager(manager).confirmAdmin(_walletId);
        vm.prank(admin2.addr);
        IWalletManager(manager).confirmAdmin(_walletId);
    }

    function _mockFee() internal {
        _mockFee(wpo.KEY_GENERATE());
    }

    function _mockFee(bytes32 _command) internal {
        vm.mockCall(
            manager,
            abi.encodeCall(IOperationFees.calculateFeeByTeeIds, (WALLET_OP_TYPE, _command, _one(tee))),
            abi.encode(FEE)
        );
    }

    // WalletManager's storage: wallets[walletId].status, the low byte of the struct's second slot
    function _setStatus(bytes32 _walletId, IWalletManager.WalletStatus _s) internal {
        bytes32 base =
            keccak256(abi.encode(uint256(keccak256("tee.WalletManager.State")) - 1)) & ~bytes32(uint256(0xff));
        bytes32 slot = bytes32(uint256(keccak256(abi.encode(_walletId, uint256(base) + 1))) + 1);
        bytes32 v = vm.load(manager, slot);
        vm.store(manager, slot, (v & ~bytes32(uint256(0xff))) | bytes32(uint256(uint8(_s))));
        assertEq(uint8(_status(_walletId)), uint8(_s));
    }

    function _ids(bytes32 _id) internal pure returns (bytes32[] memory _out) {
        _out = new bytes32[](1);
        _out[0] = _id;
    }

    function _status(bytes32 _walletId) internal view returns (IWalletManager.WalletStatus) {
        return IWalletManager(manager).getWalletStatus(_walletId);
    }

    function test_CreateWallet() public {
        bytes32 projectId = wpo.projectId();
        assertEq(IWalletProjectManager(manager).getOwner(projectId), address(wpo));
        assertEq(IWalletProjectManager(manager).getExtensionId(projectId), extensionId);

        bytes32 walletId = _createWallet();
        assertEq(wpo.creatorOf(walletId), creator);
        assertEq(uint8(_status(walletId)), uint8(IWalletManager.WalletStatus.CREATED));
        (PublicKey[] memory admins, uint64 threshold) =
            IWalletManager(manager).getWalletAdminsPublicKeysAndThreshold(walletId);
        assertEq(admins.length, 2);
        assertEq(admins[1].x, bytes32(admin2.publicKeyX));
        assertEq(threshold, 2);
    }

    function test_OnlyCreators() public {
        vm.prank(stranger);
        vm.expectRevert(abi.encodeWithSelector(WalletProjectOwner.NotCreator.selector, stranger));
        wpo.createWallet();

        vm.prank(stranger);
        vm.expectRevert(abi.encodeWithSelector(Ownable.OwnableUnauthorizedAccount.selector, stranger));
        wpo.setCreator(stranger, true);

        vm.prank(owner);
        wpo.setCreator(creator, false);
        vm.prank(creator);
        vm.expectRevert(abi.encodeWithSelector(WalletProjectOwner.NotCreator.selector, creator));
        wpo.createWallet();
    }

    function test_CreateProjectOnce() public {
        vm.prank(owner);
        vm.expectRevert(WalletProjectOwner.ProjectExists.selector);
        wpo.createProject();

        // not allowed as a project owner
        vm.startPrank(owner);
        WalletProjectOwner other = new WalletProjectOwner(manager, extensionId, address(ext));
        vm.expectRevert(ITeeCommonErrors.OwnerNotAllowed.selector);
        other.createProject();
        vm.stopPrank();
    }

    function test_AddKeyNeedsEveryAdmin() public {
        bytes32 walletId = _createWallet();
        _mockFee();
        vm.prank(admin1.addr);
        IWalletManager(manager).confirmAdmin(walletId);
        vm.prank(creator);
        vm.expectRevert(abi.encodeWithSelector(IWalletManager.NotAllAdminsConfirmed.selector, admin2.addr));
        wpo.addKey{ value: FEE }(walletId, tee);
    }

    function test_AddKeyAndConfirm() public {
        bytes32 walletId = _createWallet();
        _confirmAdmins(walletId);
        _mockFee();
        bytes memory addKey = abi.encodeCall(IWalletKeyManager.addKey, (tee, walletId, creator));
        vm.mockCall(manager, addKey, abi.encode(uint64(0)));

        vm.prank(stranger);
        vm.expectRevert(abi.encodeWithSelector(WalletProjectOwner.NotWalletCreator.selector, walletId));
        wpo.addKey(walletId, tee);

        vm.prank(creator);
        vm.expectRevert(abi.encodeWithSelector(WalletProjectOwner.FeeTooLow.selector, FEE));
        wpo.addKey{ value: FEE - 1 }(walletId, tee);

        uint256 before = creator.balance;
        vm.expectCall(manager, FEE, addKey);
        vm.prank(creator);
        wpo.addKey{ value: FEE + 5 }(walletId, tee);
        assertEq(creator.balance, before - FEE);
        assertEq(uint8(_status(walletId)), uint8(IWalletManager.WalletStatus.INITIALIZED));
        (uint64 threshold,,) = IWalletKeyManager(manager).getWalletKeysInfo(walletId);
        assertEq(threshold, 1);

        // anyone relays the proof; the first key enables the wallet
        IWalletKeyManager.KeyExistence memory proof;
        proof.teeId = tee;
        proof.walletId = walletId;
        Signature memory sig = Signature(27, bytes32(uint256(1)), bytes32(uint256(2)));
        bytes memory confirmKey = abi.encodeCall(IWalletKeyManager.confirmKey, (proof, sig));
        bytes memory enable = abi.encodeCall(IWalletManager.enableWallet, (walletId));
        vm.mockCall(manager, confirmKey, "");
        vm.mockCall(manager, enable, "");
        vm.expectCall(manager, confirmKey);
        vm.expectCall(manager, enable);
        vm.prank(stranger);
        wpo.confirmKey(proof, sig);
    }

    // unmocked: each call reaches the real FlareTeeManager, which refuses only for want of a machine,
    // so the interface the mocks use matches the deployed one
    function test_RealCallsReachManager() public {
        bytes32 walletId = _createWallet();
        IWalletKeyManager.KeyExistence memory proof;
        proof.teeId = tee;
        proof.walletId = walletId;
        vm.expectRevert(IMachineManager.TeeNotFound.selector);
        wpo.confirmKey(proof, Signature(27, 0, 0));

        vm.prank(address(wpo));
        vm.expectRevert(ITeeCommonErrors.InvalidWalletStatus.selector);
        IWalletManager(manager).enableWallet(walletId);

        _confirmAdmins(walletId);
        _mockFee();
        vm.prank(creator);
        vm.expectRevert(IMachineManager.TeeNotFound.selector);
        wpo.addKey{ value: FEE }(walletId, tee);

        _mockFee(wpo.KEY_DELETE());
        vm.deal(owner, FEE);
        vm.prank(owner);
        vm.expectRevert(IMachineManager.TeeNotFound.selector);
        wpo.deleteKey{ value: FEE }(tee, walletId, 0);
    }

    function test_ConfirmKeyUnknownWallet() public {
        IWalletKeyManager.KeyExistence memory proof;
        proof.walletId = keccak256("other");
        vm.expectRevert(abi.encodeWithSelector(WalletProjectOwner.UnknownWallet.selector, proof.walletId));
        wpo.confirmKey(proof, Signature(27, 0, 0));
    }

    function test_SetSigner() public {
        bytes32 walletId = _createWallet();
        vm.prank(stranger);
        vm.expectRevert(abi.encodeWithSelector(WalletProjectOwner.NotWalletCreator.selector, walletId));
        wpo.setSigner(walletId, stranger);

        vm.prank(creator);
        wpo.setSigner(walletId, stranger);
        assertEq(ext.signers(walletId), stranger);
    }

    // a creator stopped loses its wallets until the owner hands them to another
    function test_StoppedCreator() public {
        bytes32 walletId = _createWallet();
        _confirmAdmins(walletId);
        address next = makeAddr("next");
        vm.deal(next, 1 ether);
        vm.prank(owner);
        wpo.setCreator(creator, false);

        vm.prank(creator);
        vm.expectRevert(abi.encodeWithSelector(WalletProjectOwner.NotWalletCreator.selector, walletId));
        wpo.setSigner(walletId, creator);
        vm.prank(creator);
        vm.expectRevert(abi.encodeWithSelector(WalletProjectOwner.NotWalletCreator.selector, walletId));
        wpo.addKey{ value: FEE }(walletId, tee);

        vm.prank(stranger);
        vm.expectRevert(abi.encodeWithSelector(Ownable.OwnableUnauthorizedAccount.selector, stranger));
        wpo.setWalletCreator(walletId, next);
        vm.prank(owner);
        vm.expectRevert(abi.encodeWithSelector(WalletProjectOwner.NotCreator.selector, next));
        wpo.setWalletCreator(walletId, next);
        bytes32 unknown = keccak256("other");
        vm.prank(owner);
        vm.expectRevert(abi.encodeWithSelector(WalletProjectOwner.UnknownWallet.selector, unknown));
        wpo.setWalletCreator(unknown, next);

        vm.startPrank(owner);
        wpo.setCreator(next, true);
        vm.expectEmit(address(wpo));
        emit WalletProjectOwner.WalletCreatorSet(walletId, next);
        wpo.setWalletCreator(walletId, next);
        vm.stopPrank();
        assertEq(wpo.creatorOf(walletId), next);

        vm.prank(next);
        wpo.setSigner(walletId, next);
        assertEq(ext.signers(walletId), next);
        _mockFee();
        bytes memory addKey = abi.encodeCall(IWalletKeyManager.addKey, (tee, walletId, next));
        vm.mockCall(manager, addKey, abi.encode(uint64(0)));
        vm.expectCall(manager, FEE, addKey);
        vm.prank(next);
        wpo.addKey{ value: FEE }(walletId, tee);

        // allowed again, the old creator still doesn't get the wallet back
        vm.prank(owner);
        wpo.setCreator(creator, true);
        vm.prank(creator);
        vm.expectRevert(abi.encodeWithSelector(WalletProjectOwner.NotWalletCreator.selector, walletId));
        wpo.setSigner(walletId, creator);
    }

    function test_SetBackupManager() public {
        bytes32 projectId = wpo.projectId();
        address manager2 = makeAddr("backupManager");
        vm.prank(stranger);
        vm.expectRevert(abi.encodeWithSelector(Ownable.OwnableUnauthorizedAccount.selector, stranger));
        wpo.setBackupManager(manager2);

        vm.prank(owner);
        wpo.setBackupManager(manager2);
        assertEq(IWalletProjectManager(manager).getBackupManager(projectId), manager2);
        vm.prank(owner);
        wpo.setBackupManager(address(0));
        assertEq(IWalletProjectManager(manager).getBackupManager(projectId), address(0));
    }

    function test_ProjectHandover() public {
        bytes32 projectId = wpo.projectId();
        address next = makeAddr("next");
        vm.prank(owner);
        vm.expectRevert(ITeeCommonErrors.OwnerNotAllowed.selector);
        wpo.proposeProjectOwner(next);

        vm.prank(deployer);
        IOwnerAllowlist(manager).addAllowedTeeWalletProjectOwners(extensionId, _one(next));
        vm.prank(owner);
        wpo.proposeProjectOwner(next);
        vm.prank(next);
        IWalletProjectManager(manager).confirmOwnership(projectId);
        assertEq(IWalletProjectManager(manager).getOwner(projectId), next);

        vm.prank(creator);
        vm.expectRevert(ITeeCommonErrors.OnlyOwner.selector);
        wpo.createWallet();
    }

    function test_RenounceDisabled() public {
        vm.prank(owner);
        vm.expectRevert(WalletProjectOwner.RenounceDisabled.selector);
        wpo.renounceOwnership();
        assertEq(wpo.owner(), owner);
    }

    // FlareTeeManager.setAdmins would refuse them at createWallet
    function test_SetAdminsRefusesWhatManagerRefuses() public {
        PublicKey[] memory dup = new PublicKey[](2);
        dup[0] = _key(admin1);
        dup[1] = _key(admin1);
        vm.startPrank(owner);
        vm.expectRevert(WalletProjectOwner.InvalidAdmins.selector);
        wpo.setAdmins(dup, 1);

        PublicKey[] memory many = new PublicKey[](51);
        for (uint256 i = 0; i < many.length; i++) {
            many[i] = PublicKey(bytes32(i + 1), bytes32(i + 1));
        }
        vm.expectRevert(WalletProjectOwner.InvalidAdmins.selector);
        wpo.setAdmins(many, 1);
        vm.stopPrank();

        (PublicKey[] memory admins,) = wpo.admins();
        assertEq(admins.length, 2);
    }

    function test_PausersAndUnpausers() public {
        bytes32 projectId = wpo.projectId();
        address pauser = makeAddr("pauser");
        vm.prank(stranger);
        vm.expectRevert(abi.encodeWithSelector(Ownable.OwnableUnauthorizedAccount.selector, stranger));
        wpo.addPausers(_one(pauser));

        vm.startPrank(owner);
        wpo.addPausers(_one(pauser));
        wpo.addUnpausers(_one(pauser));
        vm.stopPrank();
        assertTrue(IWalletProjectPause(manager).isWalletProjectPauser(projectId, pauser));
        assertTrue(IWalletProjectPause(manager).isWalletProjectUnpauser(projectId, pauser));

        vm.startPrank(owner);
        wpo.removePausers(_one(pauser));
        wpo.removeUnpausers(_one(pauser));
        vm.stopPrank();
        assertFalse(IWalletProjectPause(manager).isWalletProjectPauser(projectId, pauser));
        assertFalse(IWalletProjectPause(manager).isWalletProjectUnpauser(projectId, pauser));
    }

    function test_PauseAndUnpause() public {
        bytes32 walletId = _createWallet();
        address pauser = makeAddr("pauser");
        address unpauser = makeAddr("unpauser");
        vm.startPrank(owner);
        wpo.addPausers(_one(pauser));
        wpo.addUnpausers(_one(unpauser));
        vm.stopPrank();

        // only a wallet in production pauses
        vm.prank(owner);
        vm.expectRevert(ITeeCommonErrors.InvalidWalletStatus.selector);
        wpo.pauseWallets(_ids(walletId));
        _setStatus(walletId, IWalletManager.WalletStatus.PRODUCTION);

        vm.prank(stranger);
        vm.expectRevert(abi.encodeWithSelector(Ownable.OwnableUnauthorizedAccount.selector, stranger));
        wpo.pauseWallets(_ids(walletId));
        vm.prank(stranger);
        vm.expectRevert(abi.encodeWithSelector(ITeeCommonErrors.NotOwnerOrPauser.selector, stranger));
        IWalletProjectPause(manager).pauseWallets(_ids(walletId));

        vm.prank(owner);
        wpo.pauseWallets(_ids(walletId));
        assertEq(uint8(_status(walletId)), uint8(IWalletManager.WalletStatus.PAUSED));
        vm.prank(owner);
        wpo.unpauseWallets(_ids(walletId));
        assertEq(uint8(_status(walletId)), uint8(IWalletManager.WalletStatus.PRODUCTION));

        // the listed ones, directly
        vm.prank(unpauser);
        vm.expectRevert(abi.encodeWithSelector(ITeeCommonErrors.NotOwnerOrPauser.selector, unpauser));
        IWalletProjectPause(manager).pauseWallets(_ids(walletId));
        vm.prank(pauser);
        IWalletProjectPause(manager).pauseWallets(_ids(walletId));
        assertEq(uint8(_status(walletId)), uint8(IWalletManager.WalletStatus.PAUSED));
        vm.prank(unpauser);
        IWalletProjectPause(manager).unpauseWallets(_ids(walletId));
        assertEq(uint8(_status(walletId)), uint8(IWalletManager.WalletStatus.PRODUCTION));
    }

    function test_DeleteKey() public {
        bytes32 walletId = _createWallet();
        _mockFee(wpo.KEY_DELETE());
        bytes memory deleteKey = abi.encodeCall(IWalletKeyManager.deleteKey, (tee, walletId, 3, owner));
        vm.mockCall(manager, deleteKey, "");
        vm.deal(owner, 1 ether);
        vm.deal(creator, 1 ether);

        vm.prank(creator);
        vm.expectRevert(abi.encodeWithSelector(Ownable.OwnableUnauthorizedAccount.selector, creator));
        wpo.deleteKey{ value: FEE }(tee, walletId, 3);

        vm.prank(owner);
        vm.expectRevert(abi.encodeWithSelector(WalletProjectOwner.FeeTooLow.selector, FEE));
        wpo.deleteKey{ value: FEE - 1 }(tee, walletId, 3);

        vm.expectCall(manager, FEE, deleteKey);
        vm.prank(owner);
        wpo.deleteKey{ value: FEE + 5 }(tee, walletId, 3);
        assertEq(owner.balance, 1 ether - FEE);
    }

    // a Safe takes the contract over, then pays a fee through it
    function test_SafeOwner() public {
        address[] memory signers = new address[](2);
        (signers[0], signers[1]) = (makeAddr("alice"), makeAddr("bob"));
        ISafe safe = _newSafe(signers, 2);
        vm.prank(owner);
        wpo.transferOwnership(address(safe));
        _safeCall(safe, address(wpo), 0, abi.encodeCall(wpo.acceptOwnership, ()));
        assertEq(wpo.owner(), address(safe));

        bytes32 walletId = _createWallet();
        _mockFee(wpo.KEY_DELETE());
        bytes memory deleteKey = abi.encodeCall(IWalletKeyManager.deleteKey, (tee, walletId, 0, address(safe)));
        vm.mockCall(manager, deleteKey, "");
        vm.deal(address(safe), 1 ether);
        vm.expectCall(manager, FEE, deleteKey);
        _safeCall(safe, address(wpo), FEE + 5, abi.encodeCall(wpo.deleteKey, (tee, walletId, 0)));
        assertEq(address(safe).balance, 1 ether - FEE);
    }
}
