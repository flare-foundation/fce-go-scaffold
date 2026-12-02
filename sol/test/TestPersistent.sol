// SPDX-License-Identifier: MIT
pragma solidity ^0.8.28;

import { PersistentBase } from "../src/PersistentBase.sol";
import { ExtensionBase } from "../src/ExtensionBase.sol";

/// @notice An extension contract for PersistentBase's tests: one write and one read.
contract TestPersistent is PersistentBase {
    // forge-lint: disable-next-line(unsafe-typecast)
    bytes32 public constant OP_TYPE_TEST = bytes32("TEST");

    constructor(address _manager) ExtensionBase(_manager) { }

    function write() external payable chargesFees returns (bytes32) {
        // forge-lint: disable-next-line(unsafe-typecast)
        return _sendToWriter(OP_TYPE_TEST, bytes32("WRITE"), hex"01");
    }

    function read() external payable chargesFees returns (bytes32) {
        // forge-lint: disable-next-line(unsafe-typecast)
        return _sendReadToWriter(OP_TYPE_TEST, bytes32("READ"), hex"01");
    }
}
