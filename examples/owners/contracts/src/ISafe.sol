// SPDX-License-Identifier: MIT
pragma solidity ^0.8.28;

/// @title ISafe
/// @notice The parts of a Safe (v1.3.0 or v1.4.1) the scripts use.
interface ISafe {
    function getOwners() external view returns (address[] memory);

    function getThreshold() external view returns (uint256);

    function isOwner(address _owner) external view returns (bool);

    function nonce() external view returns (uint256);

    /// @notice Nonzero once `_owner` called approveHash(`_hash`).
    function approvedHashes(address _owner, bytes32 _hash) external view returns (uint256);

    function approveHash(bytes32 _hash) external;

    /// @param _operation 0 a call, 1 a delegatecall.
    function getTransactionHash(
        address _to,
        uint256 _value,
        bytes calldata _data,
        uint8 _operation,
        uint256 _safeTxGas,
        uint256 _baseGas,
        uint256 _gasPrice,
        address _gasToken,
        address _refundReceiver,
        uint256 _nonce
    ) external view returns (bytes32);

    function execTransaction(
        address _to,
        uint256 _value,
        bytes calldata _data,
        uint8 _operation,
        uint256 _safeTxGas,
        uint256 _baseGas,
        uint256 _gasPrice,
        address _gasToken,
        address payable _refundReceiver,
        bytes calldata _signatures
    ) external payable returns (bool);
}
