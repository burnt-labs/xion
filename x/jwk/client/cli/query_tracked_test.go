package cli_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	clitestutil "github.com/cosmos/cosmos-sdk/testutil/cli"

	"github.com/burnt-labs/xion/x/jwk/client/cli"
)

func TestTrackedQueryCommands(t *testing.T) {
	ctx := newMockCtx(t)
	empty := newEmptyCtx()

	_, err := clitestutil.ExecTestCLICmd(ctx, cli.CmdTrustedIssuers(), []string{})
	require.NoError(t, err)
	_, err = clitestutil.ExecTestCLICmd(empty, cli.CmdTrustedIssuers(), []string{})
	require.Error(t, err)
	_, err = clitestutil.ExecTestCLICmd(ctx, cli.CmdTrustedIssuers(), []string{"--page=2", "--offset=1"})
	require.Error(t, err)
	_, err = clitestutil.ExecTestCLICmd(ctx, cli.CmdTrustedIssuers(), []string{"extra"})
	require.Error(t, err)

	_, err = clitestutil.ExecTestCLICmd(ctx, cli.CmdTrackedJWKS(), []string{"burnt"})
	require.NoError(t, err)
	_, err = clitestutil.ExecTestCLICmd(empty, cli.CmdTrackedJWKS(), []string{"burnt"})
	require.Error(t, err)
	_, err = clitestutil.ExecTestCLICmd(ctx, cli.CmdTrackedJWKS(), []string{})
	require.Error(t, err)

	_, err = clitestutil.ExecTestCLICmd(ctx, cli.CmdValidatorObservations(), []string{"burnt"})
	require.NoError(t, err)
	_, err = clitestutil.ExecTestCLICmd(empty, cli.CmdValidatorObservations(), []string{"burnt"})
	require.Error(t, err)
	_, err = clitestutil.ExecTestCLICmd(ctx, cli.CmdValidatorObservations(), []string{})
	require.Error(t, err)

	q := cli.GetQueryCmd()
	for _, use := range []string{"trusted-issuers", "tracked-jwks", "validator-observations"} {
		found := false
		for _, c := range q.Commands() {
			if c.Name() == use {
				found = true
			}
		}
		require.True(t, found, use)
	}
}
