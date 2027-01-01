package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

type releaseStep struct {
	Name string         `json:"name"`
	Uses string         `json:"uses"`
	Run  string         `json:"run"`
	With map[string]any `json:"with"`
	Env  map[string]any `json:"env"`
}

type releaseJob struct {
	Name            string         `json:"name"`
	Uses            string         `json:"uses"`
	With            map[string]any `json:"with"`
	Needs           any            `json:"needs"`
	If              string         `json:"if"`
	ContinueOnError any            `json:"continue-on-error"`
	Steps           []releaseStep  `json:"steps"`
	Secrets         any            `json:"secrets"`
	Permissions     map[string]any `json:"permissions"`
}

func readReleaseWorkflow(t *testing.T, name string) map[string]releaseJob {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", ".github", "workflows", name))
	if err != nil {
		t.Fatal(err)
	}
	var w struct {
		Jobs map[string]releaseJob `json:"jobs"`
	}
	if err := yaml.Unmarshal(b, &w); err != nil {
		t.Fatal(err)
	}
	if len(w.Jobs) == 0 {
		t.Fatal("no workflow jobs")
	}
	return w.Jobs
}

func releaseNeeds(t *testing.T, j releaseJob) []string {
	t.Helper()
	switch n := j.Needs.(type) {
	case nil:
		return nil
	case string:
		return []string{n}
	case []any:
		var out []string
		for _, v := range n {
			s, ok := v.(string)
			if !ok {
				t.Fatalf("non-string job dependency: %v", v)
			}
			out = append(out, s)
		}
		return out
	default:
		t.Fatalf("unexpected dependency shape: %T", n)
		return nil
	}
}

func releaseStepByName(t *testing.T, j releaseJob, name string) (releaseStep, int) {
	t.Helper()
	for i, step := range j.Steps {
		if step.Name == name {
			return step, i
		}
	}
	t.Fatalf("missing step %q", name)
	return releaseStep{}, -1
}

// The only condition a release gate may carry: a historical release line
// (ENG-2238, .github/release-line.env) skips the checks that test today's
// tooling against an old line's code.
const historicalSkip = "needs.check-ref.outputs.historical != 'true'"

func TestReleasePublicationGates(t *testing.T) {
	jobs := readReleaseWorkflow(t, "create-release.yaml")
	scan, ok := jobs["vulncheck"]
	if !ok {
		t.Fatal("release publication has no vulnerability gate")
	}
	if scan.Uses != "./.github/workflows/govulncheck.yaml" {
		t.Fatal("release does not call the existing vulnerability scanner")
	}
	if !slices.Contains(releaseNeeds(t, scan), "check-ref") {
		t.Fatal("scanner can run before ref validation")
	}
	for _, name := range []string{"vulncheck", "push-docker", "create-release"} {
		j, ok := jobs[name]
		if !ok {
			t.Fatalf("missing job %s", name)
		}
		if j.ContinueOnError != nil && j.ContinueOnError != false {
			t.Fatalf("%s overrides the successful-dependency gate", name)
		}
	}
	// No condition of its own beyond the historical skip: a private build
	// skips push-docker because the docker and e2e jobs it waits for are
	// skipped (they need the Darwin build, which a private build does not
	// make), and a skipped dependency skips it too.
	for _, name := range []string{"vulncheck", "push-docker"} {
		if j := jobs[name]; j.If != "" && j.If != historicalSkip {
			t.Fatalf("%s overrides the successful-dependency gate: if=%q", name, j.If)
		}
	}
	for _, name := range []string{"push-docker", "create-release"} {
		deps := releaseNeeds(t, jobs[name])
		for _, gate := range []string{"lint", "update-swagger", "unit-tests", "vulncheck", "docker-scout", "e2e-tests"} {
			if !slices.Contains(deps, gate) {
				t.Errorf("%s can publish without %s succeeding", name, gate)
			}
		}
	}
	// create-release needs a condition, so that a historical line can release
	// with its checks skipped. It must still demand success from every gate
	// on a public release and never run for a private build.
	cond := strings.ReplaceAll(strings.Join(strings.Fields(jobs["create-release"].If), " "), "( ", "(")
	if strings.Contains(cond, "always()") || !strings.HasPrefix(cond, "!cancelled() && needs.check-ref.outputs.private != 'true' && ") {
		t.Fatalf("create-release condition does not fail closed: %q", cond)
	}
	for _, gate := range []string{"build-linux", "build-darwin"} {
		if !strings.Contains(cond, "needs."+gate+".result == 'success' &&") {
			t.Errorf("create-release can run without %s succeeding: %q", gate, cond)
		}
	}
	public := "(needs.check-ref.outputs.historical == 'true' || ("
	for i, gate := range []string{"lint", "update-swagger", "unit-tests", "vulncheck", "push-docker", "docker-scout", "e2e-tests"} {
		if i > 0 {
			public += " && "
		}
		public += "needs." + gate + ".result == 'success'"
	}
	public += "))"
	if !strings.HasSuffix(cond, public) {
		t.Fatalf("create-release does not require every gate on a public release:\n got %q\nwant suffix %q", cond, public)
	}
	if h, _ := jobs["create-release"].With["historical"].(string); h != "${{ needs.check-ref.outputs.historical == 'true' }}" {
		t.Errorf("create-release does not hand the mode to GoReleaser: historical=%q", h)
	}
}

