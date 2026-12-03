// SPDX-License-Identifier: MIT
pragma solidity ^0.8.28;

import { console } from "forge-std/src/console.sol";
import { WalletProjectOwner } from "../src/WalletProjectOwner.sol";
import { ManagerScript } from "./ManagerScript.sol";

/// @title DeployWalletProjectOwner
/// @notice Deploys a WalletProjectOwner for the extension EXTENSION_ID, whose contract is
/// EXTENSION_CONTRACT; the broadcaster owns it.
contract DeployWalletProjectOwner is ManagerScript {
    function run() external returns (WalletProjectOwner _owner) {
        vm.startBroadcast();
        _owner = new WalletProjectOwner(manager(), vm.envUint("EXTENSION_ID"), vm.envAddress("EXTENSION_CONTRACT"));
        vm.stopBroadcast();
        console.log("WalletProjectOwner", address(_owner));
    }
}
