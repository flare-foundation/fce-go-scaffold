// SPDX-License-Identifier: MIT
pragma solidity ^0.8.28;

import { Ownable } from "@openzeppelin-contracts/access/Ownable.sol";
import { ECDSA } from "@openzeppelin-contracts/utils/cryptography/ECDSA.sol";
import { MessageHashUtils } from "@openzeppelin-contracts/utils/cryptography/MessageHashUtils.sol";
import { PersistentBase } from "fcc-extension-scaffold/src/PersistentBase.sol";
import { MockFlareTeeManager } from "fcc-extension-scaffold/test/MockFlareTeeManager.sol";
import { IFlareContractRegistry } from "flare-periphery/src/coston2/IFlareContractRegistry.sol";
import { IMachineManager } from "flare-periphery/src/coston2/IMachineManager.sol";
import { IWalletManager } from "flare-periphery/src/coston2/IWalletManager.sol";
import { Test } from "forge-std/src/Test.sol";
import { Deploy } from "../script/Deploy.s.sol";
import { PostRegister } from "../script/PostRegister.s.sol";
import { InstructionSender } from "../src/InstructionSender.sol";

contract InstructionSenderTest is Test {
    MockFlareTeeManager internal manager;
    InstructionSender internal sender;
    uint256 internal fee;
    address internal tee;
    uint256 internal teeKey;
    address internal alice = 0x00000000000000000000000000000000000A11cE;
    address internal bob = 0x0000000000000000000000000000000000000B0b;

    // the Go fixtures' deployment: fakenode's wallet, chain and contract
    bytes32 internal constant WALLET = keccak256("fakenode wallet");
    bytes32 internal constant PROJECT = keccak256("project");
    address internal constant FAKE_TEE = 0x2c7536E3605D9C16a7a3D7b1898e529396a65c23;
    address internal constant FIXTURE_CONTRACT = 0x00000000000000000000000000000000C0FFEE01;
    string internal constant FIXTURE_STORE = "https://store.invalid/capsule";

    bytes internal constant CT = "a ciphertext";

    function setUp() public {
        manager = new MockFlareTeeManager();
        sender = new InstructionSender(address(manager));
        _ready(sender);
        fee = manager.FEE_PER_TEE();
        (tee, teeKey) = makeAddrAndKey("tee");
        manager.setTee(tee, manager.EXTENSION_ID(), IMachineManager.TeeStatus.PRODUCTION);
        sender.setWriter{ value: fee }(tee);
        vm.deal(alice, 1 ether);
        vm.deal(bob, 1 ether);
    }

    function _ready(InstructionSender _s) internal {
        manager.setInstructionsSender(address(_s));
        _s.setExtensionId(manager.EXTENSION_ID());
        manager.setProject(PROJECT, address(this), manager.EXTENSION_ID(), _s.KEY_TYPE_EVM(), _s.SIGNING_ALGO_ECDSA());
        manager.setWallet(WALLET, PROJECT, IWalletManager.WalletStatus.PRODUCTION, new address[](0), 0, 0);
        manager.setWalletKey(WALLET, 0, new address[](0));
        _s.setStorageKey(WALLET, 0);
        _s.setStoreUrl(FIXTURE_STORE);
    }

    function _seal(address _owner, bytes memory _ct) internal returns (uint64 _id) {
        vm.prank(_owner);
        (_id,) = sender.seal{ value: fee }(_ct, 1 days);
    }

    // The contract builds exactly the payloads the Go side handles, the conformance fixtures', and
    // the TEE's checkpoint signature is over the digest it checks.
    function test_MatchesTheFixtures() public {
        vm.chainId(114);
        deployCodeTo("InstructionSender.sol", abi.encode(address(manager)), FIXTURE_CONTRACT);
        sender = InstructionSender(FIXTURE_CONTRACT);
        _ready(sender);
        manager.setTees(_one(FAKE_TEE));

        sender.setWriter{ value: fee }(FAKE_TEE);
        _assertSent("03-activate");

        string memory fixture = vm.readFile("../conformance/02-seal-inactive.json");
        (uint64 id, address owner, bytes memory ct) =
            abi.decode(vm.parseJsonBytes(fixture, ".message"), (uint64, address, bytes));
        assertEq(_seal(owner, ct), id, "the fixture's is the contract's first capsule");
        _assertSent("02-seal-inactive");

        vm.prank(owner);
        sender.release{ value: fee }(id);
        _assertSent("01-release-inactive");

        sender.freeze{ value: fee }();
        _assertSent("09-freeze");
        fixture = vm.readFile("../conformance/09-freeze.json");
        (uint64 epoch, uint64 seq, bytes32 head, bytes memory sig) =
            abi.decode(vm.parseJsonBytes(fixture, ".result.data"), (uint64, uint64, bytes32, bytes));
        bytes32 digest = MessageHashUtils.toEthSignedMessageHash(sender.checkpointDigest(epoch, seq, head));
        assertEq(ECDSA.recover(digest, sig), FAKE_TEE);
    }

    function _assertSent(string memory _name) internal view {
        string memory fixture = vm.readFile(string.concat("../conformance/", _name, ".json"));
        (bytes32 opType, bytes32 opCommand,,,) = manager.sent();
        assertEq(opType, _opName(vm.parseJsonString(fixture, ".opType")), _name);
        assertEq(opCommand, _opName(vm.parseJsonString(fixture, ".opCommand")), _name);
        assertEq(manager.sentMessage(), vm.parseJsonBytes(fixture, ".message"), _name);
    }

    function test_Seal() public {
        vm.expectEmit(true, true, false, false, address(sender));
        emit InstructionSender.Sealed(1, alice, 0, bytes32(0));
        assertEq(_seal(alice, CT), 1);
        assertEq(_seal(bob, CT), 2);

        (bytes32 opType, bytes32 opCommand,,, address claimBack) = manager.sent();
        assertEq(opType, sender.OP_TYPE_CAPSULE());
        assertEq(opCommand, sender.OP_COMMAND_SEAL());
        assertEq(claimBack, bob);
        assertEq(manager.sentTeeIds(), _one(tee));
        assertEq(manager.sentMessage(), abi.encode(uint64(2), bob, CT));
        (address owner, uint64 period, uint64 releaseAt, bytes32 h) = sender.capsules(1);
        assertEq(owner, alice);
        assertEq(period, 1 days);
        assertEq(releaseAt, block.timestamp + 1 days);
        assertEq(h, keccak256(CT));
    }

    function test_RevertWhen_SealOutOfRange() public {
        vm.startPrank(alice);
        vm.expectRevert(abi.encodeWithSelector(InstructionSender.CiphertextTooLarge.selector, 4210));
        sender.seal{ value: fee }(new bytes(4210), 1 days);
        vm.expectRevert(abi.encodeWithSelector(InstructionSender.PeriodOutOfRange.selector, 1 hours - 1));
        sender.seal{ value: fee }(CT, 1 hours - 1);
        vm.expectRevert(abi.encodeWithSelector(InstructionSender.PeriodOutOfRange.selector, 3650 days + 1));
        sender.seal{ value: fee }(CT, 3650 days + 1);
        vm.stopPrank();
    }

    function test_RevertWhen_NoWriter() public {
        InstructionSender fresh = new InstructionSender(address(manager));
        vm.prank(alice);
        vm.expectRevert(PersistentBase.NoWriter.selector);
        fresh.seal{ value: fee }(CT, 1 days);
    }

    function test_ResendSeal() public {
        uint64 id = _seal(alice, CT);
        manager.setTee(address(0x7EF), manager.EXTENSION_ID(), IMachineManager.TeeStatus.PRODUCTION);
        sender.setWriter{ value: fee }(address(0x7EF));

        vm.prank(alice);
        sender.resendSeal{ value: fee }(id, CT);
        assertEq(manager.sentTeeIds(), _one(address(0x7EF)), "to the new writer");
        assertEq(manager.sentMessage(), abi.encode(id, alice, CT));

        // anyone, as the owner's: alice may be gone
        vm.expectEmit(true, true, false, false, address(sender));
        emit InstructionSender.Sealed(id, alice, 0, bytes32(0));
        vm.prank(bob);
        sender.resendSeal{ value: fee }(id, CT);
        assertEq(manager.sentMessage(), abi.encode(id, alice, CT), "the owner's");

        vm.prank(bob);
        vm.expectRevert(abi.encodeWithSelector(InstructionSender.NotTheCiphertext.selector, id));
        sender.resendSeal{ value: fee }(id, "another");
        vm.prank(bob);
        vm.expectRevert(abi.encodeWithSelector(InstructionSender.NoSuchCapsule.selector, 9));
        sender.resendSeal{ value: fee }(9, CT);
    }

    // Frozen, the writer would refuse writes after taking the fee; it still answers reads.
    function test_Frozen() public {
        uint64 id = _seal(alice, CT);
        sender.freeze{ value: fee }();
        vm.startPrank(alice);
        vm.expectRevert(PersistentBase.Frozen.selector);
        sender.seal{ value: fee }(CT, 1 days);
        vm.expectRevert(PersistentBase.Frozen.selector);
        sender.resendSeal{ value: fee }(id, CT);
        sender.release{ value: fee }(id);
        vm.stopPrank();
        (, bytes32 opCommand,,,) = manager.sent();
        assertEq(opCommand, sender.OP_COMMAND_RELEASE());
    }

    function test_Release() public {
        uint64 id = _seal(alice, CT);
        vm.prank(bob);
        vm.expectRevert(abi.encodeWithSelector(InstructionSender.NotYet.selector, id, uint64(block.timestamp + 1 days)));
        sender.release{ value: fee }(id);

        // the owner may any time
        vm.prank(alice);
        sender.release{ value: fee }(id);
        (, bytes32 opCommand,,,) = manager.sent();
        assertEq(opCommand, sender.OP_COMMAND_RELEASE());
        assertEq(manager.sentMessage(), abi.encode(id));

        // anyone, once the period lapsed; again and again
        vm.warp(block.timestamp + 1 days);
        vm.prank(bob);
        sender.release{ value: fee }(id);
        vm.prank(bob);
        sender.release{ value: fee }(id);
    }

    function test_CheckIn() public {
        uint64 id = _seal(alice, CT);
        vm.warp(block.timestamp + 1 days - 1);
        vm.prank(alice);
        sender.checkIn(id);
        vm.warp(block.timestamp + 1 days - 1);
        vm.prank(bob);
        vm.expectRevert(abi.encodeWithSelector(InstructionSender.NotYet.selector, id, uint64(block.timestamp + 1)));
        sender.release{ value: fee }(id);

        vm.prank(bob);
        vm.expectRevert(abi.encodeWithSelector(InstructionSender.NotTheOwner.selector, id));
        sender.checkIn(id);
        vm.expectRevert(abi.encodeWithSelector(InstructionSender.NoSuchCapsule.selector, 9));
        sender.checkIn(9);
    }

    function test_RevertWhen_ReleaseUnknown() public {
        vm.expectRevert(abi.encodeWithSelector(InstructionSender.NoSuchCapsule.selector, 1));
        sender.release{ value: fee }(1);
    }

    // A seal's checkpoint commits, from anyone; the writer's alone.
    function test_CommitSeal() public {
        _seal(alice, CT);
        bytes32 head = keccak256("record 1");
        bytes memory sig = _sign(teeKey, sender.checkpointDigest(1, 1, head));
        vm.prank(bob);
        sender.commit(1, 1, head, sig);
        assertEq(sender.committedSeq(), 1);
        assertEq(sender.committedHead(), head);
    }

    function test_RevertWhen_NotTheOwner() public {
        address stranger = makeAddr("stranger");
        vm.deal(stranger, 1 ether);
        vm.prank(stranger);
        vm.expectRevert(abi.encodeWithSelector(Ownable.OwnableUnauthorizedAccount.selector, stranger));
        sender.setWriter{ value: fee }(stranger);
    }

    // Both env variables live in this one test: tests run in parallel and share the environment.
    function test_DeployScript() public {
        Deploy d = new Deploy();
        string memory out = "deployments/test-deploy.json";
        vm.setEnv("DEPLOY_OUTPUT", out);

        // FlareTeeManager from the registry, whatever the shell exports
        vm.setEnv("FLARE_TEE_MANAGER", vm.toString(address(0)));
        vm.mockCall(
            address(d.REGISTRY()),
            abi.encodeCall(IFlareContractRegistry.getContractAddressByName, ("FlareTeeManager")),
            abi.encode(address(manager))
        );
        d.run();
        InstructionSender deployed = InstructionSender(vm.parseJsonAddress(vm.readFile(out), ".instructionSender"));
        assertEq(deployed.flareTeeManager(), address(manager));

        // flareTeeManager overrides it
        MockFlareTeeManager other = new MockFlareTeeManager();
        vm.setEnv("FLARE_TEE_MANAGER", vm.toString(address(other)));
        d.run();
        deployed = InstructionSender(vm.parseJsonAddress(vm.readFile(out), ".instructionSender"));
        assertEq(deployed.flareTeeManager(), address(other));
        vm.removeFile(out);
    }

    function test_PostRegisterScript() public {
        // the script broadcasts as the deployer, which owns the contract
        vm.prank(DEFAULT_SENDER);
        InstructionSender fresh = new InstructionSender(address(manager));
        manager.setInstructionsSender(address(fresh));
        vm.setEnv("INSTRUCTION_SENDER", vm.toString(address(fresh)));
        vm.setEnv("EXTENSION_ID", vm.toString(manager.EXTENSION_ID()));

        new PostRegister().run();
        assertEq(fresh.extensionId(), manager.EXTENSION_ID());
        new PostRegister().run(); // the same id again: nothing to do
    }

    function _sign(uint256 _key, bytes32 _digest) internal pure returns (bytes memory) {
        (uint8 v, bytes32 r, bytes32 s) = vm.sign(_key, MessageHashUtils.toEthSignedMessageHash(_digest));
        return abi.encodePacked(r, s, v);
    }

    function _one(address _a) internal pure returns (address[] memory _t) {
        _t = new address[](1);
        _t[0] = _a;
    }

    function _opName(string memory _s) internal pure returns (bytes32) {
        // casting is safe: conformance refuses fixtures with names over 32 bytes
        // forge-lint: disable-next-line(unsafe-typecast)
        return bytes32(bytes(_s));
    }
}
