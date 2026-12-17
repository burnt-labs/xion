# Team memory index

_Generated; do not edit by hand. Read full notes with memory_read._

## gotcha
- **DKIM genesis imports must preserve effective revocations through the module entrypoint** (`dkim-genesis-module-entrypoint`) ["x/dkim/**"] — The chain initializes DKIM through `AppModule.InitGenesis`, 
- **ZK genesis key validation must dispatch on each key's proof system** (`zk-vkey-proof-system-validation`) ["x/zk/**"] — Use `types.ValidateVKeyForProofSystem(bytes, max, vkey.Proof
