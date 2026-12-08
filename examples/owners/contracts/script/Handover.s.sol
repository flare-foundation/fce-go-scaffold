// SPDX-License-Identifier: MIT
pragma solidity ^0.8.28;

import { Ownable } from "@openzeppelin-contracts/access/Ownable.sol";
import { IExtensionManager } from "flare-periphery/src/coston2/IExtensionManager.sol";
import { IOwnerAllowlist } from "flare-periphery/src/coston2/IOwnerAllowlist.sol";
import { IWalletProjectManager } from "flare-periphery/src/coston2/IWalletProjectManager.sol";
import { ManagerScript } from "./ManagerScript.sol";

/// @title Handover
/// @notice The current owner's half of a two-step handover; the next owner then confirms, a Safe
/// through SafeTx. Run one entry point with --sig, from the current owner's account.
contract Handover is ManagerScript {
    struct Call {
        address to;
        bytes data;
    }

    error NotAllowedExtensionOwner(address next);
    error NotAllowedProjectOwner(uint256 extensionId, address next);
    error NotExtensionContract(uint256 extensionId, address extensionContract);

    /// @notice Proposes `_next` as the extension's owner in the registry and, unless
    /// `_extensionContract` is zero, as the owner of the extension's contract (Ownable2Step), which
    /// must be the extension's instructions sender. The zero `_next` cancels both proposals.
    function extension(uint256 _extensionId, address _extensionContract, address _next) external {
        _send(extensionCalls(_extensionId, _extensionContract, _next));
    }

    /// @notice Allows `_owner` as a wallet project owner of the extension; from the extension's owner.
    function allowProjectOwner(uint256 _extensionId, address _owner) external {
        _send(allowProjectOwnerCalls(_extensionId, _owner));
    }

    /// @notice Proposes `_next`, an allowed wallet project owner, as the project's owner; the zero
    /// address cancels a proposal.
    function project(bytes32 _projectId, address _next) external {
        _send(projectCalls(_projectId, _next));
    }

    function extensionCalls(uint256 _extensionId, address _extensionContract, address _next)
        public
        view
        returns (Call[] memory _calls)
    {
        address m = manager();
        require(
            _next == address(0) || IOwnerAllowlist(m).isAllowedExtensionOwner(_next), NotAllowedExtensionOwner(_next)
        );
        require(
            _extensionContract == address(0)
                || IExtensionManager(m).getTeeExtensionInstructionsSender(_extensionId) == _extensionContract,
            NotExtensionContract(_extensionId, _extensionContract)
        );
        _calls = new Call[](_extensionContract == address(0) ? 1 : 2);
        _calls[0] = Call(m, abi.encodeCall(IExtensionManager.proposeNewOwner, (_extensionId, _next)));
        if (_extensionContract != address(0)) {
            _calls[1] = Call(_extensionContract, abi.encodeCall(Ownable.transferOwnership, (_next)));
        }
    }

    /// @notice None if `_owner` is listed already: adding it again reverts. Lists it even while the
    /// extension allows every project owner, so a later disallowAll leaves it allowed.
    function allowProjectOwnerCalls(uint256 _extensionId, address _owner) public view returns (Call[] memory _calls) {
        address m = manager();
        address[] memory listed = IOwnerAllowlist(m).getAllowedTeeWalletProjectOwners(_extensionId);
        for (uint256 i = 0; i < listed.length; i++) {
            if (listed[i] == _owner) return _calls;
        }
        address[] memory owners = new address[](1);
        owners[0] = _owner;
        _calls = new Call[](1);
        _calls[0] = Call(m, abi.encodeCall(IOwnerAllowlist.addAllowedTeeWalletProjectOwners, (_extensionId, owners)));
    }

    function projectCalls(bytes32 _projectId, address _next) public view returns (Call[] memory _calls) {
        address m = manager();
        uint256 id = IWalletProjectManager(m).getExtensionId(_projectId);
        // confirmOwnership checks the allowlist too, so a proposal to anyone else could never complete
        require(
            _next == address(0) || IOwnerAllowlist(m).isAllowedTeeWalletProjectOwner(id, _next),
            NotAllowedProjectOwner(id, _next)
        );
        _calls = new Call[](1);
        _calls[0] = Call(m, abi.encodeCall(IWalletProjectManager.proposeNewOwner, (_projectId, _next)));
    }

    function _send(Call[] memory _calls) internal {
        vm.startBroadcast();
        for (uint256 i = 0; i < _calls.length; i++) {
            (bool ok, bytes memory ret) = _calls[i].to.call(_calls[i].data);
            if (!ok) {
                assembly ("memory-safe") {
                    revert(add(ret, 32), mload(ret))
                }
            }
        }
        vm.stopBroadcast();
    }
}