// Historical mode is decided only by the exact marker line in the tagged
// tree's .github/release-line.env; any other content, or no file, is a
// normal release.
func TestHistoricalModeMarker(t *testing.T) {
	steps := map[string]releaseStep{}
	jobs := readReleaseWorkflow(t, "create-release.yaml")
	steps["create-release"], _ = releaseStepByName(t, jobs["check-ref"], "Decide historical mode")
	bt := readReleaseWorkflow(t, "build-test.yaml")
	steps["build-test"], _ = releaseStepByName(t, bt["mode"], "Decide historical mode")
	cases := []struct {
		name, env string
		want      string
	}{
		{"no marker file", "", "false"},
		{"historical line", "RELEASE_HISTORICAL=true\nRELEASE_GOTOOLCHAIN=go1.21.11\n", "true"},
		{"marker off", "RELEASE_HISTORICAL=false\n", "false"},
		{"marker in a comment", "# RELEASE_HISTORICAL=true\n", "false"},
	}
	for wf, step := range steps {
		for _, c := range cases {
			t.Run(wf+"/"+c.name, func(t *testing.T) {
				dir := t.TempDir()
				if c.env != "" {
					if err := os.MkdirAll(filepath.Join(dir, ".github"), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(dir, ".github", "release-line.env"), []byte(c.env), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				out := filepath.Join(dir, "output")
				cmd := exec.Command("bash", "-e", "-o", "pipefail", "-c", step.Run)
				cmd.Dir = dir
				cmd.Env = append(os.Environ(), "GITHUB_OUTPUT="+out)
				if b, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%v: %s", err, b)
				}
				b, _ := os.ReadFile(out)
				if got := string(b); got != "historical="+c.want+"\n" {
					t.Fatalf("outputs %q, want historical=%s", got, c.want)
				}
			})
		}
	}
	// Build and Test on a historical line builds the release binaries
	// instead of running the checks.
	for _, name := range []string{"lint", "vulncheck", "update-swagger", "unit-tests", "build-docker", "build-docker-arm64"} {
		if j := bt[name]; j.If != "needs.mode.outputs.historical != 'true'" || !slices.Contains(releaseNeeds(t, j), "mode") {
			t.Errorf("build-test %s does not skip on a historical line: if=%q", name, j.If)
		}
	}
	// Every Docker build call skips too, however many per-architecture callers there are.
	for name, j := range bt {
		if j.Uses == "./.github/workflows/docker-build.yaml" && (j.If != "needs.mode.outputs.historical != 'true'" || !slices.Contains(releaseNeeds(t, j), "mode")) {
			t.Errorf("build-test %s builds Docker images on a historical line: if=%q", name, j.If)
		}
	}
	for name, uses := range map[string]string{"build-linux-historical": "./.github/workflows/binaries-linux.yaml", "build-darwin-historical": "./.github/workflows/binaries-darwin.yaml"} {
		if j := bt[name]; j.Uses != uses || j.If != "needs.mode.outputs.historical == 'true'" {
			t.Errorf("build-test %s: uses=%q if=%q", name, j.Uses, j.If)
		}
	}
}

// A historical release never moves the Homebrew cask and gets no changelog.
func TestHistoricalReleaseSkipsHomebrew(t *testing.T) {
	jobs := readReleaseWorkflow(t, "exec-goreleaser.yaml")
	step, _ := releaseStepByName(t, jobs["build-release"], "Determine goreleaser skip flags")
	for _, c := range []struct{ historical, skipRelease, want string }{
		{"false", "", "fury"},
		{"true", "", "fury,homebrew"},
		{"false", "true", "fury,homebrew"},
	} {
		out := filepath.Join(t.TempDir(), "output")
		cmd := exec.Command("bash", "-e", "-o", "pipefail", "-c", step.Run)
		cmd.Env = append(os.Environ(), "GITHUB_OUTPUT="+out, "HISTORICAL="+c.historical, "SKIP_GITHUB_RELEASE="+c.skipRelease)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, b)
		}
		if b, _ := os.ReadFile(out); string(b) != "flags="+c.want+"\n" {
			t.Errorf("historical=%s skip_release=%q: %q, want flags=%s", c.historical, c.skipRelease, b, c.want)
		}
	}
	if h, _ := step.Env["HISTORICAL"].(string); h != "${{ inputs.historical && 'true' || 'false' }}" {
		t.Errorf("skip flags read HISTORICAL from %q", h)
	}
	run, _ := releaseStepByName(t, jobs["build-release"], "Run GoReleaser")
	if h, _ := run.Env["RELEASE_HISTORICAL"].(string); h != "${{ inputs.historical && 'true' || '' }}" {
		t.Errorf("GoReleaser gets RELEASE_HISTORICAL=%q", h)
	}
	b, err := os.ReadFile(filepath.Join("..", ".goreleaser", "release.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `disable: '{{ if index .Env "RELEASE_HISTORICAL" }}{{ .Env.RELEASE_HISTORICAL }}{{ else }}false{{ end }}'`) {
		t.Error("the changelog is not disabled for a historical release")
	}
}

// A historical line pins its original Go toolchain through make, which passes
// it into the goreleaser-cross container; without the marker file nothing
// changes.
func TestHistoricalToolchainPin(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "make", "build.mk"))
	if err != nil {
		t.Fatal(err)
	}
	mk := string(b)
	if !strings.Contains(mk, "\n-include .github/release-line.env\n") {
		t.Fatal("make/build.mk does not read .github/release-line.env")
	}
	for _, target := range []string{"build-all:", "build-local:", "release-snapshot:", "release:"} {
		_, rest, ok := strings.Cut(mk, "\n"+target+"\n")
		if !ok {
			t.Fatalf("make/build.mk: missing %s target", target)
		}
		recipe, _, _ := strings.Cut(rest, "\n\n")
		if !strings.Contains(recipe, "$(GOTOOLCHAIN_ENV) ") {
			t.Errorf("make/build.mk %s does not pass the line's Go toolchain into the container", target)
		}
		// The two compiling targets also link the Rust unwinder for a
		// historical line.
		if (target == "build-all:" || target == "build-local:") && !strings.Contains(recipe, "$(HISTORICAL_BUILD_ENV) ") {
			t.Errorf("make/build.mk %s does not pass the historical link flags", target)
		}
	}
	if !strings.Contains(mk, "\nHISTORICAL_BUILD_ENV := $(if $(filter true,$(RELEASE_HISTORICAL)),--env XION_EXTRA_EXTLDFLAGS=-lunwind,)\n") {
		t.Error("make/build.mk does not link libunwind for a historical line only")
	}
	b, err = os.ReadFile(filepath.Join("..", ".goreleaser", "build.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `-extldflags '-static -lm -Wl,-z,stack-size=8388608{{ with index .Env "XION_EXTRA_EXTLDFLAGS" }} {{ . }}{{ end }}'`) {
		t.Error(".goreleaser/build.yaml does not append XION_EXTRA_EXTLDFLAGS to the Linux link")
	}
}

// wasmvm v1 links one libwasmvm_muslc.a on both Linux architectures, so the
// build hook stages both targets' archives under the same name. build-all, the
// only multi-target build, must then build one target at a time; a line on
// wasmvm v2 or later keeps GoReleaser's default parallelism.
func TestWasmvmV1BuildAllSerial(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make not installed")
	}
	mk, err := filepath.Abs(filepath.Join("..", "make", "build.mk"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, require string
		serial        bool
	}{
		{"wasmvm v1", "github.com/CosmWasm/wasmvm v1.5.9", true},
		{"wasmvm v3", "github.com/CosmWasm/wasmvm/v3 v3.0.2", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			gomod := "module example.com/line\n\nrequire (\n\t" + tc.require + "\n)\n"
			if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(gomod), 0o644); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("make", "-s", "-n", "-C", dir, "-f", mk, "build-all")
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("make -n build-all: %v", err)
			}
			if got := strings.Contains(string(out), "--parallelism 1"); got != tc.serial {
				t.Errorf("build-all serial = %v, want %v:\n%s", got, tc.serial, out)
			}
		})
	}
}

// A historical line can name a fallback module proxy in its release-line.env
// (RELEASE_GOPROXY) for a go.sum entry that no longer resolves upstream. Both
// compiling targets must pass it into the container, and a line without it
// keeps the container's default GOPROXY.
func TestHistoricalGoproxyFallback(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make not installed")
	}
	mk, err := filepath.Abs(filepath.Join("..", "make", "build.mk"))
	if err != nil {
		t.Fatal(err)
	}
	const proxy = "https://proxy.golang.org,https://raw.githubusercontent.com/burnt-labs/xion/go-module-archive,direct"
	for _, tc := range []struct {
		name, env string
		want      bool
	}{
		{"fallback proxy", "RELEASE_HISTORICAL=true\nRELEASE_GOTOOLCHAIN=go1.21.10\nRELEASE_GOPROXY=" + proxy + "\n", true},
		{"historical without fallback", "RELEASE_HISTORICAL=true\nRELEASE_GOTOOLCHAIN=go1.21.10\n", false},
		{"current line", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/line\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if tc.env != "" {
				if err := os.MkdirAll(filepath.Join(dir, ".github"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, ".github", "release-line.env"), []byte(tc.env), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for _, target := range []string{"build-all", "build-local"} {
				out, err := exec.Command("make", "-s", "-n", "-C", dir, "-f", mk, target, "GOOS=linux", "GOARCH=amd64").Output()
				if err != nil {
					t.Fatalf("make -n %s: %v", target, err)
				}
				got := strings.Contains(string(out), "--env GOPROXY="+proxy+" ")
				if got != tc.want {
					t.Errorf("%s passes GOPROXY = %v, want %v:\n%s", target, got, tc.want, out)
				}
				if !tc.want && strings.Contains(string(out), "GOPROXY") {
					t.Errorf("%s sets GOPROXY without a fallback:\n%s", target, out)
				}
			}
		})
	}
}

