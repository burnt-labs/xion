# Team memory index

_Generated; do not edit by hand. Read full notes with memory_read._

## dependency
- **SDK shutdown requires idempotent service closure** (`sdk-shutdown-idempotent-close`) [['"app/**"', '"indexer/**"']] — Shutdown may invoke application closure twice under SDK v0.5

## gotcha
- **DKIM genesis imports must preserve effective revocations through the module entrypoint** (`dkim-genesis-module-entrypoint`) ["x/dkim/**"] — The chain initializes DKIM through `AppModule.InitGenesis`, 
- **E2E block waits take a delta rather than a target height** (`e2e-block-waits-use-deltas`) [['"e2e_tests/**"']] — `testutil.WaitForBlocks(ctx, n, chain)` takes a count of add
- **Upgrade suites pin a predecessor image to ensure the upgrade actually runs** (`upgrade-tests-pin-predecessor-image`) [['"e2e_tests/**"', '".github/workflows/e2e-tests.yaml"']] — Upgrade CI must start from the release preceding the target 
- **Xion transfer balance checks must use net recipient credits** (`xion-transfer-net-credit-accounting`) [['"x/xion/keeper/**"', '"x/globalfee/ante/**"', '"app/ante*.go"']] — Xion transfers debit the gross amount but credit recipients 
- **ZK genesis key validation must dispatch on each key's proof system** (`zk-vkey-proof-system-validation`) ["x/zk/**"] — Use `types.ValidateVKeyForProofSystem(bytes, max, vkey.Proof
- **libwasmvm staging exit 3 authorizes a public-library fallback** (`libwasmvm-staging-exit-code-contract`) [['"scripts/stage-private-libwasmvm.sh"', '"Dockerfile"', '".goreleaser/build.yaml"']] — `stage-private-libwasmvm.sh` exit 3 is a build-policy decisi
