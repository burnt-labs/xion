package testlib

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/moby/moby/pkg/stdcopy"

	"github.com/cosmos/interchaintest/v11/dockerutil"
	"github.com/cosmos/interchaintest/v11/ibc"
)

// relayerContainerPrefix starts the name of every container interchaintest's
// StartRelayer creates for the Go relayer. Its one-off `rly` commands run in
// containers named after the test instead.
const relayerContainerPrefix = "/rly-"

// keyMaterial matches a log line that names a mnemonic or a private key.
var keyMaterial = regexp.MustCompile(`(?i)mnemonic|priv(ate)?[ _-]?key`)

// containerLogReader is the part of the Docker client KeepRelayerLog uses.
type containerLogReader interface {
	ContainerList(ctx context.Context, options container.ListOptions) ([]container.Summary, error)
	ContainerLogs(ctx context.Context, containerID string, options container.LogsOptions) (io.ReadCloser, error)
}

// relayerWithLog is a relayer that keeps the whole log of every run.
type relayerWithLog struct {
	ibc.Relayer

	t         dockerutil.DockerSetupTestingT
	cli       containerLogReader
	mnemonics []string
	runs      []string
}

// KeepRelayerLog returns r with its log kept, and prints that log if the test
// fails. Use the returned relayer in place of r, right after building it.
//
// interchaintest hands out a started relayer's output only as the last 50
// lines, on StopRelayer or when Docker is cleaned up. The relayer logs several
// lines a block, so with three chains those cover about 15 seconds, long after
// the packet a test was waiting for. StopRelayer also removes the container,
// so the full log has to be read before it runs.
func KeepRelayerLog(t dockerutil.DockerSetupTestingT, cli containerLogReader, r ibc.Relayer) ibc.Relayer {
	t.Helper()
	kept := &relayerWithLog{Relayer: r, t: t, cli: cli}
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		kept.keep(ctx) // a relayer the test left running
		for i, log := range kept.runs {
			t.Logf("relayer log, run %d of %d:\n%s", i+1, len(kept.runs), log)
		}
	})
	return kept
}

// RestoreKey remembers the mnemonic so that it can be left out of the log.
func (r *relayerWithLog) RestoreKey(ctx context.Context, rep ibc.RelayerExecReporter, cfg ibc.ChainConfig, keyName, mnemonic string) error {
	r.mnemonics = append(r.mnemonics, mnemonic)
	return r.Relayer.RestoreKey(ctx, rep, cfg, keyName, mnemonic)
}

// StopRelayer keeps the log of the running relayer, then stops it.
func (r *relayerWithLog) StopRelayer(ctx context.Context, rep ibc.RelayerExecReporter) error {
	r.keep(ctx)
	return r.Relayer.StopRelayer(ctx, rep)
}

// keep adds the log of the test's relayer container, if there is one, to
// runs. A log it cannot read is recorded there too, so that it is reported
// only when the test fails.
func (r *relayerWithLog) keep(ctx context.Context) {
	containers, err := r.cli.ContainerList(ctx, container.ListOptions{
		All:     true, // a relayer that exited by itself is the one to read
		Filters: filters.NewArgs(filters.Arg("label", dockerutil.CleanupLabel+"="+r.t.Name())),
	})
	if err != nil {
		r.runs = append(r.runs, fmt.Sprintf("could not list containers: %v", err))
		return
	}
	for _, c := range containers {
		if len(c.Names) == 0 || !strings.HasPrefix(c.Names[0], relayerContainerPrefix) {
			continue
		}
		log, err := r.read(ctx, c.ID)
		if err != nil {
			log += fmt.Sprintf("could not read the log of %s: %v", c.Names[0], err)
		}
		r.runs = append(r.runs, log)
	}
}

func (r *relayerWithLog) read(ctx context.Context, containerID string) (string, error) {
	rc, err := r.cli.ContainerLogs(ctx, containerID, container.LogsOptions{ShowStdout: true, ShowStderr: true})
	if err != nil {
		return "", err
	}
	defer func() { _ = rc.Close() }()

	var log bytes.Buffer
	_, err = stdcopy.StdCopy(&log, &log, rc)
	return withoutKeyMaterial(log.String(), r.mnemonics), err
}

// withoutKeyMaterial replaces every line of log that holds one of mnemonics
// or names a mnemonic or private key. `rly start --debug` writes neither
// today; this keeps a later relayer version from putting them in a CI log.
func withoutKeyMaterial(log string, mnemonics []string) string {
	lines := strings.Split(log, "\n")
	for i, line := range lines {
		secret := keyMaterial.MatchString(line)
		for _, m := range mnemonics {
			secret = secret || (m != "" && strings.Contains(line, m))
		}
		if secret {
			lines[i] = "[line left out: it may hold key material]"
		}
	}
	return strings.Join(lines, "\n")
}
