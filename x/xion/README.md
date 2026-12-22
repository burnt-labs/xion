# XION Module

The XION module provides core platform functionality for the XION blockchain, including platform fee management, WebAuthn signature validation utilities, and support for XION's Abstract Account architecture.

## Overview

XION is a blockchain designed for consumer applications with a focus on user experience through Abstract Accounts. The XION module serves as the foundational layer providing essential platform services and utilities.

## Key Features

### 1. Platform Fee Management

The XION module manages platform fees collected on transactions, providing governance-controlled fee parameters:

#### Platform Percentage

- **Purpose**: Sets the percentage of transaction fees collected as platform revenue
- **Default**: 0% (configurable via governance)
- **Range**: 0-10000 basis points (0-100%)
- **Governance**: Adjustable through `MsgSetPlatformPercentage` proposals

#### Platform Minimums

- **Purpose**: Sets minimum fee amounts required for transactions
- **Default**: Empty (no minimums)
- **Multi-denomination**: Supports different minimums for different token denominations
- **Governance**: Adjustable through `MsgSetPlatformMinimum` proposals

### 2. WebAuthn Signature Validation

The module provides cryptographic validation utilities for WebAuthn signatures used in XION's Abstract Account system:

#### Security Architecture

**Important**: These functions are **UTILITY FUNCTIONS ONLY** - they do not provide authentication or authorization for XION accounts.

XION uses an Abstract Account architecture where:

1. **User accounts are smart contracts** deployed on the XION blockchain
2. **WebAuthn credentials are stored in contract state** during account creation
3. **Authorization happens at the contract level** - each contract validates signatures against its stored credentials
4. **This module provides signature validation utilities** that contracts can use

#### Available Functions

- **`WebAuthNVerifyRegister`**: Validates WebAuthn registration data cryptographically
- **`WebAuthNVerifyAuthenticate`**: Validates WebAuthn authentication assertions cryptographically

#### Security Considerations

The client-controlled parameters (like `rp` - Relying Party URL) in these functions are safe because:

- These functions only validate cryptographic signatures
- They do not grant access to accounts or funds
- Real authorization happens at the Abstract Account contract level
- An attacker cannot use their credential to access another user's account because:
  - The victim's contract only recognizes the victim's stored credentials
  - The attacker's credential is not stored in the victim's contract
  - Contract-level validation prevents unauthorized operations

For detailed security documentation, see the inline comments in `keeper/grpc_query.go`.

## Module Structure

```text
x/xion/
├── client/cli/          # CLI commands for platform fee queries and transactions
├── keeper/              # State management and business logic
│   ├── grpc_query.go   # Query handlers (with detailed security docs)
│   ├── keeper.go       # Core keeper functionality
│   └── msg_server.go   # Transaction message handlers
├── types/               # Protocol buffer definitions and types
│   ├── webauthn.go     # WebAuthn utility functions
│   └── ...
└── module.go           # Cosmos SDK module definition
```

## Queries

### Platform Fee Queries

```bash
# Get current platform percentage
xiond query xion platform-percentage

# Get platform minimum fees
xiond query xion platform-minimum
```

### WebAuthn Validation Queries

```bash
# Validate WebAuthn registration data
xiond query xion webauthn-register [addr] [challenge] [rp] [data]

# Validate WebAuthn authentication assertion
xiond query xion webauthn-authenticate [addr] [challenge] [rp] [credential] [data]
```

### Post-quantum signature verification

`/xion.v1.Query/VerifyPQSignature` verifies an ML-DSA-65 (FIPS 204), SLH-DSA-SHA2-128s or SLH-DSA-SHAKE-128s (FIPS 205) signature. CosmWasm contracts call it with `QueryRequest::Stargate` (JSON response) or `QueryRequest::Grpc` (protobuf response); both paths are whitelisted. A valid signature authorizes nothing by itself: the calling contract decides what it means.

- **Algorithms:** `PQ_SIGNATURE_ALGORITHM_ML_DSA_65` (public key 1,952 bytes, signature 3,309 bytes), `PQ_SIGNATURE_ALGORITHM_SLH_DSA_SHA2_128S` and `PQ_SIGNATURE_ALGORITHM_SLH_DSA_SHAKE_128S` (both: public key 32 bytes, signature 7,856 bytes). A signature made with one SLH-DSA set does not verify under the other. Prefer SHA2-128s unless the signer needs SHAKE: it verifies about 3× faster and costs less gas.
- **Mode:** pure ML-DSA / pure SLH-DSA with an optional FIPS context string. An empty context is the same check the chain's ML-DSA-65 account and validator keys use. Pre-hash variants are not supported.
- **Limits:** message ≤ 16,384 bytes, context ≤ 255 bytes, public key ≤ 2,048 bytes, signature ≤ 8,192 bytes.
- **Result:** `{"verified": true|false}`. Every cryptographic failure (tampered message or signature, wrong-length key or signature, different context) returns `verified: false`.
- **Errors:** a missing request or an unspecified/unknown algorithm returns `ErrInvalidPQVerifyRequest` (codespace `xion`, code 8); an input over its limit returns `ErrPQVerifyInputTooLarge` (code 9). Neither charges gas. wasmd redacts error strings to contracts, so contracts see only that the query failed.
- **Gas:** charged before verification, whether the signature is valid or not: `base + 1 × (public key + signature + message + context bytes)`. The base follows one rule anchored on the SDK's secp256k1 verification price of 1,000 gas: base ≥ worst-case measured verify time ÷ measured secp256k1 verify time × 1,000, rounded up to the next 500, floor 1,000 (`internal/pqverify` benchmarks).

