package e2e_aa

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	ibctest "github.com/cosmos/interchaintest/v11"
	"github.com/cosmos/interchaintest/v11/testutil"

	"cosmossdk.io/math"

	"github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/e2e_tests/testlib"
)

// promSample is one sample line of a Prometheus text exposition.
type promSample struct {
	name   string
	labels map[string]string
	value  float64
}

var (
	promLine  = regexp.MustCompile(`^([a-zA-Z_:][a-zA-Z0-9_:]*)(\{(.*)\})?\s+(\S+)`)
	promLabel = regexp.MustCompile(`([a-zA-Z_][a-zA-Z0-9_]*)="((?:[^"\\]|\\.)*)"`)
)

func parsePrometheus(t *testing.T, body io.Reader) []promSample {
	t.Helper()
	var out []promSample
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 1<<20), 1<<20)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		m := promLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		value, err := strconv.ParseFloat(m[4], 64)
		require.NoError(t, err, line)
		labels := map[string]string{}
		for _, l := range promLabel.FindAllStringSubmatch(m[3], -1) {
			labels[l[1]] = l[2]
		}
		out = append(out, promSample{name: m[1], labels: labels, value: value})
	}
	require.NoError(t, scanner.Err())
	return out
}

func scrapeMetrics(t *testing.T, ctx context.Context, apiAddress string) []promSample {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiAddress+"/metrics?format=prometheus", nil)
	require.NoError(t, err)
	res, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	require.Equal(t, http.StatusOK, res.StatusCode)
	return parsePrometheus(t, res.Body)
}

// TestShadowVerifyMetrics runs a node with telemetry on and the default shadow
// mode, sends smart-account txs signed by a Secp256K1 authenticator, and
// reads the native comparison from the node's /metrics endpoint: every tx
// agrees with the account contract and nothing disagrees.
func TestShadowVerifyMetrics(t *testing.T) {
	ctx := t.Context()
	if testing.Short() {
		t.Skip("skipping in short mode")
	}
	t.Parallel()

	spec := testlib.XionLocalChainSpec(t, 1, 0)
	spec.ConfigFileOverrides = map[string]any{
		"config/app.toml": testutil.Toml{
			"telemetry": testutil.Toml{
				"enabled":                   true,
				"service-name":              "",
				"prometheus-retention-time": 3600,
			},
		},
	}
	xion := testlib.BuildXionChainWithSpec(t, spec)
	node := xion.GetNode()

	config := types.GetConfig()
	config.SetBech32PrefixForAccount("xion", "xionpub")

	fundAmount := math.NewInt(10_000_000)
	user, err := ibctest.GetAndFundTestUserWithMnemonic(ctx, "default", testlib.DeployerMnemonic, fundAmount, xion)
	require.NoError(t, err)
	require.NoError(t, testutil.WaitForBlocks(ctx, 2, xion))

	recipientKeyName := "shadow-recipient"
	require.NoError(t, xion.CreateKey(ctx, recipientKeyName))
	recipientBytes, err := xion.GetAddress(ctx, recipientKeyName)
	require.NoError(t, err)
	recipient, err := types.Bech32ifyAddressBytes(xion.Config().Bech32Prefix, recipientBytes)
	require.NoError(t, err)

	codeID, err := xion.StoreContract(ctx, user.FormattedAddress(),
		testlib.IntegrationTestPath("testdata", "contracts", "account_updatable-aarch64.wasm"))
	require.NoError(t, err)

	registerTx, err := testlib.ExecTx(t, ctx, node, user.KeyName(),
		"xion", "register", codeID, user.KeyName(),
		"--funds", fmt.Sprintf("%d%s", 1_000_000, xion.Config().Denom),
		"--salt", "shadow",
		"--authenticator", "Secp256K1",
		"--chain-id", xion.Config().ChainID,
	)
	require.NoError(t, err)
	txDetails, err := testlib.ExecQuery(t, ctx, node, "tx", registerTx)
	require.NoError(t, err)
	account := testlib.GetAAContractAddress(t, txDetails)

	sendFile, err := os.CreateTemp("", "*-shadow-msg-send.json")
	require.NoError(t, err)
	defer os.Remove(sendFile.Name())
	_, err = sendFile.Write(testlib.RawJSONMsgSend(t, account, recipient, xion.Config().Denom))
	require.NoError(t, err)
	require.NoError(t, testlib.UploadFileToContainer(t, ctx, node, sendFile))
	sendPath := path.Join(node.HomeDir(), path.Base(sendFile.Name()))

	const sends = 3
	for range sends {
		_, err = testlib.ExecTx(t, ctx, node, user.KeyName(),
			"xion", "sign", user.KeyName(), account, sendPath,
			"--chain-id", xion.Config().ChainID,
		)
		require.NoError(t, err)
	}
	balance, err := xion.GetBalance(ctx, recipient, xion.Config().Denom)
	require.NoError(t, err)
	require.Equal(t, math.NewInt(sends*100_000), balance)

	var agree float64
	deadline := time.Now().Add(time.Minute)
	for {
		agree = 0
		samples := scrapeMetrics(t, ctx, xion.GetHostAPIAddress())
		for _, s := range samples {
			switch s.name {
			case "abstractaccount_shadow_verify_total":
				t.Logf("%s%v %v", s.name, s.labels, s.value)
				require.False(t, strings.HasPrefix(s.labels["class"], "disagree_") && s.value > 0,
					"native verification disagreed with the contract: %v", s.labels)
				require.NotEqual(t, "observer_error", s.labels["reason"])
				if s.labels["class"] == "agree_accept" && s.labels["kind"] == "Secp256K1" {
					require.Equal(t, "mainnet-55", s.labels["code"])
					agree += s.value
				}
			case "abstractaccount_shadow_observer_error_total", "abstractaccount_index_drift_total":
				require.Zero(t, s.value, "%s%v", s.name, s.labels)
			}
		}
		if agree >= sends || time.Now().After(deadline) {
			break
		}
		time.Sleep(2 * time.Second)
	}
	require.GreaterOrEqual(t, agree, float64(sends), "every smart-account tx is compared in CheckTx")
}