// barretenberg-go v0.4.0 (v29, v30) publishes no musl archives, so those lines
// set RELEASE_BARRETENBERG_GNU and make passes XION_BARRETENBERG_GNU into the
// goreleaser container. Nothing else gets it.
func TestHistoricalBarretenbergGnu(t *testing.T) {
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make not installed")
	}
	mk, err := filepath.Abs(filepath.Join("..", "make", "build.mk"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, env string
		want      bool
	}{
		{"gnu barretenberg", "RELEASE_HISTORICAL=true\nRELEASE_GOTOOLCHAIN=go1.25.4\nRELEASE_BARRETENBERG_GNU=true\n", true},
		{"historical musl barretenberg", "RELEASE_HISTORICAL=true\nRELEASE_GOTOOLCHAIN=go1.25.4\n", false},
		{"current line", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/line\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if tc.env != "" {
				if err := os.MkdirAll(filepath.Join(dir, ".github"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, ".github", "release-line.env"), []byte(tc.env), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for _, target := range []string{"build-all", "build-local"} {
				out, err := exec.Command("make", "-s", "-n", "-C", dir, "-f", mk, target, "GOOS=linux", "GOARCH=amd64").Output()
				if err != nil {
					t.Fatalf("make -n %s: %v", target, err)
				}
				if got := strings.Contains(string(out), "--env XION_BARRETENBERG_GNU=true "); got != tc.want {
					t.Errorf("%s passes XION_BARRETENBERG_GNU = %v, want %v:\n%s", target, got, tc.want, out)
				}
			}
		})
	}

	build, err := os.ReadFile(filepath.Join("..", ".goreleaser", "build.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`{{ if and (eq .Os "linux") (ne (index .Env "XION_BARRETENBERG_GNU") "true") }}musl{{ else }}gnu{{ end }}`,
		`{{- if eq (index .Env "XION_BARRETENBERG_GNU") "true" }}CC=x86_64-linux-gnu-gcc`,
		`{{- if eq (index .Env "XION_BARRETENBERG_GNU") "true" }}CXX=x86_64-linux-gnu-g++`,
		`{{- if eq .Arch "arm64" }}CC=/opt/zig-0.14.1/bin/aarch64-linux-musl-zig-cc{{- end }}`,
		`-lxion_res_init`,
	} {
		if !strings.Contains(string(build), want) {
			t.Errorf(".goreleaser/build.yaml lacks %q", want)
		}
	}

	sums, err := os.ReadFile("barretenberg-checksums.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, asset := range []string{"darwin_amd64", "darwin_arm64", "linux_amd64", "linux_arm64"} {
		if !regexp.MustCompile(`(?m)^v0\.4\.0 [0-9a-f]{64} libbarretenberg_` + asset + `\.a$`).Match(sums) {
			t.Errorf("barretenberg-checksums.txt has no v0.4.0 entry for %s", asset)
		}
	}
}

// The release-line marker checkouts run in jobs holding a write token, so they
// use a reviewed commit rather than a movable tag.
func TestHistoricalMarkerCheckoutPinned(t *testing.T) {
	pinned := regexp.MustCompile(`^actions/checkout@[0-9a-f]{40}$`)
	for _, wf := range []string{"build-test.yaml", "create-release.yaml", "publish-release.yaml"} {
		found := 0
		for name, job := range readReleaseWorkflow(t, wf) {
			for _, step := range job.Steps {
				if step.Name != "Check out the release-line marker" {
					continue
				}
				found++
				if !pinned.MatchString(step.Uses) {
					t.Errorf("%s %s: marker checkout uses %q, want a full commit SHA", wf, name, step.Uses)
				}
			}
		}
		if found != 1 {
			t.Errorf("%s: found %d marker checkouts, want 1", wf, found)
		}
	}
}

func TestReleaseTagGuard(t *testing.T) {
	jobs := readReleaseWorkflow(t, "create-release.yaml")
	step, _ := releaseStepByName(t, jobs["check-ref"], "Require a release tag ref")
	cases := []struct {
		kind, ref string
		pass      bool
	}{
		{"tag", "v31.0.2", true},
		{"tag", "v31.0.2-rc2", true},
		{"branch", "main", false},
		{"branch", "v31.0.2", false},
		{"tag", "v31.0", false},
		{"tag", "v31.0.2-rc", false},
		{"tag", "v31.0.2;exit 0", false},
	}
	for _, c := range cases {
		t.Run(c.kind+"_"+c.ref, func(t *testing.T) {
			cmd := exec.Command("bash", "-e", "-o", "pipefail", "-c", step.Run)
			cmd.Env = append(os.Environ(), "REF_TYPE="+c.kind, "REF_NAME="+c.ref)
			output, err := cmd.CombinedOutput()
			if (err == nil) != c.pass {
				t.Fatalf("pass=%v, err=%v: %s", c.pass, err, output)
			}
		})
	}
}

// TestChangelogBaseIsWired checks that GoReleaser gets the base from the script.
func TestChangelogBaseIsWired(t *testing.T) {
	j := readReleaseWorkflow(t, "exec-goreleaser.yaml")["build-release"]
	step, at := releaseStepByName(t, j, "Determine changelog base")
	run, runAt := releaseStepByName(t, j, "Run GoReleaser")
	if at > runAt {
		t.Fatal("the changelog base must be known before GoReleaser runs")
	}
	if !strings.Contains(step.Run, `scripts/changelog-base.sh "$RELEASE_TAG"`) || step.Env["RELEASE_TAG"] != "${{ github.ref_name }}" {
		t.Fatalf("unexpected changelog base step: %+v", step)
	}
	if got := run.Env["GORELEASER_PREVIOUS_TAG"]; got != "${{ steps.changelog-base.outputs.tag }}" {
		t.Fatalf("GoReleaser does not use the changelog base: %v", got)
	}
}

// TestChangelogBase runs the script in a throwaway repository with a fake curl.
// The base must be the recommended version of the live upgrade on the release's
// own network: testnet for a candidate, mainnet for a final version.
func TestChangelogBase(t *testing.T) {
	script, err := filepath.Abs("changelog-base.sh")
	if err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{
			"-c", "user.name=test", "-c", "user.email=test@example.com",
			"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false", "-c", "core.hooksPath=/dev/null",
		}, args...)...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	commit := func(tags ...string) {
		git("commit", "-q", "--allow-empty", "-m", tags[0])
		for _, tag := range tags {
			git("tag", "-a", "-m", tag, tag)
		}
	}
	git("init", "-q", "-b", "main")
	commit("v34.0.0")
	commit("v35.0.0-rc5")
	commit("v35.0.0-rc6", "v35.0.1")
	commit("v36.0.0-rc1")
	commit("v36.0.0-rc2", "v36.0.0")
	commit("v36.0.1") // released, never recommended
	commit("v37.0.0-rc1")
	git("checkout", "-q", "-b", "hotfix", "v35.0.1")
	commit("v35.0.2")

	const (
		mainnet = "xion-mainnet-1"
		testnet = "xion-testnet-2"
	)
	for name, tc := range map[string]struct {
		tag, want   string
		live        map[string]string // network: version its node reports
		recommended map[string]string // network/upgrade: recommended tag
		warns       bool
	}{
		"final version starts at mainnet": {
			tag: "v36.0.0", want: "v35.0.1",
			live:        map[string]string{mainnet: "v35.0.1", testnet: "v36.0.0-rc1"},
			recommended: map[string]string{mainnet + "/v35": "v35.0.1", testnet + "/v36": "v36.0.0-rc1"},
		},
		"candidate starts at testnet": {
			tag: "v36.0.0-rc2", want: "v36.0.0-rc1",
			live:        map[string]string{mainnet: "v35.0.1", testnet: "v36.0.0-rc1"},
			recommended: map[string]string{mainnet + "/v35": "v35.0.1", testnet + "/v36": "v36.0.0-rc1"},
		},
		"recommended version wins over an older one a node still runs": {
			tag: "v36.0.0-rc1", want: "v35.0.0-rc6",
			live:        map[string]string{testnet: "v35.0.0-rc5"},
			recommended: map[string]string{testnet + "/v35": "v35.0.0-rc6"},
		},
		"a release that was never deployed is not the base": {
			tag: "v37.0.0-rc1", want: "v36.0.0-rc2",
			live:        map[string]string{testnet: "v36.0.0-rc2"},
			recommended: map[string]string{testnet + "/v36": "v36.0.0-rc2"},
		},
		"rebuild of the live version starts at the upgrade before it": {
			tag: "v36.0.0", want: "v35.0.1",
			live:        map[string]string{mainnet: "v36.0.0"},
			recommended: map[string]string{mainnet + "/v36": "v36.0.0", mainnet + "/v35": "v35.0.1"},
		},
		"patch for an older line": {
			tag: "v35.0.2", want: "v35.0.1",
			live:        map[string]string{mainnet: "v36.0.0"},
			recommended: map[string]string{mainnet + "/v36": "v36.0.0", mainnet + "/v35": "v35.0.1"},
		},
		"unreachable network falls back with a warning": {
			tag: "v36.0.0-rc2", want: "v35.0.1", warns: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			fake := "#!/usr/bin/env bash\nfor url; do :; done\ncase \"$url\" in\n"
			for network, version := range tc.live {
				fake += "https://api." + network + `.burnt.com/*) echo '{"application_version":{"version":"` + version + "\"}}' ;;\n"
			}
			for key, tag := range tc.recommended {
				network, upgrade, _ := strings.Cut(key, "/")
				fake += "*/" + network + "/main/releases/" + upgrade + `.json) echo '{"binaries":{"linux/amd64":"https://github.com/burnt-labs/xion/releases/download/` + tag + "/xiond.tar.gz?checksum=sha256:0\"}}' ;;\n"
			}
			fake += "*) exit 22 ;;\nesac\n"
			if err := os.WriteFile(filepath.Join(dir, "curl"), []byte(fake), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(script, tc.tag)
			cmd.Dir = repo
			cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			var stderr strings.Builder
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("%v\n%s", err, stderr.String())
			}
			if got := strings.TrimSpace(string(out)); got != tc.want {
				t.Errorf("got %q, want %q\n%s", got, tc.want, stderr.String())
			}
			if got := strings.Contains(stderr.String(), "::warning::"); got != tc.warns {
				t.Errorf("warning = %v, want %v\n%s", got, tc.warns, stderr.String())
			}
		})
	}
}

