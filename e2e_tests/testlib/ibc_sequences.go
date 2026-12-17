package testlib

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	ibc "github.com/cosmos/ibc-go/v11/modules/core"
	ibctypes "github.com/cosmos/ibc-go/v11/modules/core/types"
	"github.com/cosmos/interchaintest/v11/chain/cosmos"

	xionapp "github.com/burnt-labs/xion/app"
)

// IBCGoModule is the ibc-go module path xion builds against.
const IBCGoModule = "github.com/cosmos/ibc-go/v11"

// effectiveDep reduces a build dependency written as "path@version" or
// "path@version => replacement@version" to the module actually compiled in.
func effectiveDep(dep string) string {
	if _, replacement, ok := strings.Cut(dep, " => "); ok {
		return strings.TrimSpace(replacement)
	}
	return strings.TrimSpace(dep)
}

// BinaryModuleVersion returns the module the node's xiond binary was compiled
// with for modulePath, as "path@version" after any replace directive.
func BinaryModuleVersion(ctx context.Context, node *cosmos.ChainNode, modulePath string) (string, error) {
	stdout, stderr, err := node.ExecBin(ctx, "version", "--long", "--output", "json")
	if err != nil {
		return "", fmt.Errorf("xiond version --long: %w (stderr: %s)", err, string(stderr))
	}
	var info struct {
		BuildDeps []string `json:"build_deps"`
	}
	if err := json.Unmarshal(stdout, &info); err != nil {
		return "", fmt.Errorf("decode xiond version: %w (stdout: %s)", err, string(stdout))
	}
	for _, dep := range info.BuildDeps {
		if strings.HasPrefix(dep, modulePath+"@") {
			return effectiveDep(dep), nil
		}
	}
	return "", fmt.Errorf("xiond build deps do not list %s", modulePath)
}

// HarnessModuleVersion returns the module this test binary was compiled with
// for modulePath, as "path@version" after any replace directive. Test
// binaries carry no dependency list in their build info, so it asks the go
// command about the module the test runs in (e2e_tests).
func HarnessModuleVersion(modulePath string) (string, error) {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range info.Deps {
			if dep.Path != modulePath {
				continue
			}
			if dep.Replace != nil {
				return dep.Replace.Path + "@" + dep.Replace.Version, nil
			}
			return dep.Path + "@" + dep.Version, nil
		}
	}

	cmd := exec.Command("go", "list", "-mod=readonly", "-m", "-f",
		"{{if .Replace}}{{.Replace.Path}}@{{.Replace.Version}}{{else}}{{.Path}}@{{.Version}}{{end}}", modulePath)
	out, err := cmd.Output()
	if err != nil {
		var stderr []byte
		if exitErr, ok := err.(*exec.ExitError); ok {
			stderr = exitErr.Stderr
		}
		return "", fmt.Errorf("go list -m %s: %w (stderr: %s)", modulePath, err, string(stderr))
	}
	version := strings.TrimSpace(string(out))
	if !strings.Contains(version, "@") || strings.HasSuffix(version, "@") {
		return "", fmt.Errorf("go list -m %s: unexpected output %q", modulePath, version)
	}
	return version, nil
}

// RequireHarnessMatchesBinary fails unless this test binary and the node's
// xiond were compiled with the same version of modulePath. In-process checks
// (such as RequireSendSequencesSurviveImport) only say something about the
// binary when both run the same module code.
func RequireHarnessMatchesBinary(t *testing.T, ctx context.Context, node *cosmos.ChainNode, modulePath string) {
	t.Helper()
	binary, err := BinaryModuleVersion(ctx, node, modulePath)
	require.NoError(t, err)
	harness, err := HarnessModuleVersion(modulePath)
	require.NoError(t, err)
	t.Logf("%s: xiond compiled with %s, e2e harness with %s", modulePath, binary, harness)
	require.Equal(t, binary, harness,
		"xiond and the e2e harness compile different %s; align e2e_tests/go.mod with go.mod", modulePath)
}

// ChannelEnd identifies one end of an IBC channel on a chain.
type ChannelEnd struct {
	PortID    string
	ChannelID string
}

