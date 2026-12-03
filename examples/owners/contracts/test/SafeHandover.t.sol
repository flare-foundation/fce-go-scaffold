// SPDX-License-Identifier: MIT
pragma solidity ^0.8.28;

import { Ownable, Ownable2Step } from "@openzeppelin-contracts/access/Ownable2Step.sol";
import { IExtensionManager } from "flare-periphery/src/coston2/IExtensionManager.sol";
import { IOwnerAllowlist } from "flare-periphery/src/coston2/IOwnerAllowlist.sol";
import { ITeeCommonErrors } from "flare-periphery/src/coston2/ITeeCommonErrors.sol";
import { ITeeExtensionStateVerifier } from "flare-periphery/src/coston2/ITeeExtensionStateVerifier.sol";
import { IWalletProjectManager } from "flare-periphery/src/coston2/IWalletProjectManager.sol";
import { Handover } from "../script/Handover.s.sol";
import { SafeTx } from "../script/SafeTx.s.sol";
import { ISafe } from "../src/ISafe.sol";
import { ExtensionContract, ForkTest } from "./ForkTest.sol";

contract SafeHandoverTest is ForkTest {
    // forge-lint: disable-next-line(unsafe-typecast)
    bytes32 internal constant SIGNING_ALGO_ECDSA = bytes32("keccak256-secp256k1-ecdsa");

    Handover internal handover;
    ISafe internal safe;
    address[] internal signers;
    address internal stranger = makeAddr("stranger");

    function setUp() public override {
        super.setUp();
        handover = new Handover();
        signers = [makeAddr("alice"), makeAddr("bob"), makeAddr("carol")];
        safe = _newSafe(signers, 2);
    }

    // what Handover's broadcast sends, from `_from`
    function _send(address _from, Handover.Call[] memory _calls) internal {
        for (uint256 i = 0; i < _calls.length; i++) {
            vm.prank(_from);
            (bool ok,) = _calls[i].to.call(_calls[i].data);
            assertTrue(ok);
        }
    }

    // the Safe's call, which reverts as a whole if the inner call fails
    function _safeCallFails(address _to, bytes memory _data) internal {
        bytes32 hash = safeTx.txHash(safe, _to, 0, _data);
        vm.prank(signers[1]);
        safe.approveHash(hash);
        bytes memory sigs = safeTx.signatures(safe, hash, signers[0]);
        vm.prank(signers[0]);
        vm.expectRevert(bytes("GS013"));
        safe.execTransaction(_to, 0, _data, 0, 0, 0, 0, address(0), payable(address(0)), sigs);
    }

    function _createProject() internal returns (bytes32 _projectId) {
        vm.startPrank(deployer);
        IExtensionManager(manager).addSupportedKeyTypes(extensionId, _keyTypes());
        _projectId = IWalletProjectManager(manager).createProject(extensionId, KEY_TYPE_EVM, SIGNING_ALGO_ECDSA);
        vm.stopPrank();
    }

    function test_ExtensionToSafe() public {
        _send(deployer, handover.extensionCalls(extensionId, address(ext), address(safe)));
        // proposed, not yet moved
        assertEq(IExtensionManager(manager).getExtensionOwner(extensionId), deployer);
        assertEq(ext.pendingOwner(), address(safe));

        _safeCall(safe, manager, 0, abi.encodeCall(IExtensionManager.confirmOwnership, (extensionId)));
        _safeCall(safe, address(ext), 0, abi.encodeCall(Ownable2Step.acceptOwnership, ()));
        assertEq(IExtensionManager(manager).getExtensionOwner(extensionId), address(safe));
        assertEq(ext.owner(), address(safe));

        // the Safe now makes the owner's calls, and the deployer no longer can
        _safeCall(
            safe,
            manager,
            0,
            abi.encodeCall(IOwnerAllowlist.addAllowedTeeWalletProjectOwners, (extensionId, _one(stranger)))
        );
        assertTrue(IOwnerAllowlist(manager).isAllowedTeeWalletProjectOwner(extensionId, stranger));
        vm.prank(deployer);
        vm.expectRevert(ITeeCommonErrors.OnlyExtensionOwner.selector);
        IOwnerAllowlist(manager).addAllowedTeeWalletProjectOwners(extensionId, _one(deployer));
    }

    function test_ExtensionToSafe130() public {
        ISafe s = _newSafe(SAFE_FACTORY_130, SAFE_L2_130, signers, 2);
        _send(deployer, handover.extensionCalls(extensionId, address(ext), address(s)));
        _safeCall(s, manager, 0, abi.encodeCall(IExtensionManager.confirmOwnership, (extensionId)));
        _safeCall(s, address(ext), 0, abi.encodeCall(Ownable2Step.acceptOwnership, ()));
        assertEq(IExtensionManager(manager).getExtensionOwner(extensionId), address(s));
        assertEq(ext.owner(), address(s));
    }

    function test_ExtensionContractMustMatch() public {
        vm.expectRevert(abi.encodeWithSelector(Handover.NotExtensionContract.selector, extensionId, address(stranger)));
        handover.extensionCalls(extensionId, stranger, address(safe));
        // zero: the registry only
        assertEq(handover.extensionCalls(extensionId, address(0), address(safe)).length, 1);
    }

    function test_CancelExtensionHandover() public {
        _send(deployer, handover.extensionCalls(extensionId, address(ext), address(safe)));
        _send(deployer, handover.extensionCalls(extensionId, address(ext), address(0)));
        assertEq(ext.pendingOwner(), address(0));
        _safeCallFails(manager, abi.encodeCall(IExtensionManager.confirmOwnership, (extensionId)));
    }

    function test_SafeNeedsThreshold() public {
        bytes memory data = abi.encodeCall(IExtensionManager.confirmOwnership, (extensionId));
        bytes32 hash = safeTx.txHash(safe, manager, 0, data);
        vm.prank(signers[1]);
        safe.approveHash(hash);
        vm.expectRevert(abi.encodeWithSelector(SafeTx.NotEnoughApprovals.selector, 1, 2));
        safeTx.signatures(safe, hash, stranger);
        // an owner executing counts as its own approval
        assertEq(safeTx.signatures(safe, hash, signers[0]).length, 2 * 65);
    }

    function test_ApprovalBoundToNonce() public {
        bytes memory data = abi.encodeCall(IExtensionManager.confirmOwnership, (extensionId));
        bytes32 hash = safeTx.txHash(safe, manager, 0, data);
        _send(deployer, handover.extensionCalls(extensionId, address(0), address(safe)));
        _safeCall(safe, manager, 0, data);
        assertTrue(safeTx.txHash(safe, manager, 0, data) != hash);
    }

    function test_SafePaysValue() public {
        vm.deal(address(safe), 1 ether);
        assertTrue(safeTx.txHash(safe, stranger, 1, "") != safeTx.txHash(safe, stranger, 0, ""));
        _safeCall(safe, stranger, 0.25 ether, "");
        assertEq(stranger.balance, 0.25 ether);
        assertEq(address(safe).balance, 0.75 ether);
    }

    // the scripts' entry points, which broadcast from forge's default sender
    function test_EntryPoints() public {
        vm.startPrank(DEFAULT_SENDER);
        ExtensionContract e2 = new ExtensionContract(manager);
        uint256 id2 = IExtensionManager(manager).register(ITeeExtensionStateVerifier(address(0)), address(e2));
        vm.stopPrank();
        address[] memory owners = new address[](3);
        (owners[0], owners[1], owners[2]) = (DEFAULT_SENDER, signers[0], signers[1]);
        ISafe s = _newSafe(owners, 2);

        handover.extension(id2, address(e2), address(s));
        assertEq(e2.pendingOwner(), address(s));

        bytes memory data = abi.encodeCall(IExtensionManager.confirmOwnership, (id2));
        bytes32 hash = safeTx.txHash(s, manager, 0, data);
        safeTx.approve(s, manager, 0, data);
        assertTrue(s.approvedHashes(DEFAULT_SENDER, hash) != 0);
        vm.prank(signers[1]);
        s.approveHash(hash);
        safeTx.exec(s, manager, 0, data);
        assertEq(IExtensionManager(manager).getExtensionOwner(id2), address(s));

        // a revert in a later call reverts the whole entry point
        vm.prank(deployer);
        ExtensionContract e3 = new ExtensionContract(manager);
        vm.prank(DEFAULT_SENDER);
        uint256 id3 = IExtensionManager(manager).register(ITeeExtensionStateVerifier(address(0)), address(e3));
        vm.expectRevert(abi.encodeWithSelector(Ownable.OwnableUnauthorizedAccount.selector, DEFAULT_SENDER));
        handover.extension(id3, address(e3), address(s));
    }

    function test_ProjectToSafe() public {
        vm.prank(deployer);
        IExtensionManager(manager).addSupportedKeyTypes(extensionId, _keyTypes());
        _send(deployer, handover.allowProjectOwnerCalls(extensionId, deployer));
        vm.prank(deployer);
        bytes32 projectId = IWalletProjectManager(manager).createProject(extensionId, KEY_TYPE_EVM, SIGNING_ALGO_ECDSA);

        // the project's confirmOwnership checks the extension's allowlist, so the script refuses first
        vm.expectRevert(abi.encodeWithSelector(Handover.NotAllowedProjectOwner.selector, extensionId, address(safe)));
        handover.projectCalls(projectId, address(safe));

        _send(deployer, handover.allowProjectOwnerCalls(extensionId, address(safe)));
        assertEq(handover.allowProjectOwnerCalls(extensionId, address(safe)).length, 0);
        _send(deployer, handover.projectCalls(projectId, address(safe)));
        assertEq(IWalletProjectManager(manager).getOwner(projectId), deployer);

        _safeCall(safe, manager, 0, abi.encodeCall(IWalletProjectManager.confirmOwnership, (projectId)));
        assertEq(IWalletProjectManager(manager).getOwner(projectId), address(safe));
    }

    // listed even under allow-all, so a later disallow-all doesn't strand the proposal
    function test_AllowProjectOwnerListsUnderAllowAll() public {
        vm.prank(deployer);
        IOwnerAllowlist(manager).allowAllTeeWalletProjectOwners(extensionId);
        bytes32 projectId = _createProject();
        assertEq(handover.allowProjectOwnerCalls(extensionId, address(safe)).length, 1);
        _send(deployer, handover.allowProjectOwnerCalls(extensionId, address(safe)));
        _send(deployer, handover.projectCalls(projectId, address(safe)));
        vm.prank(deployer);
        IOwnerAllowlist(manager).disallowAllTeeWalletProjectOwners(extensionId);

        _safeCall(safe, manager, 0, abi.encodeCall(IWalletProjectManager.confirmOwnership, (projectId)));
        assertEq(IWalletProjectManager(manager).getOwner(projectId), address(safe));
    }

    function test_CancelProjectHandover() public {
        vm.prank(deployer);
        IOwnerAllowlist(manager).addAllowedTeeWalletProjectOwners(extensionId, _one(deployer));
        bytes32 projectId = _createProject();
        _send(deployer, handover.allowProjectOwnerCalls(extensionId, address(safe)));
        _send(deployer, handover.projectCalls(projectId, address(safe)));
        _send(deployer, handover.projectCalls(projectId, address(0)));
        _safeCallFails(manager, abi.encodeCall(IWalletProjectManager.confirmOwnership, (projectId)));
        assertEq(IWalletProjectManager(manager).getOwner(projectId), deployer);
    }
}
