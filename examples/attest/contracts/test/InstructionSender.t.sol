// SPDX-License-Identifier: MIT
pragma solidity ^0.8.28;

import { Ownable } from "@openzeppelin-contracts/access/Ownable.sol";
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
    address internal issuer = makeAddr("issuer");

    // the Go fixtures' deployment: fakenode's wallet, chain and contract
    bytes32 internal constant WALLET = keccak256("fakenode wallet");
    bytes32 internal constant PROJECT = keccak256("project");
    address internal constant FAKE_TEE = 0x2c7536E3605D9C16a7a3D7b1898e529396a65c23;
    address internal constant FIXTURE_CONTRACT = 0x00000000000000000000000000000000C0FFEE01;
    string internal constant FIXTURE_STORE = "https://store.invalid/attest";

    function setUp() public {
        manager = new MockFlareTeeManager();
        sender = new InstructionSender(address(manager));
        (tee, teeKey) = makeAddrAndKey("tee");
        _ready(sender, tee);
        fee = manager.FEE_PER_TEE();
        manager.setTee(tee, manager.EXTENSION_ID(), IMachineManager.TeeStatus.PRODUCTION);
        sender.setWriter{ value: fee }(tee);
    }

    function _ready(InstructionSender _s, address _holder) internal {
        manager.setInstructionsSender(address(_s));
        _s.setExtensionId(manager.EXTENSION_ID());
        manager.setProject(PROJECT, address(this), manager.EXTENSION_ID(), _s.KEY_TYPE_EVM(), _s.SIGNING_ALGO_ECDSA());
        manager.setWallet(WALLET, PROJECT, IWalletManager.WalletStatus.PRODUCTION, new address[](0), 0, 0);
        manager.setWalletKey(WALLET, 0, _one(_holder));
        _s.setStorageKey(WALLET, 0);
        _s.setStoreUrl(FIXTURE_STORE);
    }

    // The contract builds exactly the payloads the Go side handles, the conformance fixtures', and
    // takes the fixture's signed answer: the fake sign port's TEE is the writer.
    function test_MatchesTheFixtures() public {
        vm.chainId(114);
        deployCodeTo("InstructionSender.sol", abi.encode(address(manager)), FIXTURE_CONTRACT);
        sender = InstructionSender(FIXTURE_CONTRACT);
        _ready(sender, FAKE_TEE);
        manager.setTees(_one(FAKE_TEE));

        sender.setWriter{ value: fee }(FAKE_TEE);
        _assertSent("03-activate");

        (uint64 id,) = sender.ask{ value: fee }(alice, "over18", "true");
        assertEq(id, 1, "the fixture's is the contract's first request");
        _assertSent("04-ask");
        sender.submitAnswer(vm.parseJsonBytes(vm.readFile("../conformance/04-ask.json"), ".result.data"));
        (, bool answered, bool holds, uint64 e, uint64 seq,) = sender.requests(1);
        assertTrue(answered);
        assertFalse(holds);
        assertEq(e, 1);
        assertEq(seq, 0);

        string memory fixture = vm.readFile("../conformance/09-set-issuer-frozen.json");
        (, address fromFixture,) = abi.decode(vm.parseJsonBytes(fixture, ".message"), (uint64, address, bool));
        sender.setIssuer{ value: fee }(fromFixture, true);
        _assertSent("09-set-issuer-frozen");

        sender.ask{ value: fee }(alice, "over18", "true");
        _assertSent("10-ask-frozen");
        sender.freeze{ value: fee }();
        _assertSent("08-freeze");
    }

    function _assertSent(string memory _name) internal view {
        string memory fixture = vm.readFile(string.concat("../conformance/", _name, ".json"));
        (bytes32 opType, bytes32 opCommand,,,) = manager.sent();
        assertEq(opType, _opName(vm.parseJsonString(fixture, ".opType")), _name);
        assertEq(opCommand, _opName(vm.parseJsonString(fixture, ".opCommand")), _name);
        assertEq(manager.sentMessage(), vm.parseJsonBytes(fixture, ".message"), _name);
    }

    function test_SetIssuer() public {
        vm.expectEmit(true, true, false, false, address(sender));
        emit InstructionSender.IssuerSent(1, issuer, true, bytes32(0));
        sender.setIssuer{ value: fee }(issuer, true);
        sender.setIssuer{ value: fee }(issuer, false);

        (bytes32 opType, bytes32 opCommand,,,) = manager.sent();
        assertEq(opType, sender.OP_TYPE_ATTEST());
        assertEq(opCommand, sender.OP_COMMAND_SET_ISSUER());
        assertEq(manager.sentTeeIds(), _one(tee));
        assertEq(manager.sentMessage(), abi.encode(uint64(2), issuer, false));
    }

    function test_RevertWhen_SetIssuerNotOwnerOrZero() public {
        vm.expectRevert(InstructionSender.ZeroIssuer.selector);
        sender.setIssuer{ value: fee }(address(0), true);
        vm.deal(alice, 1 ether);
        vm.prank(alice);
        vm.expectRevert(abi.encodeWithSelector(Ownable.OwnableUnauthorizedAccount.selector, alice));
        sender.setIssuer{ value: fee }(issuer, true);
    }

    function test_Ask() public {
        (uint64 id,) = sender.ask{ value: fee }(alice, "over18", "true");
        assertEq(id, 1);
        assertEq(manager.sentMessage(), abi.encode(uint64(1), alice, "over18", "true"));
        (address subject, bool answered,,,, bytes32 question) = sender.requests(1);
        assertEq(subject, alice);
        assertFalse(answered);
        assertEq(question, keccak256(abi.encode("over18", "true")));
    }

    // The TEE answers no to these: refused before a fee is spent on them.
    function test_RevertWhen_AttributeEmptyOrNoSubject() public {
        vm.expectRevert(InstructionSender.ZeroSubject.selector);
        sender.ask{ value: fee }(address(0), "over18", "true");
        vm.expectRevert(InstructionSender.EmptyAttribute.selector);
        sender.ask{ value: fee }(alice, "", "true");
        vm.expectRevert(InstructionSender.EmptyAttribute.selector);
        sender.ask{ value: fee }(alice, "over18", "");
    }

    // A read goes on while frozen, unlike a write.
    function test_AskWhileFrozen() public {
        sender.freeze{ value: fee }();
        vm.expectRevert(PersistentBase.Frozen.selector);
        sender.setIssuer{ value: fee }(issuer, true);
        (uint64 id,) = sender.ask{ value: fee }(alice, "over18", "true");
        assertEq(id, 1);
    }

    function test_RevertWhen_AttributeTooLong() public {
        vm.expectRevert(InstructionSender.AttributeTooLong.selector);
        sender.ask{ value: fee }(alice, string(new bytes(65)), "true");
        vm.expectRevert(InstructionSender.AttributeTooLong.selector);
        sender.ask{ value: fee }(alice, "over18", string(new bytes(257)));
    }

    function _answer(uint256 _key, uint64 _id, bool _holds, uint64 _epoch, uint64 _seq)
        internal
        view
        returns (bytes memory)
    {
        bytes memory sig = _sign(_key, sender.answerDigest(_id, _holds, _epoch, _seq));
        return abi.encode(_id, _holds, _epoch, _seq, sig);
    }

    function _commit(uint64 _epoch, uint64 _seq) internal {
        bytes32 head = keccak256(abi.encode(_seq));
        sender.commit(_epoch, _seq, head, _sign(teeKey, sender.checkpointDigest(_epoch, _seq, head)));
    }

    function test_SubmitAnswer() public {
        sender.ask{ value: fee }(alice, "over18", "true");
        _commit(1, 3);
        vm.prank(makeAddr("keeper"));
        sender.submitAnswer(_answer(teeKey, 1, true, 1, 2));
        (, bool answered, bool holds, uint64 e, uint64 seq,) = sender.requests(1);
        assertTrue(answered);
        assertTrue(holds);
        assertEq(e, 1);
        assertEq(seq, 2, "the position it was read at, not the committed one");

        bytes memory again = _answer(teeKey, 1, false, 1, 3);
        vm.expectRevert(abi.encodeWithSelector(InstructionSender.AlreadyAnswered.selector, 1));
        sender.submitAnswer(again);
    }

    // An answer read past the committed checkpoint may rest on a change a handover loses.
    function test_RevertWhen_NotCommitted() public {
        sender.ask{ value: fee }(alice, "over18", "true");
        _commit(1, 3);
        bytes memory answer = _answer(teeKey, 1, true, 1, 4);
        vm.expectRevert(abi.encodeWithSelector(InstructionSender.NotCommitted.selector, 4, 3));
        sender.submitAnswer(answer);
        _commit(1, 4);
        sender.submitAnswer(answer);
    }

    // After a handover, the old writer's answers no longer count, nor do another TEE's.
    function test_RevertWhen_NotTheWritersEpoch() public {
        sender.ask{ value: fee }(alice, "over18", "true");
        (address next, uint256 nextKey) = makeAddrAndKey("next");
        manager.setTee(next, manager.EXTENSION_ID(), IMachineManager.TeeStatus.PRODUCTION);
        bytes memory byNext = _answer(nextKey, 1, true, 1, 0);
        vm.expectRevert(abi.encodeWithSelector(PersistentBase.NotTheWriter.selector, next, tee));
        sender.submitAnswer(byNext);

        bytes memory old = _answer(teeKey, 1, true, 1, 0);
        sender.setWriter{ value: fee }(next);
        vm.expectRevert(abi.encodeWithSelector(PersistentBase.WrongEpoch.selector, 1, 2));
        sender.submitAnswer(old);
        bytes memory oldInNewEpoch = _answer(teeKey, 1, true, 2, 0);
        vm.expectRevert(abi.encodeWithSelector(PersistentBase.NotTheWriter.selector, tee, next));
        sender.submitAnswer(oldInNewEpoch);
        sender.submitAnswer(_answer(nextKey, 1, true, 2, 0));
        (,,, uint64 e,,) = sender.requests(1);
        assertEq(e, 2);
    }

    // An answer signed for another request, or another contract, recovers another signer.
    function test_RevertWhen_AnswerForAnotherRequest() public {
        sender.ask{ value: fee }(alice, "over18", "true");
        sender.ask{ value: fee }(alice, "over18", "true");
        bytes memory sig = _sign(teeKey, sender.answerDigest(2, true, 1, 0));
        vm.expectRevert();
        sender.submitAnswer(abi.encode(uint64(1), true, uint64(1), uint64(0), sig));
        bytes memory unknown = _answer(teeKey, 9, true, 1, 0);
        vm.expectRevert(abi.encodeWithSelector(InstructionSender.NoSuchRequest.selector, 9));
        sender.submitAnswer(unknown);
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