func TestReleaseArtifactsRequired(t *testing.T) {
	jobs := readReleaseWorkflow(t, "exec-goreleaser.yaml")
	step, moveIndex := releaseStepByName(t, jobs["build-release"], "Move artifacts")
	_, signingIndex := releaseStepByName(t, jobs["build-release"], "Import package signing GPG key")
	if moveIndex >= signingIndex {
		t.Fatal("artifacts are validated after signing-key import")
	}
	files := []string{
		"xiond_linux_amd64_v1/bin/xiond-linux-amd64",
		"xiond_linux_arm64_v8.0/bin/xiond-linux-arm64",
		"xiond_darwin_amd64_v1/bin/xiond-darwin-amd64",
		"xiond_darwin_arm64_v8.0/bin/xiond-darwin-arm64",
	}
	// The binary jobs build to dist/<os>_<arch>/xiond_<os>_<arch>_<variant>/bin/
	// and upload dist/**/xiond-<os>-<arch>, so the artifact root is dist/ and
	// merge-multiple extracts each binary under runner.temp/<os>_<arch>/.
	downloaded := func(name string) string {
		parts := strings.SplitN(strings.TrimPrefix(name, "xiond_"), "_", 3)
		return filepath.Join(parts[0]+"_"+parts[1], name)
	}
	runCase := func(t *testing.T, bad string, empty bool) {
		t.Helper()
		work := t.TempDir()
		input := filepath.Join(work, "input")
		for _, name := range files {
			if name == bad && !empty {
				continue
			}
			path := filepath.Join(input, downloaded(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			contents := []byte("presence-check fixture\n")
			if name == bad {
				contents = nil
			}
			if err := os.WriteFile(path, contents, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		script := strings.ReplaceAll(step.Run, "${{ runner.temp }}", input)
		cmd := exec.Command("bash", "-e", "-o", "pipefail", "-c", script)
		cmd.Dir = work
		output, err := cmd.CombinedOutput()
		if bad != "" {
			if err == nil {
				t.Fatalf("artifact preparation accepted missing/empty %s", bad)
			}
			if !strings.Contains(string(output), "Missing prebuilt binary") {
				t.Fatalf("wrong failure, err=%v: %s", err, output)
			}
			return
		}
		if err != nil {
			t.Fatalf("complete artifacts rejected: %v: %s", err, output)
		}
		for _, name := range files {
			b, err := os.ReadFile(filepath.Join(work, "dist", name))
			if err != nil || string(b) != "presence-check fixture\n" {
				t.Fatalf("binary not preserved at expected prebuilt path %s: %v", name, err)
			}
		}
	}
	t.Run("complete", func(t *testing.T) { runCase(t, "", false) })
	for _, name := range files {
		t.Run("missing_"+name, func(t *testing.T) { runCase(t, name, false) })
		t.Run("empty_"+name, func(t *testing.T) { runCase(t, name, true) })
	}
}

// The Fury job builds the deb/rpm/apk packages. An rc tag can sit on the
// release commit (v31.0.1-rc1 and v31.0.1 on 3ef408a), and GoReleaser picks
// the highest-sorting tag on HEAD by itself, which is the rc, so the job must
// check out and name the resolved tag explicitly.
// An rc tag can share the release commit (v31.0.1-rc1 and v31.0.1 on 3ef408a),
// and GoReleaser left to itself takes the highest-sorting tag on HEAD, the rc:
// v31.0.1 shipped binaries reporting v31.0.1-rc1. Every Create Release build
// job pins GoReleaser to the triggering tag, and build-local hands it to the
// goreleaser-cross container.
func TestReleaseBinariesPinCurrentTag(t *testing.T) {
	const want = "${{ github.ref_type == 'tag' && github.ref_name || '' }}"
	for _, wf := range []string{"binaries-linux.yaml", "binaries-darwin.yaml"} {
		job, ok := readReleaseWorkflow(t, wf)["build-binaries"]
		if !ok {
			t.Fatalf("%s: missing build-binaries job", wf)
		}
		var found int
		for _, step := range job.Steps {
			if !strings.Contains(step.Run, "make build-") {
				continue
			}
			found++
			if cur, _ := step.Env["GORELEASER_CURRENT_TAG"].(string); cur != want {
				t.Errorf("%s: step %q sets GORELEASER_CURRENT_TAG to %q, want %q", wf, step.Name, cur, want)
			}
		}
		if found != 1 {
			t.Fatalf("%s: found %d make build steps, want 1", wf, found)
		}
	}

	b, err := os.ReadFile(filepath.Join("..", "make", "build.mk"))
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"build-local:", "build-all:"} {
		_, rest, ok := strings.Cut(string(b), "\n"+target+"\n")
		if !ok {
			t.Fatalf("make/build.mk: missing %s target", target)
		}
		recipe, _, _ := strings.Cut(rest, "\n\n")
		if !strings.Contains(recipe, "--env GORELEASER_CURRENT_TAG ") {
			t.Errorf("make/build.mk %s does not pass GORELEASER_CURRENT_TAG into the container", target)
		}
	}
}

func TestPublishFuryPackagesResolvedTag(t *testing.T) {
	jobs := readReleaseWorkflow(t, "publish-release.yaml")
	fury, ok := jobs["publish-fury"]
	if !ok {
		t.Fatal("missing publish-fury job")
	}
	if !slices.Contains(releaseNeeds(t, fury), "resolve-tag") {
		t.Fatal("publish-fury does not wait for the resolved tag")
	}
	const tag = "${{ needs.resolve-tag.outputs.tag }}"
	checkout, _ := releaseStepByName(t, fury, "Checkout")
	if ref, _ := checkout.With["ref"].(string); ref != "refs/tags/"+tag {
		t.Fatalf("publish-fury checks out %q, not the resolved release tag", ref)
	}
	if depth := checkout.With["fetch-depth"]; depth != float64(0) {
		t.Fatalf("publish-fury needs full history for GoReleaser, got fetch-depth %v", depth)
	}
	goreleaser, _ := releaseStepByName(t, fury, "Run GoReleaser (packages)")
	if cur, _ := goreleaser.Env["GORELEASER_CURRENT_TAG"].(string); cur != tag {
		t.Fatalf("GoReleaser current tag is %q, not the resolved release tag", cur)
	}
}

func TestPublishResolveTagGuard(t *testing.T) {
	jobs := readReleaseWorkflow(t, "publish-release.yaml")
	step, _ := releaseStepByName(t, jobs["resolve-tag"], "Determine release tag")
	cases := []struct {
		input, event, ref string
		want, rc          string
	}{
		{"", "v31.0.1", "v31.0.1", "v31.0.1", "false"},
		{"", "v31.0.2-rc2", "v31.0.2-rc2", "v31.0.2-rc2", "true"},
		{"v31.0.1", "", "release/v31", "v31.0.1", "false"},
		{"", "", "release/v31", "", ""},
		{"v31.0", "", "release/v31", "", ""},
		{"v31.0.1;exit 0", "", "release/v31", "", ""},
	}
	for _, c := range cases {
		t.Run(c.input+"|"+c.event+"|"+c.ref, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "output")
			cmd := exec.Command("bash", "-e", "-o", "pipefail", "-c", step.Run)
			cmd.Env = append(os.Environ(),
				"RELEASE_TAG_INPUT="+c.input,
				"RELEASE_TAG_EVENT="+c.event,
				"REF_NAME="+c.ref,
				"GITHUB_OUTPUT="+out,
			)
			output, err := cmd.CombinedOutput()
			if c.want == "" {
				if err == nil {
					t.Fatalf("accepted a non-release tag: %s", output)
				}
				return
			}
			if err != nil {
				t.Fatalf("rejected %s: %v: %s", c.want, err, output)
			}
			b, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			if got := string(b); got != "tag="+c.want+"\nis_rc="+c.rc+"\n" {
				t.Fatalf("outputs %q", got)
			}
		})
	}
}

// Gemfury answers 409 for a version it already has, so the upload step must
// refuse anything but the resolved tag's six packages before uploading.
func TestPublishFuryUploadsOnlyResolvedVersion(t *testing.T) {
	jobs := readReleaseWorkflow(t, "publish-release.yaml")
	step, _ := releaseStepByName(t, jobs["publish-fury"], "Upload packages to Gemfury")
	if tag, _ := step.Env["RELEASE_TAG"].(string); tag != "${{ needs.resolve-tag.outputs.tag }}" {
		t.Fatalf("upload step checks against %q, not the resolved release tag", tag)
	}
	pkgs := func(version string) []string {
		var out []string
		for _, arch := range []string{"amd64", "arm64"} {
			for _, f := range []string{"deb", "rpm", "apk"} {
				out = append(out, "xiond_"+version+"_linux_"+arch+"."+f)
			}
		}
		return out
	}
	cases := []struct {
		name, tag string
		files     []string
		empty     string
		wantErr   string
	}{
		{"rc built for stable tag", "v31.0.1", pkgs("31.0.1-rc1"), "", "Missing package for v31.0.1"},
		{"extra rc package", "v31.0.1", append(pkgs("31.0.1"), "xiond_31.0.1-rc1_linux_amd64.deb"), "", "Package not built for v31.0.1"},
		{"one missing", "v31.0.1", pkgs("31.0.1")[1:], "", "Missing package for v31.0.1"},
		{"one empty", "v31.0.1", pkgs("31.0.1"), "xiond_31.0.1_linux_arm64.apk", "Missing package for v31.0.1"},
		{"stable", "v31.0.1", pkgs("31.0.1"), "", ""},
		{"rc", "v31.0.2-rc2", pkgs("31.0.2-rc2"), "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			work := t.TempDir()
			if err := os.MkdirAll(filepath.Join(work, "release"), 0o755); err != nil {
				t.Fatal(err)
			}
			for _, f := range c.files {
				contents := []byte("package fixture\n")
				if f == c.empty {
					contents = nil
				}
				if err := os.WriteFile(filepath.Join(work, "release", f), contents, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			// A stub curl records each upload and answers 201, so the test
			// never reaches Gemfury.
			bin := filepath.Join(work, "bin")
			if err := os.MkdirAll(bin, 0o755); err != nil {
				t.Fatal(err)
			}
			log := filepath.Join(work, "uploads")
			stub := "#!/usr/bin/env bash\nfor a in \"$@\"; do case \"$a\" in package=@*) echo \"${a#package=@}\" >> " + log + ";; esac; done\nprintf 'ok\\n201'\n"
			if err := os.WriteFile(filepath.Join(bin, "curl"), []byte(stub), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("bash", "-e", "-c", step.Run)
			cmd.Dir = work
			cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "RELEASE_TAG="+c.tag, "FURY_TOKEN=test")
			output, err := cmd.CombinedOutput()
			uploads, _ := os.ReadFile(log)
			if c.wantErr != "" {
				if err == nil || !strings.Contains(string(output), c.wantErr) {
					t.Fatalf("want failure %q, err=%v: %s", c.wantErr, err, output)
				}
				if len(uploads) != 0 {
					t.Fatalf("uploaded before refusing: %s", uploads)
				}
				return
			}
			if err != nil {
				t.Fatalf("rejected complete packages: %v: %s", err, output)
			}
			var want []string
			for _, f := range pkgs(strings.TrimPrefix(c.tag, "v")) {
				want = append(want, "release/"+f)
			}
			got := strings.Fields(string(uploads))
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Fatalf("uploaded %v, want %v", got, want)
			}
		})
	}
}

// A packages-only dispatch republishes to Gemfury without re-firing the
// downstream release automation; a published release still runs all of it.
// Neither touches the Homebrew tap, which Create Release already updated.
func TestPublishPackagesOnlySkipsDownstream(t *testing.T) {
	jobs := readReleaseWorkflow(t, "publish-release.yaml")
	for _, name := range []string{"trigger-types", "update-chain-registry", "upgrade-network"} {
		j, ok := jobs[name]
		if !ok {
			t.Fatalf("missing job %s", name)
		}
		if j.If != "github.repository == 'burnt-labs/xion' && !inputs.packages_only && needs.resolve-tag.outputs.historical != 'true'" {
			t.Errorf("%s runs on a packages-only dispatch or a historical release: if=%q", name, j.If)
		}
	}
	goreleaser, _ := releaseStepByName(t, jobs["publish-fury"], "Run GoReleaser (packages)")
	args, _ := goreleaser.With["args"].(string)
	if !strings.HasSuffix(args, "--skip=announce,validate,homebrew") {
		t.Fatalf("GoReleaser in publish-fury does not always skip Homebrew: %q", args)
	}
}

// A private build hands its binaries to validators through the shared
// distribution flow. The job must be pinned, fail closed outside xion_private,
// wait for the draft release, and nothing else may wait for it.
func TestReleasePublishesToValidators(t *testing.T) {
	jobs := readReleaseWorkflow(t, "create-release.yaml")
	job, ok := jobs["publish-validators"]
	if !ok {
		t.Fatal("create-release.yaml has no publish-validators job")
	}
	if !regexp.MustCompile(`^burnt-labs/github-workflows/\.github/workflows/validator-dist\.yml@[0-9a-f]{40}$`).MatchString(job.Uses) {
		t.Fatalf("publish-validators is not pinned to a full commit: %q", job.Uses)
	}
	if job.Secrets != "inherit" {
		t.Fatalf("publish-validators secrets = %v, want inherit", job.Secrets)
	}
	if job.Permissions["contents"] != "read" || len(job.Permissions) != 1 {
		t.Fatalf("publish-validators permissions = %v, want contents: read only", job.Permissions)
	}
	needs := releaseNeeds(t, job)
	for _, dep := range []string{"check-ref", "create-private-release"} {
		if !slices.Contains(needs, dep) {
			t.Errorf("publish-validators does not wait for %s", dep)
		}
	}
	for _, want := range []string{"needs.check-ref.outputs.private == 'true'", "github.repository == 'burnt-labs/xion_private'", "'-sec'"} {
		if !strings.Contains(job.If, want) {
			t.Errorf("publish-validators condition %q lacks %s", job.If, want)
		}
	}
	for name, other := range jobs {
		if slices.Contains(releaseNeeds(t, other), "publish-validators") {
			t.Errorf("%s waits for publish-validators; nothing may depend on it", name)
		}
	}

	// The policy downloads exactly the artifacts the draft release collects,
	// and only xion_private may publish.
	download, _ := releaseStepByName(t, jobs["create-private-release"], "Download binaries")
	pattern, _ := download.With["pattern"].(string)
	b, err := os.ReadFile(filepath.Join("..", ".github", "dist-policy.jsonc"))
	if err != nil {
		t.Fatal(err)
	}
	policy := string(b)
	for _, want := range []string{
		`"artifactPattern": "` + pattern + `"`,
		`"repository": "burnt-labs/xion_private"`,
		`"githubEnvironment": "validator-release"`,
		`"source": "xiond-linux-amd64"`,
		`"source": "xiond-linux-arm64"`,
	} {
		if !strings.Contains(policy, want) {
			t.Errorf("dist-policy.jsonc lacks %s", want)
		}
	}
}

// A private build (a -sec tag, or any run outside burnt-labs/xion) attaches
// binaries to a draft release and publishes nothing, but it must not skip the
// checks a public release passes. Lint, swagger, unit tests and the
// vulnerability scan run in both modes and gate the private release, and the
// private release also demands a passing Build and Test run (which includes
// e2e) on the tagged commit, run by workflow_dispatch so it tests that commit and
// not a pull request's merge commit.
func TestPrivateReleaseKeepsGates(t *testing.T) {
	jobs := readReleaseWorkflow(t, "create-release.yaml")
	gates := []string{"lint", "update-swagger", "unit-tests", "vulncheck"}
	for _, name := range gates {
		j, ok := jobs[name]
		if !ok {
			t.Fatalf("missing job %s", name)
		}
		// A private build never carries the historical-line marker.
		if j.If != "" && j.If != historicalSkip {
			t.Errorf("%s is skipped for a private build: if=%q", name, j.If)
		}
	}
	priv, ok := jobs["create-private-release"]
	if !ok {
		t.Fatal("missing create-private-release job")
	}
	deps := releaseNeeds(t, priv)
	for _, gate := range append([]string{"check-ref", "build-linux"}, gates...) {
		if !slices.Contains(deps, gate) {
			t.Errorf("the private release can be created without %s succeeding", gate)
		}
	}
	if _, i := releaseStepByName(t, priv, "Require a passing Build and Test run on this commit"); i != 0 {
		t.Errorf("the Build and Test check is step %d, want the first step", i)
	}
	// A pull-request run tests the synthetic merge commit, not the tagged
	// head, so only a manual run on the branch proves the tagged tree.
	if step, _ := releaseStepByName(t, priv, "Require a passing Build and Test run on this commit"); !strings.Contains(step.Run, "event=workflow_dispatch") || !strings.Contains(step.Run, "head_sha=${GITHUB_SHA}") {
		t.Errorf("the Build and Test check must match head_sha=${GITHUB_SHA} and event=workflow_dispatch: %q", step.Run)
	}
}

// Nothing in the private repository may publish to a registry, a package
// feed, Homebrew or a downstream repository. The workflows are identical in
// xion and xion_private, so every job that publishes carries the repository
// guard itself, or waits (without always()) for a job that does.
func TestPublishingJobsAreGuardedToXion(t *testing.T) {
	const guard = "github.repository == 'burnt-labs/xion'"
	for _, wf := range []string{"heighliner.yaml", "docker-push.yaml", "exec-goreleaser.yaml", "trigger-types.yaml", "publish-release.yaml"} {
		jobs := readReleaseWorkflow(t, wf)
		var guarded func(name string, seen map[string]bool) bool
		guarded = func(name string, seen map[string]bool) bool {
			if seen[name] {
				return false
			}
			seen[name] = true
			j := jobs[name]
			if strings.Contains(j.If, guard) {
				return true
			}
			if strings.Contains(j.If, "always()") {
				return false
			}
			for _, dep := range releaseNeeds(t, j) {
				if guarded(dep, seen) {
					return true
				}
			}
			return false
		}
		for name := range jobs {
			if !guarded(name, map[string]bool{}) {
				t.Errorf("%s: job %s can run in a repository other than burnt-labs/xion", wf, name)
			}
		}
	}
	// publish-fury is the package publisher, so it states the guard itself.
	if fury := readReleaseWorkflow(t, "publish-release.yaml")["publish-fury"]; !strings.Contains(fury.If, guard) {
		t.Errorf("publish-fury has no explicit repository guard: if=%q", fury.If)
	}
}

// The private-module credentials are read-only, but they must not sit on disk
// while branch code runs. Every job that keeps them for a container build
// removes them in an always() step, and no workflow falls back to another
// secret.
func TestPrivateModuleCredentialsAreRemoved(t *testing.T) {
	const action = "./.github/actions/private-go-modules"
	files, err := filepath.Glob(filepath.Join("..", ".github", "workflows", "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no workflows: %v", err)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "BURNT_PAT_GITHUB_ACTIONS_TOKEN") {
			t.Errorf("%s falls back to the broad automation token", filepath.Base(f))
		}
		var w struct {
			Jobs map[string]struct {
				Steps []struct {
					Uses string         `json:"uses"`
					If   string         `json:"if"`
					Run  string         `json:"run"`
					With map[string]any `json:"with"`
				} `json:"steps"`
			} `json:"jobs"`
		}
		if err := yaml.Unmarshal(raw, &w); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		for name, job := range w.Jobs {
			var uses, keep bool
			var cleanup int
			for _, step := range job.Steps {
				if step.Uses == action {
					uses = true
					if tok, _ := step.With["token"].(string); tok != "${{ secrets.PRIVATE_MODULES_TOKEN }}" {
						t.Errorf("%s/%s: private modules token is %q", filepath.Base(f), name, tok)
					}
					if k, _ := step.With["keep-credentials"].(bool); k {
						keep = true
					}
				}
				if step.If == "always()" && strings.TrimSpace(step.Run) == `rm -f "${PRIVATE_NETRC:-}"` {
					cleanup++
				}
			}
			if uses && keep && cleanup != 1 {
				t.Errorf("%s/%s keeps the private credentials but has %d cleanup steps, want 1", filepath.Base(f), name, cleanup)
			}
			if uses && !keep && cleanup != 0 {
				t.Errorf("%s/%s removes credentials it never keeps", filepath.Base(f), name)
			}
		}
	}
}

