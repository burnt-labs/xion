package scripts

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeGo answers the two go commands stage-private-libwasmvm.sh runs. With
// FAKE_WASMVM unset, `go list -m all` fails the way it does when a private
// module cannot be fetched. FAKE_DIR is the module directory that
// `go mod download -json` reports.
const fakeGo = `#!/bin/sh
case "$1" in
list)
  [ -n "${FAKE_WASMVM}" ] || { echo "go: reading module: 410 Gone" >&2; exit 1; }
  echo github.com/burnt-labs/xion
  echo "${FAKE_WASMVM}"
  ;;
mod)
  printf '{\n\t"Path": "%s",\n\t"Dir": "%s"\n}\n' "$4" "${FAKE_DIR}"
  ;;
*)
  exit 2
  ;;
esac
`

// A public build exits 3 so the caller downloads the public libwasmvm. A build
// whose go.mod pulls private forks must never exit 3: when the wasmvm module
// cannot be resolved or does not ship <lib>.xz it fails instead of silently
// linking the public, unpatched library.
func TestStagePrivateLibwasmvmFailsClosed(t *testing.T) {
	const lib = "libwasmvm_muslc.x86_64.a"
	const public = "module github.com/burnt-labs/xion\n\ngo 1.26\n\n" +
		"require github.com/CosmWasm/wasmvm/v3 v3.0.10\n"
	const private = "module github.com/burnt-labs/xion\n\ngo 1.26\n\nreplace (\n" +
		"\tgithub.com/CosmWasm/wasmd => github.com/burnt-labs/wasmd_private v0.70.6-rc.4-xion.1\n" +
		"\tgithub.com/CosmWasm/wasmvm/v3 => github.com/burnt-labs/wasmvm_priv/v3 v3.0.10-rc.4\n)\n\n" +
		"require github.com/CosmWasm/wasmvm/v3 v3.0.10\n"
	// The private test must not match public forks of the same upstreams.
	const publicForks = "module github.com/burnt-labs/xion\n\ngo 1.26\n\n" +
		"replace github.com/strangelove-ventures/tokenfactory => github.com/burnt-labs/tokenfactory v0.55.0-xion.1\n\n" +
		"require github.com/burnt-labs/barretenberg-go v0.6.1\n"

	script, err := filepath.Abs("stage-private-libwasmvm.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name       string
		gomod      string
		e2eGomod   string
		resolves   bool // go list finds the wasmvm module
		shipsXz    bool // the module directory has internal/api/<lib>.xz
		wantCode   int
		wantStderr string
	}{
		{name: "public module without the library", gomod: public, resolves: true, wantCode: 3},
		{name: "public, wasmvm unresolved", gomod: public, wantCode: 3},
		{name: "public forks only", gomod: publicForks, resolves: true, wantCode: 3},
		{name: "private, no credentials", gomod: private, wantCode: 1,
			wantStderr: "github.com/burnt-labs/wasmd_private github.com/burnt-labs/wasmvm_priv) but the wasmvm module could not be resolved"},
		{name: "private, module without the library", gomod: private, resolves: true, wantCode: 1,
			wantStderr: "does not ship internal/api/" + lib + ".xz"},
		{name: "private only in e2e_tests", gomod: public, e2eGomod: private, wantCode: 1,
			wantStderr: "refusing to fall back to the public libwasmvm"},
		{name: "private module ships the library", gomod: private, resolves: true, shipsXz: true, wantCode: 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.shipsXz {
				if _, err := exec.LookPath("xz"); err != nil {
					t.Skip("xz not installed")
				}
			}
			repo, bin, mod, dest := t.TempDir(), t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "out")
			writeFile(t, filepath.Join(repo, "go.mod"), c.gomod, 0o600)
			if c.e2eGomod != "" {
				writeFile(t, filepath.Join(repo, "e2e_tests", "go.mod"), c.e2eGomod, 0o600)
			}
			writeFile(t, filepath.Join(bin, "go"), fakeGo, 0o755)
			api := filepath.Join(mod, "internal", "api")
			writeFile(t, filepath.Join(api, "README"), "", 0o600)
			if c.shipsXz {
				writeFile(t, filepath.Join(api, lib), "patched library", 0o600)
				if out, err := exec.Command("xz", filepath.Join(api, lib)).CombinedOutput(); err != nil {
					t.Fatalf("xz: %v: %s", err, out)
				}
			}

			env := []string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"), "FAKE_DIR=" + mod}
			if c.resolves {
				env = append(env, "FAKE_WASMVM=github.com/CosmWasm/wasmvm/v3")
			}
			cmd := exec.Command("bash", script, lib, dest)
			cmd.Dir = repo
			cmd.Env = append(os.Environ(), env...)
			var stderr strings.Builder
			cmd.Stderr = &stderr
			err := cmd.Run()
			code := 0
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				code = exitErr.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if code != c.wantCode {
				t.Fatalf("exit %d, want %d; stderr: %s", code, c.wantCode, stderr.String())
			}
			if !strings.Contains(stderr.String(), c.wantStderr) {
				t.Fatalf("stderr %q does not contain %q", stderr.String(), c.wantStderr)
			}
			_, staged := os.Stat(filepath.Join(dest, ".libwasmvm-from-module"))
			if (staged == nil) != (c.wantCode == 0) {
				t.Fatalf("staged marker present=%v, want %v", staged == nil, c.wantCode == 0)
			}
			if c.wantCode == 0 {
				got, err := os.ReadFile(filepath.Join(dest, lib))
				if err != nil || string(got) != "patched library" {
					t.Fatalf("staged %s = %q, %v", lib, got, err)
				}
			}
		})
	}
}

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}
