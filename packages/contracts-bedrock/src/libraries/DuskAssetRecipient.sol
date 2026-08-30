// SPDX-License-Identifier: MIT
pragma solidity 0.8.15;

/// @title DuskAssetRecipient
/// @notice Validates Dusk L1 recipients before an L2 withdrawal commits value.
library DuskAssetRecipient {
    error InvalidDuskAssetRecipient();

    uint8 internal constant ASSET_RECIPIENT_TAG = 0x02;
    uint8 internal constant ASSET_RECIPIENT_V1 = 0x01;
    uint8 internal constant ASSET_RECIPIENT_V2 = 0x02;
    uint8 internal constant EXTERNAL_KIND = 0x00;
    uint8 internal constant CONTRACT_KIND = 0x01;

    uint8 internal constant NATIVE_CREDIT_TAG = 0x20;
    uint8 internal constant NATIVE_CREDIT_V1 = 0x01;

    uint256 internal constant HEADER_LENGTH = 3;
    uint256 internal constant CONTRACT_ID_LENGTH = 32;
    uint256 internal constant EIP2537_G2_LENGTH = 256;
    address internal constant BLS12_G2_MSM = address(0x0e);
    uint256 internal constant BLS12_G2_MSM_GAS = 30_000;

    /// @notice Validates metadata for a native DUSK withdrawal.
    /// @dev Native contract credits additionally bind the L1 EVM alias to the full contract ID.
    function validateNative(address _to, bytes memory _extraData) internal view {
        if (_extraData.length >= 2 && uint8(_extraData[0]) == NATIVE_CREDIT_TAG) {
            _validateNativeCredit(_to, _extraData);
            return;
        }

        _validateExternal(_extraData);
    }

    /// @notice Validates metadata for an ERC-20 withdrawal.
    function validateToken(bytes memory _extraData) internal view {
        if (
            _extraData.length == HEADER_LENGTH + CONTRACT_ID_LENGTH
                && uint8(_extraData[0]) == ASSET_RECIPIENT_TAG
                && uint8(_extraData[1]) == ASSET_RECIPIENT_V1
                && uint8(_extraData[2]) == CONTRACT_KIND
        ) {
            if (_isZero(_extraData, HEADER_LENGTH, CONTRACT_ID_LENGTH)) {
                revert InvalidDuskAssetRecipient();
            }
            return;
        }

        _validateExternal(_extraData);
    }

    function _validateExternal(bytes memory _extraData) private view {
        if (
            _extraData.length != HEADER_LENGTH + EIP2537_G2_LENGTH
                || uint8(_extraData[0]) != ASSET_RECIPIENT_TAG
                || uint8(_extraData[1]) != ASSET_RECIPIENT_V2
                || uint8(_extraData[2]) != EXTERNAL_KIND
                || _isZero(_extraData, HEADER_LENGTH, EIP2537_G2_LENGTH)
        ) {
            revert InvalidDuskAssetRecipient();
        }

        bytes memory input = new bytes(EIP2537_G2_LENGTH + 32);
        bytes memory expected = new bytes(EIP2537_G2_LENGTH);
        for (uint256 i; i < EIP2537_G2_LENGTH; i += 32) {
            bytes32 word;
            assembly {
                word := mload(add(add(_extraData, 0x23), i))
                mstore(add(add(input, 0x20), i), word)
                mstore(add(add(expected, 0x20), i), word)
            }
        }
        assembly {
            mstore(add(input, 0x120), 1)
        }

        (bool success, bytes memory output) = BLS12_G2_MSM.staticcall{ gas: BLS12_G2_MSM_GAS }(input);
        if (success == false || output.length != EIP2537_G2_LENGTH || keccak256(output) != keccak256(expected)) {
            revert InvalidDuskAssetRecipient();
        }
    }

    function _validateNativeCredit(address _to, bytes memory _extraData) private pure {
        uint256 minimumLength = 2 + CONTRACT_ID_LENGTH;
        if (
            _extraData.length < minimumLength || uint8(_extraData[1]) != NATIVE_CREDIT_V1
                || _isZero(_extraData, 2, CONTRACT_ID_LENGTH)
        ) {
            revert InvalidDuskAssetRecipient();
        }

        bytes32 contractId;
        assembly {
            contractId := mload(add(_extraData, 0x22))
        }
        if (address(uint160(uint256(keccak256(abi.encodePacked(contractId))))) != _to) {
            revert InvalidDuskAssetRecipient();
        }
    }

    function _isZero(bytes memory _data, uint256 _offset, uint256 _length) private pure returns (bool zero_) {
        zero_ = true;
        for (uint256 i; i < _length; i++) {
            if (_data[_offset + i] != 0) return false;
        }
    }
}
