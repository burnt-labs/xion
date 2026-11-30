# Team memory index

_Generated; do not edit by hand. Read full notes with memory_read._

## gotcha
- **CLI bootstrap temporary home must outlive app construction** (`cli-bootstrap-temp-home-lifetime`) [cmd/xiond/root.go] — `NewRootCmd` constructs a full `NewWasmApp` to obtain its en
- **Release builds must propagate the selected tag into GoReleaser** (`release-tag-propagation-to-goreleaser`) ["{.github/workflows/*.yaml,make/build.mk,scripts/release_workflow_test.go}"] — GoReleaser's automatic tag selection is ambiguous when a sta
