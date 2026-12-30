package testlib

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/moby/moby/pkg/stdcopy"
	"github.com/stretchr/testify/require"

	"github.com/cosmos/interchaintest/v11/dockerutil"
	"github.com/cosmos/interchaintest/v11/ibc"
)

const fakeMnemonic = "decorate corn happy degree artist trouble"

// fakeT records what a test would print and runs its cleanups on finish.
type fakeT struct {
	failed   bool
	cleanups []func()
	printed  strings.Builder
}

func (*fakeT) Helper()                      {}
func (*fakeT) Name() string                 { return "TestFake" }
func (f *fakeT) Failed() bool               { return f.failed }
func (f *fakeT) Cleanup(fn func())          { f.cleanups = append(f.cleanups, fn) }
func (f *fakeT) Logf(s string, args ...any) { fmt.Fprintf(&f.printed, s+"\n", args...) }

func (f *fakeT) finish() string {
	for i := len(f.cleanups) - 1; i >= 0; i-- {
		f.cleanups[i]()
	}
	return f.printed.String()
}

// fakeDocker holds one test's containers: its chain node and, while the
// relayer runs, the relayer's container with the log in relayerLog.
type fakeDocker struct {
	running    bool
	relayerLog string
	logsErr    error
}

func (d *fakeDocker) ContainerList(_ context.Context, o container.ListOptions) ([]container.Summary, error) {
	if !o.All || !o.Filters.ExactMatch("label", dockerutil.CleanupLabel+"=TestFake") {
		return nil, errors.New("must list all of the test's containers")
	}
	cs := []container.Summary{{ID: "node", Names: []string{"/xion-1-val-0-TestFake"}}}
	if d.running {
		cs = append(cs, container.Summary{ID: "relayer", Names: []string{"/rly-path-abcde"}})
	}
	return cs, nil
}

func (d *fakeDocker) ContainerLogs(_ context.Context, id string, o container.LogsOptions) (io.ReadCloser, error) {
	if d.logsErr != nil {
		return nil, d.logsErr
	}
	if id != "relayer" || o.Tail != "" {
		return nil, errors.New("must read the relayer's whole log")
	}
	var framed bytes.Buffer
	_, _ = stdcopy.NewStdWriter(&framed, stdcopy.Stderr).Write([]byte(d.relayerLog))
	return io.NopCloser(&framed), nil
}

// fakeRelayer removes its container on StopRelayer, as interchaintest does.
type fakeRelayer struct {
	ibc.Relayer
	docker *fakeDocker
}

func (r *fakeRelayer) RestoreKey(context.Context, ibc.RelayerExecReporter, ibc.ChainConfig, string, string) error {
	return nil
}

func (r *fakeRelayer) StartRelayer(context.Context, ibc.RelayerExecReporter, ...string) error {
	r.docker.running = true
	return nil
}

func (r *fakeRelayer) StopRelayer(context.Context, ibc.RelayerExecReporter) error {
	r.docker.running = false
	return nil
}

func TestKeepRelayerLog(t *testing.T) {
	t.Parallel()
	ctx, rep := t.Context(), ibc.NopRelayerExecReporter{}

	setup := func() (*fakeT, *fakeDocker, ibc.Relayer) {
		ft, docker := &fakeT{}, &fakeDocker{}
		return ft, docker, KeepRelayerLog(ft, docker, &fakeRelayer{docker: docker})
	}

	t.Run("a failed test prints every run, stopped or still running", func(t *testing.T) {
		t.Parallel()
		ft, docker, r := setup()

		require.NoError(t, r.StartRelayer(ctx, rep, "path"))
		docker.relayerLog = "first line\n" + strings.Repeat("Queried block\n", 200)
		require.NoError(t, r.StopRelayer(ctx, rep))
		require.NoError(t, r.StartRelayer(ctx, rep, "path"))
		docker.relayerLog = "second run\n"

		ft.failed = true
		out := ft.finish()
		require.Contains(t, out, "relayer log, run 1 of 2:\nfirst line\n")
		require.Equal(t, 200, strings.Count(out, "Queried block"))
		require.Contains(t, out, "relayer log, run 2 of 2:\nsecond run\n")
	})

	t.Run("a passing test prints nothing", func(t *testing.T) {
		t.Parallel()
		ft, docker, r := setup()

		require.NoError(t, r.StartRelayer(ctx, rep, "path"))
		docker.relayerLog = "first line\n"
		require.NoError(t, r.StopRelayer(ctx, rep))
		docker.logsErr = errors.New("docker is gone")
		require.NoError(t, r.StartRelayer(ctx, rep, "path"))
		require.NoError(t, r.StopRelayer(ctx, rep))

		require.Empty(t, ft.finish())
	})

	t.Run("a log that cannot be read does not stop the relayer from stopping", func(t *testing.T) {
		t.Parallel()
		ft, docker, r := setup()

		require.NoError(t, r.StartRelayer(ctx, rep, "path"))
		docker.logsErr = errors.New("docker is gone")
		require.NoError(t, r.StopRelayer(ctx, rep))
		require.False(t, docker.running)

		ft.failed = true
		require.Contains(t, ft.finish(), "could not read the log of /rly-path-abcde: docker is gone")
	})

	t.Run("key material is left out", func(t *testing.T) {
		t.Parallel()
		ft, docker, r := setup()

		require.NoError(t, r.RestoreKey(ctx, rep, ibc.ChainConfig{}, "key", fakeMnemonic))
		require.NoError(t, r.StartRelayer(ctx, rep, "path"))
		docker.relayerLog = "before\nrestoring " + fakeMnemonic + "\n" +
			"{\"privKey\":\"c2VjcmV0MQ==\"}\n-----BEGIN " + "PRIVATE KEY----- secret2\n{\"mnemonic\":\"secret3\"}\nafter\n"

		ft.failed = true
		out := ft.finish()
		require.NotContains(t, out, fakeMnemonic)
		require.NotContains(t, out, "c2VjcmV0MQ==")
		require.NotContains(t, out, "secret")
		require.Contains(t, out, "before\n")
		require.Contains(t, out, "after\n")
	})
}
