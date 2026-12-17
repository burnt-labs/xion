# Go module archive

A static Go module proxy for module versions that xion release lines pin in
`go.sum` but that no longer resolve anywhere else. The historical release
builds of [ENG-2238](https://linear.app/burnt/issue/ENG-2238) use it as a
fallback after proxy.golang.org:

```
GOPROXY=https://proxy.golang.org,https://raw.githubusercontent.com/burnt-labs/xion/go-module-archive,direct
```

Go checks every file served from here against the `go.sum` of the line that
uses it, so the archive cannot change what a build compiles.

| module | version | needed by | `go.sum` hashes |
|---|---|---|---|
| `github.com/burnt-labs/abstract-account` | `v0.0.0-20240715171948-a5bdc26dd090` | v9.0.2 (`replace github.com/larry0x/abstract-account`) | zip `h1:0rP5S+av9dqAtVbHGAuKONJltzL8/+gsO/PdhmoF5pA=`, go.mod `h1:R+/UYwxE92VUFOWLyyuBa2RRI2lUwb9uHwRWDBrNzx0=` |

The abstract-account commit `a5bdc26dd090` is gone from
burnt-labs/abstract-account, which is now archived, and proxy.golang.org never
cached it. The files here were recovered on 2026-12-17 from the Aliyun Go
module mirror, and both h1 hashes above match.