// verify-private-build.sh must reject a binary built against the right private
// module at the wrong version, not just one built without the module.
func TestVerifyPrivateBuildChecksExactVersions(t *testing.T) {
	gomod := "module example.com/x\n\ngo 1.26\n\nreplace (\n" +
		"\tgithub.com/CosmWasm/wasmd => github.com/burnt-labs/wasmd_private v0.70.6-rc.4-xion.1\n" +
		"\tgithub.com/CosmWasm/wasmvm/v3 => github.com/burnt-labs/wasmvm_priv/v3 v3.0.10-rc.4\n)\n" +
		"replace github.com/cometbft/cometbft => github.com/burnt-labs/cometbft_private v0.40.1-rc2\n"
	deps := func(wasmd string) string {
		return "build_deps:\n" +
			"- github.com/CosmWasm/wasmd@v0.70.5 => github.com/burnt-labs/wasmd_private@" + wasmd + "\n" +
			"- github.com/CosmWasm/wasmvm/v3@v3.0.10 => github.com/burnt-labs/wasmvm_priv/v3@v3.0.10-rc.4\n" +
			"- github.com/cometbft/cometbft@v0.40.0 => github.com/burnt-labs/cometbft_private@v0.40.1-rc2\n"
	}
	script, err := filepath.Abs("verify-private-build.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, wasmd string
		pass        bool
	}{
		{"exact versions", "v0.70.6-rc.4-xion.1", true},
		{"older private wasmd", "v0.70.6-rc.3-xion.1", false},
		{"version prefix only", "v0.70.6-rc.4-xion.10", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(gomod), 0o600); err != nil {
				t.Fatal(err)
			}
			bin := filepath.Join(dir, "xiond")
			if err := os.WriteFile(bin, []byte("#!/bin/sh\ncat <<'EOF'\n"+deps(c.wasmd)+"\nEOF\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("bash", script, bin)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			if (err == nil) != c.pass {
				t.Fatalf("pass=%v, err=%v: %s", c.pass, err, out)
			}
		})
	}
}