func (c ChannelEnd) String() string { return c.PortID + "/" + c.ChannelID }

// parseUint64Field reads a uint64 that a proto JSON encoder may write either
// as a string ("3") or as a number (3).
func parseUint64Field(raw json.RawMessage) (uint64, error) {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return strconv.ParseUint(s, 10, 64)
	}
	var n uint64
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0, fmt.Errorf("not a uint64: %s", string(raw))
	}
	return n, nil
}

// QueryNextSequenceSend returns a channel's next send sequence as the node's
// own binary reads it from the store.
func QueryNextSequenceSend(ctx context.Context, node *cosmos.ChainNode, ch ChannelEnd) (uint64, error) {
	stdout, stderr, err := node.ExecQuery(ctx, "ibc", "channel", "next-sequence-send", ch.PortID, ch.ChannelID)
	if err != nil {
		return 0, fmt.Errorf("query next-sequence-send %s: %w (stderr: %s)", ch, err, string(stderr))
	}
	var res struct {
		NextSequenceSend json.RawMessage `json:"next_sequence_send"`
	}
	if err := json.Unmarshal(stdout, &res); err != nil {
		return 0, fmt.Errorf("decode next-sequence-send %s: %w (stdout: %s)", ch, err, string(stdout))
	}
	if len(res.NextSequenceSend) == 0 {
		return 0, fmt.Errorf("next-sequence-send %s: empty response: %s", ch, string(stdout))
	}
	return parseUint64Field(res.NextSequenceSend)
}

// QueryChannels lists every channel end on the node's chain.
func QueryChannels(ctx context.Context, node *cosmos.ChainNode) ([]ChannelEnd, error) {
	stdout, stderr, err := node.ExecQuery(ctx, "ibc", "channel", "channels", "--limit", "1000")
	if err != nil {
		return nil, fmt.Errorf("query channels: %w (stderr: %s)", err, string(stderr))
	}
	var res struct {
		Channels []struct {
			PortID    string `json:"port_id"`
			ChannelID string `json:"channel_id"`
		} `json:"channels"`
	}
	if err := json.Unmarshal(stdout, &res); err != nil {
		return nil, fmt.Errorf("decode channels: %w (stdout: %s)", err, string(stdout))
	}
	ends := make([]ChannelEnd, 0, len(res.Channels))
	for _, c := range res.Channels {
		ends = append(ends, ChannelEnd{PortID: c.PortID, ChannelID: c.ChannelID})
	}
	sort.Slice(ends, func(i, j int) bool { return ends[i].String() < ends[j].String() })
	return ends, nil
}

// SnapshotNextSequenceSends reads the next send sequence of every channel on
// the chain. Every channel has one from the moment its handshake starts, so a
// missing value fails the test.
func SnapshotNextSequenceSends(t *testing.T, ctx context.Context, node *cosmos.ChainNode) map[ChannelEnd]uint64 {
	t.Helper()
	channels, err := QueryChannels(ctx, node)
	require.NoError(t, err)
	require.NotEmpty(t, channels, "chain has no IBC channels")

	seqs := make(map[ChannelEnd]uint64, len(channels))
	for _, ch := range channels {
		seq, err := QueryNextSequenceSend(ctx, node, ch)
		require.NoError(t, err, "next send sequence of %s is unreadable", ch)
		seqs[ch] = seq
		t.Logf("next_sequence_send %s = %d", ch, seq)
	}
	return seqs
}

// RequireNextSequenceSends checks that every channel in want still reads the
// same next send sequence.
func RequireNextSequenceSends(t *testing.T, ctx context.Context, node *cosmos.ChainNode, want map[ChannelEnd]uint64) {
	t.Helper()
	for ch, seq := range want {
		got, err := QueryNextSequenceSend(ctx, node, ch)
		require.NoError(t, err, "next send sequence of %s is unreadable", ch)
		require.Equal(t, seq, got, "next send sequence of %s changed", ch)
	}
}

