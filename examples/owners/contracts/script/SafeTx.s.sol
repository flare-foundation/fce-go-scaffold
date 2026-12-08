// SPDX-License-Identifier: MIT
pragma solidity ^0.8.28;

import { Script } from "forge-std/src/Script.sol";
import { console } from "forge-std/src/console.sol";
import { ISafe } from "../src/ISafe.sol";

/// @title SafeTx
/// @notice Has a Safe make one call, with approvals on chain, so no Safe app or service is needed:
/// each signer runs approve, then anyone runs exec. Both take the same Safe, target, value and
/// calldata. An approval is bound to the Safe's nonce: another Safe transaction executed first voids it.
contract SafeTx is Script {
    error NotEnoughApprovals(uint256 approvals, uint256 threshold);

    /// @notice Approves the Safe's call of `_to` with `_value` wei and `_data`; from one of the
    /// Safe's owners.
    function approve(ISafe _safe, address _to, uint256 _value, bytes calldata _data) external {
        bytes32 hash = txHash(_safe, _to, _value, _data);
        vm.startBroadcast();
        _safe.approveHash(hash);
        vm.stopBroadcast();
        console.log("approved Safe transaction");
        console.logBytes32(hash);
    }

    /// @notice Executes the call once enough owners approved; the sender counts if it is an owner.
    /// The Safe pays `_value` from its own balance.
    function exec(ISafe _safe, address _to, uint256 _value, bytes calldata _data) external {
        bytes memory sigs = signatures(_safe, txHash(_safe, _to, _value, _data), msg.sender);
        vm.startBroadcast();
        _safe.execTransaction(_to, _value, _data, 0, 0, 0, 0, address(0), payable(address(0)), sigs);
        vm.stopBroadcast();
    }

    /// @notice The hash the Safe's owners approve: a plain call of `_value` wei, no refund, at its
    /// next nonce.
    function txHash(ISafe _safe, address _to, uint256 _value, bytes memory _data) public view returns (bytes32) {
        return _safe.getTransactionHash(_to, _value, _data, 0, 0, 0, 0, address(0), address(0), _safe.nonce());
    }

    /// @notice Threshold-many pre-validated signatures (v = 1), in ascending owner order as the Safe
    /// requires: owners that approved `_hash`, and `_executor` if an owner.
    function signatures(ISafe _safe, bytes32 _hash, address _executor) public view returns (bytes memory _sigs) {
        address[] memory owners = _sorted(_safe.getOwners());
        uint256 threshold = _safe.getThreshold();
        uint256 n;
        for (uint256 i = 0; i < owners.length && n < threshold; i++) {
            if (owners[i] == _executor || _safe.approvedHashes(owners[i], _hash) != 0) {
                _sigs = abi.encodePacked(_sigs, uint256(uint160(owners[i])), uint256(0), uint8(1));
                n++;
            }
        }
        require(n == threshold, NotEnoughApprovals(n, threshold));
    }

    function _sorted(address[] memory _a) internal pure returns (address[] memory) {
        for (uint256 i = 1; i < _a.length; i++) {
            address x = _a[i];
            uint256 j = i;
            for (; j > 0 && _a[j - 1] > x; j--) {
                _a[j] = _a[j - 1];
            }
            _a[j] = x;
        }
        return _a;
    }
}