// The action must delete ~/.netrc only when this invocation wrote it: a
// download:false call never touches the host file, so a pre-existing one
// survives, while a download:true call that created it removes it again.
func TestPrivateModuleActionKeepsPreexistingHostNetrc(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", ".github", "actions", "private-go-modules", "action.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var a struct {
		Runs struct {
			Steps []releaseStep `json:"steps"`
		} `json:"runs"`
	}
	if err := yaml.Unmarshal(raw, &a); err != nil {
		t.Fatal(err)
	}
	var run string
	for _, s := range a.Runs.Steps {
		if strings.Contains(s.Run, "PRIVATE_MODULES_TOKEN") {
			run = s.Run
		}
	}
	if run == "" {
		t.Fatal("no credentials step in the action")
	}
	const existing = "machine example.com login other password keep\n"
	for _, c := range []struct {
		name, download string
		preexisting    bool
		wantHostNetrc  bool
	}{
		{"container-only call keeps an existing host netrc", "false", true, true},
		{"container-only call creates no host netrc", "false", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, home, tmp := t.TempDir(), t.TempDir(), t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n\nrequire github.com/burnt-labs/wasmd_private v1.0.0\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			hostNetrc := filepath.Join(home, ".netrc")
			if c.preexisting {
				if err := os.WriteFile(hostNetrc, []byte(existing), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("bash", "-e", "-c", run)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(),
				"HOME="+home, "RUNNER_TEMP="+tmp, "GITHUB_ENV="+filepath.Join(tmp, "env"),
				"PRIVATE_MODULES_TOKEN=tok", "DOWNLOAD_MODULES="+c.download, "KEEP_CREDENTIALS=false")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			got, err := os.ReadFile(hostNetrc)
			if c.wantHostNetrc && (err != nil || string(got) != existing) {
				t.Fatalf("host netrc = %q, %v; want it untouched", got, err)
			}
			if !c.wantHostNetrc && err == nil {
				t.Fatalf("host netrc was created: %q", got)
			}
		})
	}
}