// ExportedSendSequences returns app_state.ibc.channel_genesis.send_sequences
// from an exported genesis document.
func ExportedSendSequences(exportedGenesis []byte) (map[ChannelEnd]uint64, error) {
	var doc struct {
		AppState struct {
			IBC struct {
				ChannelGenesis struct {
					SendSequences []struct {
						PortID    string          `json:"port_id"`
						ChannelID string          `json:"channel_id"`
						Sequence  json.RawMessage `json:"sequence"`
					} `json:"send_sequences"`
				} `json:"channel_genesis"`
			} `json:"ibc"`
		} `json:"app_state"`
	}
	if err := json.Unmarshal(exportedGenesis, &doc); err != nil {
		return nil, fmt.Errorf("decode exported genesis: %w", err)
	}
	seqs := make(map[ChannelEnd]uint64)
	for _, s := range doc.AppState.IBC.ChannelGenesis.SendSequences {
		seq, err := parseUint64Field(s.Sequence)
		if err != nil {
			return nil, fmt.Errorf("send_sequences %s/%s: %w", s.PortID, s.ChannelID, err)
		}
		seqs[ChannelEnd{PortID: s.PortID, ChannelID: s.ChannelID}] = seq
	}
	return seqs, nil
}

// RequireExportedSendSequences checks that an exported genesis lists exactly
// the expected next send sequence for every channel in want.
func RequireExportedSendSequences(t *testing.T, exportedGenesis []byte, want map[ChannelEnd]uint64) {
	t.Helper()
	got, err := ExportedSendSequences(exportedGenesis)
	require.NoError(t, err)
	require.Len(t, got, len(want), "exported send_sequences: got %v, want %v", got, want)
	for ch, seq := range want {
		gotSeq, ok := got[ch]
		require.True(t, ok, "exported genesis has no send_sequences entry for %s (got %v)", ch, got)
		require.Equal(t, seq, gotSeq, "exported send_sequences for %s", ch)
	}
}

// RequireSendSequencesSurviveImport loads the IBC section of an exported
// genesis into a fresh in-process xion app (the code under test, not the
// image) through ibc-go's own genesis import, and checks that every channel in
// want reads back the same next send sequence through the keeper and through
// ibc-go's genesis export.
//
// Only the IBC section is imported: a full InitChain would also need the
// node's validator and consensus address prefixes, which testlib leaves at the
// SDK defaults because tests in one package share the global SDK config.
func RequireSendSequencesSurviveImport(t *testing.T, exportedGenesis []byte, want map[ChannelEnd]uint64) {
	t.Helper()

	var doc struct {
		AppState struct {
			IBC json.RawMessage `json:"ibc"`
		} `json:"app_state"`
	}
	require.NoError(t, json.Unmarshal(exportedGenesis, &doc), "decode exported genesis")
	require.NotEmpty(t, doc.AppState.IBC, "exported genesis has no ibc section")

	imported := xionapp.Setup(t)
	var gs ibctypes.GenesisState
	require.NoError(t, imported.AppCodec().UnmarshalJSON(doc.AppState.IBC, &gs), "decode exported ibc genesis")
	require.NoError(t, gs.Validate(), "exported ibc genesis does not validate")

	ctx := imported.NewContext(false)
	require.NotPanics(t, func() { ibc.InitGenesis(ctx, *imported.IBCKeeper, &gs) }, "import exported ibc genesis")

	channelKeeper := imported.IBCKeeper.ChannelKeeper
	for ch, seq := range want {
		got, ok := channelKeeper.GetNextSequenceSend(ctx, ch.PortID, ch.ChannelID)
		require.True(t, ok, "imported state has no next send sequence for %s", ch)
		require.Equal(t, seq, got, "imported next send sequence for %s", ch)
	}

	var reexported *ibctypes.GenesisState
	require.NotPanics(t, func() { reexported = ibc.ExportGenesis(ctx, *imported.IBCKeeper) }, "export imported ibc genesis")
	got := make(map[ChannelEnd]uint64)
	for _, ps := range reexported.ChannelGenesis.SendSequences {
		got[ChannelEnd{PortID: ps.PortId, ChannelID: ps.ChannelId}] = ps.Sequence
	}
	require.Equal(t, want, got, "send sequences exported again after import")
}
