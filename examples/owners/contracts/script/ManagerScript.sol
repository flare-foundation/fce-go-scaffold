// SPDX-License-Identifier: MIT
pragma solidity ^0.8.28;

import { IFlareContractRegistry } from "flare-periphery/src/coston2/IFlareContractRegistry.sol";
import { Script } from "forge-std/src/Script.sol";

/// @title ManagerScript
/// @notice A script that finds FlareTeeManager in Flare's contract registry, or at
/// FLARE_TEE_MANAGER, which a chain without the registry, such as anvil, needs.
abstract contract ManagerScript is Script {
    /// @notice Flare's contract registry, at the same address on every Flare network.
    IFlareContractRegistry public constant REGISTRY =
        IFlareContractRegistry(0xaD67FE66660Fb8dFE9d6b1b4240d8650e30F6019);

    function manager() public view returns (address _manager) {
        _manager = vm.envOr("FLARE_TEE_MANAGER", address(0));
        if (_manager == address(0)) {
            _manager = REGISTRY.getContractAddressByName("FlareTeeManager");
        }
    }
}