// The e2e tests load only the amd64 image. build-test.yaml builds each
// architecture in its own docker-build.yaml call so they start once that image
// exists instead of waiting for the slower arm64 build, and every caller that
// names no architecture (create-release.yaml, which pushes and scans both)
// still builds both.
func TestE2EWaitsOnlyForTheImageItLoads(t *testing.T) {
	const dockerBuild = "./.github/workflows/docker-build.yaml"
	readRaw := func(name string) map[string]any {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("..", ".github", "workflows", name))
		if err != nil {
			t.Fatal(err)
		}
		var w map[string]any
		if err := yaml.Unmarshal(b, &w); err != nil {
			t.Fatal(err)
		}
		return w
	}
	dig := func(v any, path ...string) any {
		for _, k := range path {
			m, ok := v.(map[string]any)
			if !ok {
				return nil
			}
			v = m[k]
		}
		return v
	}

	e2e := readRaw("e2e-tests.yaml")
	if got := dig(e2e, "jobs", "e2e-tests", "strategy", "matrix", "arch"); !slices.Equal(anyStrings(got), []string{"amd64"}) {
		t.Fatalf("e2e tests load %v; build-test.yaml's split assumes amd64 only", got)
	}

	db := readRaw("docker-build.yaml")
	on := dig(db, "on")
	if on == nil {
		// YAML 1.1 reads a bare `on` key as the boolean true.
		on = dig(db, "true")
	}
	if def := dig(on, "workflow_call", "inputs", "arch", "default"); def != `["amd64","arm64"]` {
		t.Errorf("docker-build.yaml arch input defaults to %v, want both architectures", def)
	}
	if req, _ := dig(on, "workflow_call", "inputs", "arch", "required").(bool); req {
		t.Error("docker-build.yaml arch input must stay optional")
	}
	if m := dig(db, "jobs", "build-docker-images", "strategy", "matrix", "arch"); m != `${{ fromJSON(inputs.arch || '["amd64","arm64"]') }}` {
		t.Errorf("docker-build.yaml matrix arch is %v, want inputs.arch with a both-architecture fallback", m)
	}

	jobs := readReleaseWorkflow(t, "build-test.yaml")
	byArch := map[string]string{}
	for name, j := range jobs {
		if j.Uses != dockerBuild {
			continue
		}
		arch, _ := j.With["arch"].(string)
		byArch[arch] = name
		if j.Name != "Build Docker Images" || j.Secrets != "inherit" {
			t.Errorf("%s must keep the \"Build Docker Images\" check names and inherit secrets", name)
		}
	}
	amd, arm := byArch[`["amd64"]`], byArch[`["arm64"]`]
	if len(byArch) != 2 || amd == "" || arm == "" {
		t.Fatalf("build-test.yaml must build amd64 and arm64 in separate docker-build calls, got %v", byArch)
	}
	deps := releaseNeeds(t, jobs["e2e-tests"])
	if !slices.Contains(deps, amd) {
		t.Error("e2e tests can start before the amd64 image exists")
	}
	if slices.Contains(deps, arm) {
		t.Error("e2e tests wait for the arm64 image they never load")
	}
	for _, gate := range []string{"lint", "vulncheck", "update-swagger", "unit-tests"} {
		if !slices.Contains(deps, gate) {
			t.Errorf("e2e tests no longer wait for %s", gate)
		}
	}

	for name, j := range readReleaseWorkflow(t, "create-release.yaml") {
		if j.Uses == dockerBuild && j.With["arch"] != nil {
			t.Errorf("create-release.yaml %s narrows the docker build to %v; the release pushes and scans both", name, j.With["arch"])
		}
	}
}

