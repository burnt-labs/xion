# Team memory index

_Generated; do not edit by hand. Read full notes with memory_read._

## gotcha
- **CLI bootstrap temporary home must outlive app construction** (`cli-bootstrap-temp-home-lifetime`) [cmd/xiond/root.go] — `NewRootCmd` constructs a full `NewWasmApp` to obtain its en

## module
- **Legacy params store retirement requires coordinated migration wiring changes** (`legacy-params-store-retirement-contract`) ["{app/**,x/globalfee/**,x/jwk/**}"] — The `params` KV store remains a dependency of the globalfee
