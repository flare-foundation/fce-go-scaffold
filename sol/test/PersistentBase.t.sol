// SPDX-License-Identifier: MIT
pragma solidity ^0.8.28;

import { Ownable } from "@openzeppelin-contracts/access/Ownable.sol";
import { MessageHashUtils } from "@openzeppelin-contracts/utils/cryptography/MessageHashUtils.sol";
import { IMachineManager } from "flare-periphery/src/coston2/IMachineManager.sol";
import { IWalletManager } from "flare-periphery/src/coston2/IWalletManager.sol";
import { Test } from "forge-std/src/Test.sol";
import { PersistentBase } from "../src/PersistentBase.sol";
import { MockFlareTeeManager } from "./MockFlareTeeManager.sol";
import { TestPersistent } from "./TestPersistent.sol";

contract PersistentBaseTest is Test {
    MockFlareTeeManager internal manager;
    TestPersistent internal ext;
    uint256 internal fee;
    address internal tee;
    uint256 internal teeKey;
    address internal next;
    uint256 internal nextKey;

    bytes32 internal constant PROJECT = keccak256("project");
    bytes32 internal constant WALLET = keccak256("wallet");
    string internal constant URL = "https://store.example/log";

    function setUp() public {
        manager = new MockFlareTeeManager();
        ext = new TestPersistent(address(manager));
        manager.setInstructionsSender(address(ext));
        ext.setExtensionId(manager.EXTENSION_ID());
        fee = manager.FEE_PER_TEE();
        (tee, teeKey) = makeAddrAndKey("tee");
        (next, nextKey) = makeAddrAndKey("next");
        manager.setTee(tee, manager.EXTENSION_ID(), IMachineManager.TeeStatus.PRODUCTION);
        manager.setTee(next, manager.EXTENSION_ID(), IMachineManager.TeeStatus.PRODUCTION);
        _project(PROJECT, manager.EXTENSION_ID(), ext.KEY_TYPE_EVM(), ext.SIGNING_ALGO_ECDSA());
        manager.setWallet(WALLET, PROJECT, IWalletManager.WalletStatus.PRODUCTION, new address[](0), 0, 0);
        address[] memory holders = new address[](1);
        holders[0] = tee;
        manager.setWalletKey(WALLET, 3, holders);
    }

    function _project(bytes32 _id, uint256 _extensionId, bytes32 _keyType, bytes32 _algo) internal {
        manager.setProject(_id, address(this), _extensionId, _keyType, _algo);
    }

    function _ready() internal {
        ext.setStorageKey(WALLET, 3);
        ext.setStoreUrl(URL);
    }

    function _sign(uint256 _key, bytes32 _digest) internal pure returns (bytes memory) {
        (uint8 v, bytes32 r, bytes32 s) = vm.sign(_key, MessageHashUtils.toEthSignedMessageHash(_digest));
        return abi.encodePacked(r, s, v);
    }

    function _commit(uint256 _key, uint64 _epoch, uint64 _seq, bytes32 _head) internal {
        ext.commit(_epoch, _seq, _head, _sign(_key, ext.checkpointDigest(_epoch, _seq, _head)));
    }

    function test_SetStorageKey() public {
        ext.setStorageKey(WALLET, 3);
        assertEq(ext.walletId(), WALLET);
        assertEq(ext.keyId(), 3);
    }

    function test_RevertWhen_StorageKeyTwice() public {
        ext.setStorageKey(WALLET, 3);
        vm.expectRevert(abi.encodeWithSelector(PersistentBase.StorageKeyAlreadySet.selector, WALLET));
        ext.setStorageKey(WALLET, 4);
    }

    function test_RevertWhen_StorageKeyMissing() public {
        vm.expectRevert(abi.encodeWithSelector(PersistentBase.NoSuchKey.selector, WALLET, 4));
        ext.setStorageKey(WALLET, 4);
    }

    function test_RevertWhen_StorageKeyOfAnotherExtension() public {
        _project(PROJECT, manager.EXTENSION_ID() + 1, ext.KEY_TYPE_EVM(), ext.SIGNING_ALGO_ECDSA());
        vm.expectRevert(abi.encodeWithSelector(PersistentBase.NotThisExtension.selector, WALLET));
        ext.setStorageKey(WALLET, 3);
    }

    function test_RevertWhen_StorageKeyNotEvm() public {
        _project(PROJECT, manager.EXTENSION_ID(), "XRP", ext.SIGNING_ALGO_ECDSA());
        vm.expectRevert(abi.encodeWithSelector(PersistentBase.NotAnEvmSigningKey.selector, WALLET));
        ext.setStorageKey(WALLET, 3);
    }

    function test_RevertWhen_NotOwner() public {
        _ready();
        address stranger = makeAddr("stranger");
        vm.deal(stranger, 1 ether);
        vm.startPrank(stranger);
        vm.expectRevert(abi.encodeWithSelector(Ownable.OwnableUnauthorizedAccount.selector, stranger));
        ext.setStorageKey(WALLET, 3);
        vm.expectRevert(abi.encodeWithSelector(Ownable.OwnableUnauthorizedAccount.selector, stranger));
        ext.setStoreUrl(URL);
        vm.expectRevert(abi.encodeWithSelector(Ownable.OwnableUnauthorizedAccount.selector, stranger));
        ext.setWriter{ value: fee }(tee);
        vm.expectRevert(abi.encodeWithSelector(Ownable.OwnableUnauthorizedAccount.selector, stranger));
        ext.freeze{ value: fee }();
        vm.stopPrank();
    }

    function test_SetWriterSendsActivate() public {
        _ready();
        assertEq(ext.quoteSetWriter(tee), fee);
        ext.setWriter{ value: fee }(tee);

        assertEq(ext.writer(), tee);
        assertEq(ext.epoch(), 1);
        (bytes32 opType, bytes32 opCommand,,,) = manager.sent();
        assertEq(opType, ext.OP_TYPE_PERSIST());
        assertEq(opCommand, ext.OP_COMMAND_ACTIVATE());
        assertEq(manager.sentTeeIds(), _tees(tee));
        assertEq(
            manager.sentMessage(),
            abi.encode(block.chainid, address(ext), uint64(1), uint64(0), bytes32(0), WALLET, uint64(3), URL)
        );
    }

    function test_RevertWhen_SetWriterUnready() public {
        vm.expectRevert(PersistentBase.StorageKeyNotSet.selector);
        ext.setWriter{ value: fee }(tee);
        ext.setStorageKey(WALLET, 3);
        vm.expectRevert(PersistentBase.StoreUrlNotSet.selector);
        ext.setWriter{ value: fee }(tee);
    }

    function test_RevertWhen_FreezeWithoutWriter() public {
        vm.expectRevert(PersistentBase.NoWriter.selector);
        ext.freeze{ value: fee }();
    }

    function test_Commit() public {
        _ready();
        ext.setWriter{ value: fee }(tee);
        _commit(teeKey, 1, 2, keccak256("head 2"));
        assertEq(ext.committedSeq(), 2);
        assertEq(ext.committedHead(), keccak256("head 2"));

        // anyone may commit
        vm.prank(makeAddr("keeper"));
        _commit(teeKey, 1, 5, keccak256("head 5"));
        assertEq(ext.committedSeq(), 5);
    }

    function test_RevertWhen_CommitNotNewer() public {
        _ready();
        ext.setWriter{ value: fee }(tee);
        _commit(teeKey, 1, 2, keccak256("head 2"));
        bytes32 head = keccak256("other head 2");
        bytes memory sig = _sign(teeKey, ext.checkpointDigest(1, 2, head));
        vm.expectRevert(abi.encodeWithSelector(PersistentBase.NotNewer.selector, 2, 2));
        ext.commit(1, 2, head, sig);
    }

    function test_RevertWhen_CommitByAnotherTee() public {
        _ready();
        ext.setWriter{ value: fee }(tee);
        bytes32 head = keccak256("head");
        bytes memory sig = _sign(nextKey, ext.checkpointDigest(1, 1, head));
        vm.expectRevert(abi.encodeWithSelector(PersistentBase.NotTheWriter.selector, next, tee));
        ext.commit(1, 1, head, sig);
    }

    // A checkpoint signed for one contract doesn't commit on another.
    function test_RevertWhen_CommitForAnotherContract() public {
        _ready();
        ext.setWriter{ value: fee }(tee);
        TestPersistent other = new TestPersistent(address(manager));
        bytes32 head = keccak256("head");
        bytes memory sig = _sign(teeKey, other.checkpointDigest(1, 1, head));
        vm.expectRevert();
        ext.commit(1, 1, head, sig);
    }

    // A handover: freeze, commit the old writer's last checkpoint, then a new epoch from it, where
    // the old writer's checkpoints no longer commit.
    function test_Handover() public {
        _ready();
        ext.setWriter{ value: fee }(tee);
        ext.freeze{ value: fee }();
        (, bytes32 opCommand,,,) = manager.sent();
        assertEq(opCommand, ext.OP_COMMAND_FREEZE());
        assertEq(manager.sentMessage(), abi.encode(uint64(1)));

        _commit(teeKey, 1, 4, keccak256("head 4"));
        ext.setWriter{ value: fee }(next);
        assertEq(ext.epoch(), 2);
        assertEq(
            manager.sentMessage(),
            abi.encode(block.chainid, address(ext), uint64(2), uint64(4), keccak256("head 4"), WALLET, uint64(3), URL)
        );

        bytes32 head = keccak256("head 5");
        bytes memory sig = _sign(teeKey, ext.checkpointDigest(1, 5, head));
        vm.expectRevert(abi.encodeWithSelector(PersistentBase.WrongEpoch.selector, 1, 2));
        ext.commit(1, 5, head, sig);
        sig = _sign(teeKey, ext.checkpointDigest(2, 5, head));
        vm.expectRevert(abi.encodeWithSelector(PersistentBase.NotTheWriter.selector, tee, next));
        ext.commit(2, 5, head, sig);
        _commit(nextKey, 2, 5, head);
        assertEq(ext.committedSeq(), 5);
    }

    function test_FrozenRefusesWrites() public {
        _ready();
        ext.setWriter{ value: fee }(tee);
        ext.write{ value: fee }();
        ext.freeze{ value: fee }();
        assertTrue(ext.frozen());
        vm.expectRevert(PersistentBase.Frozen.selector);
        ext.write{ value: fee }();
        ext.read{ value: fee }();
        ext.freeze{ value: fee }();

        ext.setWriter{ value: fee }(next);
        assertFalse(ext.frozen());
        ext.write{ value: fee }();
    }

    function test_QuoteWrite() public {
        (bytes32 opType, bytes32 opCommand) = (ext.OP_TYPE_PERSIST(), ext.OP_COMMAND_FREEZE());
        vm.expectRevert(PersistentBase.NoWriter.selector);
        ext.quoteWrite(opType, opCommand);
        _ready();
        ext.setWriter{ value: fee }(tee);
        ext.setProjectFee(7);
        assertEq(ext.quoteWrite(opType, opCommand), fee + 7);
    }

    function _tees(address _a) internal pure returns (address[] memory t) {
        t = new address[](1);
        t[0] = _a;
    }
}