| Algorithm | Base gas | Per byte | Gas, 32 B message | Gas, 1 KiB message | Gas, 16 KiB message + 255 B context (max) |
|---|---|---|---|---|---|
| ML-DSA-65 | 1,000 | 1 | 6,293 | 7,285 | 22,900 |
| SLH-DSA-SHA2-128s | 2,500 | 1 | 10,420 | 11,412 | 27,027 |
| SLH-DSA-SHAKE-128s | 7,000 | 1 | 14,920 | 15,912 | 31,527 |

Contract example (Rust, `cosmwasm-std` 2.x, `prost` for the request encoding):

```rust
#[derive(Clone, PartialEq, prost::Message)]
pub struct QueryVerifyPqSignatureRequest {
    #[prost(int32, tag = "1")]
    pub algorithm: i32, // 1 = ML-DSA-65, 2 = SLH-DSA-SHA2-128s, 3 = SLH-DSA-SHAKE-128s
    #[prost(bytes = "vec", tag = "2")]
    pub public_key: Vec<u8>,
    #[prost(bytes = "vec", tag = "3")]
    pub message: Vec<u8>,
    #[prost(bytes = "vec", tag = "4")]
    pub signature: Vec<u8>,
    #[prost(bytes = "vec", tag = "5")]
    pub context: Vec<u8>,
}

#[derive(serde::Deserialize)]
struct VerifyResponse {
    #[serde(default)]
    verified: bool,
}

let req = QueryVerifyPqSignatureRequest { algorithm: 1, public_key, message, signature, context: vec![] };
#[allow(deprecated)]
let resp: VerifyResponse = deps.querier.query(&QueryRequest::Stargate {
    path: "/xion.v1.Query/VerifyPQSignature".to_string(),
    data: Binary::new(prost::Message::encode_to_vec(&req)),
})?;
if !resp.verified {
    return Err(ContractError::InvalidSignature {});
}
```

## Transactions

### Platform Fee Management (Governance Only)

```bash
# Set platform percentage (requires governance proposal)
xiond tx gov submit-proposal [proposal.json]

# Example proposal to set 5% platform fee:
{
  "messages": [
    {
      "@type": "/burnt.xion.v1.MsgSetPlatformPercentage",
      "authority": "xion10d07y265gmmuvt4z0w9aw880jnsr700jdufnyd",
      "platform_percentage": 500
    }
  ],
  "metadata": "",
  "deposit": "100uxion",
  "title": "Set Platform Fee to 5%",
  "summary": "Proposal to set platform fee percentage to 5%"
}
```

### Adding Authenticators

`xiond tx xion add-authenticator` supports direct, legacy Amino JSON, direct-aux and EIP-191 signing. Textual signing is unavailable with Cosmos SDK 0.55.

## Integration with Other Modules

### Abstract Accounts

- Provides WebAuthn signature validation utilities for Abstract Account contracts
- Contracts use these utilities to validate user authentication assertions
- Security is enforced at the contract level, not in this module

### Fee Abstraction

- Works with the `feeabs` module to enable alternative fee payment methods
- Platform fees are collected in addition to gas fees

### Global Fee

- Integrates with the `globalfee` module for minimum fee requirements
- Platform minimums work alongside global minimums

## Development and Testing

### Running Tests

```bash
# Run unit tests for the XION module
make test-unit

# Run integration tests
make test-integration-xion-send-platform-fee
make test-integration-xion-min-default
make test-integration-xion-min-zero
```

### Key Integration Tests

- **Platform Fee Tests**: Verify fee collection and percentage calculations
- **Minimum Fee Tests**: Ensure minimum fee requirements are enforced
- **WebAuthn Tests**: Validate signature verification utilities
- **Abstract Account Tests**: Test integration with Abstract Account contracts

## Configuration

### Genesis Parameters

```json
{
  "platform_percentage": "0",
  "platform_minimums": []
}
```

### Governance Parameters

- `PlatformPercentage`: Controlled by governance via `MsgSetPlatformPercentage`
- `PlatformMinimums`: Controlled by governance via `MsgSetPlatformMinimum`

## Security

### Platform Fees

- Fee collection is deterministic and transparent
- All fee changes require governance approval
- Platform fees are separate from validator rewards

### WebAuthn Utilities

- Functions validate only cryptographic signatures
- No authentication or authorization is provided by this module
- Security boundaries are clearly documented in code
- Designed to prevent misunderstanding of security model

## Module Dependencies

- **Cosmos SDK**: Standard blockchain functionality
- **WebAuthn Libraries**: `github.com/go-webauthn/webauthn` for cryptographic validation
- **WASM**: Integration with CosmWasm for Abstract Account contracts
- **Bank Module**: For fee collection and transfers
- **Auth Module**: For account management integration

## Versioning

This module follows semantic versioning and is part of the XION blockchain's core module set. Breaking changes to the module interface require coordinated upgrades across the network.