func anyStrings(v any) []string {
	l, _ := v.([]any)
	out := make([]string, 0, len(l))
	for _, s := range l {
		str, _ := s.(string)
		out = append(out, str)
	}
	return out
}

// A historical release (the tag's tree carries the release-line marker, or a
// stable tag of a major below the latest release's) runs only Resolve Release
// Tag: no Gemfury, xion-types, xion-assets or network-upgrade dispatch. An rc
// keeps its testnet dispatches, and a failed read of the latest release fails
// the run rather than publishing.
func TestPublishHistoricalGuard(t *testing.T) {
	jobs := readReleaseWorkflow(t, "publish-release.yaml")
	step, _ := releaseStepByName(t, jobs["resolve-tag"], "Decide historical mode")
	cases := []struct {
		name, tag, rc, env, latest string
		want                       string // "" = the step must fail
	}{
		{"old major, no marker", "v4.0.2", "false", "", "v34.0.0", "true"},
		{"current major patch", "v34.0.1", "false", "", "v34.0.0", "false"},
		{"next major", "v35.0.0", "false", "", "v34.0.0", "false"},
		{"rc of a newer major", "v35.0.0-rc5", "true", "", "v34.0.0", "false"},
		{"rc of an older major", "v33.0.3-rc1", "true", "", "v34.0.0", "false"},
		{"marker on the current major", "v34.0.1", "false", "RELEASE_HISTORICAL=true\n", "v34.0.0", "true"},
		{"marker on an rc", "v34.0.1-rc1", "true", "RELEASE_HISTORICAL=true\n", "v34.0.0", "true"},
		{"latest unreadable", "v34.0.1", "false", "", "", ""},
		{"latest not a tag", "v4.0.2", "false", "", "null", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if c.env != "" {
				if err := os.MkdirAll(filepath.Join(dir, ".github"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, ".github", "release-line.env"), []byte(c.env), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			bin := filepath.Join(dir, "bin")
			if err := os.MkdirAll(bin, 0o755); err != nil {
				t.Fatal(err)
			}
			stub := "#!/usr/bin/env bash\nprintf '%s\\n' '" + c.latest + "'\n"
			if c.latest == "" {
				stub = "#!/usr/bin/env bash\necho 'HTTP 502' >&2\nexit 1\n"
			}
			if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(stub), 0o755); err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(dir, "output")
			cmd := exec.Command("bash", "-e", "-o", "pipefail", "-c", step.Run)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "GITHUB_OUTPUT="+out,
				"GITHUB_REPOSITORY=burnt-labs/xion", "TAG="+c.tag, "IS_RC="+c.rc)
			b, err := cmd.CombinedOutput()
			if c.want == "" {
				if err == nil {
					t.Fatalf("published without reading the latest release: %s", b)
				}
				return
			}
			if err != nil {
				t.Fatalf("%v: %s", err, b)
			}
			if got, _ := os.ReadFile(out); string(got) != "historical="+c.want+"\n" {
				t.Fatalf("outputs %q, want historical=%s", got, c.want)
			}
		})
	}
	for _, name := range []string{"publish-fury", "trigger-types", "update-chain-registry", "upgrade-network"} {
		if !strings.HasSuffix(jobs[name].If, " && needs.resolve-tag.outputs.historical != 'true'") {
			t.Errorf("%s runs for a historical release: if=%q", name, jobs[name].If)
		}
	}
	// verify-installers checks what publish-fury uploaded, so it must skip
	// with it.
	if !slices.Contains(releaseNeeds(t, jobs["verify-installers"]), "publish-fury") {
		t.Error("verify-installers does not wait for publish-fury")
	}
	for name, j := range jobs {
		if name != "resolve-tag" && !slices.Contains(releaseNeeds(t, j), "resolve-tag") && !slices.Contains(releaseNeeds(t, j), "publish-fury") {
			t.Errorf("%s does not depend on the resolved mode", name)
		}
	}
	checkout, _ := releaseStepByName(t, jobs["resolve-tag"], "Check out the release-line marker")
	if ref, _ := checkout.With["ref"].(string); ref != "refs/tags/${{ steps.tag.outputs.tag }}" {
		t.Errorf("the marker is read from %q, not the release tag", ref)
	}
}
