package e2e_jwk

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"math/big"
	"path"
	"strconv"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v2/jwk"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zaptest"

	"cosmossdk.io/math"

	sdk "github.com/cosmos/cosmos-sdk/types"

	ibctest "github.com/cosmos/interchaintest/v11"
	"github.com/cosmos/interchaintest/v11/chain/cosmos"
	"github.com/cosmos/interchaintest/v11/ibc"
	"github.com/cosmos/interchaintest/v11/testutil"

	"github.com/burnt-labs/xion/e2e_tests/testlib"
	"github.com/burnt-labs/xion/e2e_tests/testlib/jwksserver"
	jwktypes "github.com/burnt-labs/xion/x/jwk/types"
)

// These tests run four validators against a JWKS server on the chain's
// network and change what it serves, per validator where needed.

const (
	trackingIssuerID = "test"
	trackingAudience = "aud-e2e"
	trackingSub      = "tracking-user"
	// trackingGraceSeconds is the genesis jwks_key_grace_period_seconds.
	trackingGraceSeconds = 60
	// trackingWindow is the number of blocks the tests allow for an agreed
	// change to commit, and watch for an unagreed one not to.
	trackingWindow = 30
	// failureWindow is the number of blocks each server failure mode runs.
	failureWindow = 20
	// trackingStableFetches is the fetcher's stable-fetches: identical
	// consecutive fetches before a validator observes a new set.
	trackingStableFetches = 2
	// trackingDefaultMaxKeys is the default max_keys_per_issuer.
	trackingDefaultMaxKeys = 4
)

// injectionPrefix starts the proposer's JWKS injection (x/jwk/abci).
var injectionPrefix = []byte{0x00, 'x', 'j', 'w', 'k', 0x01}

// trackingKey is an RS256 signing key the test JWKS server can publish.
type trackingKey struct {
	kid string
	sk  *rsa.PrivateKey
}

func newTrackingKey(t *testing.T, kid string) trackingKey {
	t.Helper()
	sk, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	return trackingKey{kid: kid, sk: sk}
}

// publicJWK is the key as a JWKS member.
func (k trackingKey) publicJWK() map[string]interface{} {
	return map[string]interface{}{
		"kty": "RSA",
		"alg": "RS256",
		"use": "sig",
		"kid": k.kid,
		"n":   base64.RawURLEncoding.EncodeToString(k.sk.N.Bytes()),
		"e":   "AQAB",
	}
}

// audienceKey is the key as an audience's stored key.
func (k trackingKey) audienceKey(t *testing.T) string {
	t.Helper()
	bz, err := json.Marshal(map[string]interface{}{
		"kty": "RSA",
		"alg": "RS256",
		"kid": k.kid,
		"n":   base64.RawURLEncoding.EncodeToString(k.sk.N.Bytes()),
		"e":   "AQAB",
	})
	require.NoError(t, err)
	return string(bz)
}

// signer signs JWTs with RS256 and a kid header, as the re-signer will.
func (k trackingKey) signer() jwtSigner {
	return func(t *testing.T, claims map[string]interface{}) string {
		t.Helper()
		header := map[string]interface{}{"alg": "RS256", "typ": "JWT", "kid": k.kid}
		signingInput := b64URLJSON(t, header) + "." + b64URLJSON(t, claims)
		digest := sha256.Sum256([]byte(signingInput))
		sig, err := rsa.SignPKCS1v15(rand.Reader, k.sk, crypto.SHA256, digest[:])
		require.NoError(t, err)
		return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
	}
}

// jwksBody is a JWKS document holding members.
func jwksBody(t *testing.T, members ...map[string]interface{}) string {
	t.Helper()
	bz, err := json.Marshal(map[string]interface{}{"keys": members})
	require.NoError(t, err)
	return string(bz)
}

// servedSet is a good key set: its body and the hash the chain should agree
// on for it.
type servedSet struct {
	body string
	hash string // base64, as the CLI prints bytes
}

func newServedSet(t *testing.T, keys ...trackingKey) servedSet {
	t.Helper()
	members := make([]map[string]interface{}, 0, len(keys))
	for _, k := range keys {
		members = append(members, k.publicJWK())
	}
	body := jwksBody(t, members...)
	set, err := jwktypes.ParseTrackedJWKS([]byte(body), trackingDefaultMaxKeys)
	require.NoError(t, err)
	return servedSet{body: body, hash: base64.StdEncoding.EncodeToString(set.Hash[:])}
}

func (s servedSet) ok() jwksserver.Behaviour {
	return jwksserver.Behaviour{Mode: jwksserver.ModeOK, Body: s.body}
}

// trackingChain is a four-validator chain with a JWKS server on its network.
type trackingChain struct {
	ctx     context.Context
	xion    *cosmos.CosmosChain
	server  *testlib.JWKSServer
	cli     *client.Client
	network string
	user    ibc.Wallet
	props   *testlib.ProposalTracker
}

func newTrackingChain(t *testing.T) *trackingChain {
	t.Helper()
	ctx := t.Context()

	cli, network := testlib.DockerSetup(t)
	server := testlib.StartJWKSServer(t, ctx, cli, network)

	spec := testlib.XionLocalChainSpec(t, 4, 0)
	spec.ModifyGenesis = cosmos.ModifyGenesis(append(append([]cosmos.GenesisKV{}, testlib.CurrentGenesisKVMods...),
		cosmos.NewGenesisKV("app_state.jwk.params.jwks_key_grace_period_seconds", strconv.Itoa(trackingGraceSeconds)),
		cosmos.NewGenesisKV("app_state.jwk.params.observation_record_interval", "10"),
	))
	appToml, ok := spec.ConfigFileOverrides["config/app.toml"].(testutil.Toml)
	require.True(t, ok)
	appToml["jwk-fetcher"] = testutil.Toml{
		"enabled":                true,
		"interval":               "2s",
		"timeout":                "2s",
		"stable-fetches":         trackingStableFetches,
		"max-observation-age":    "20s",
		"allow-private-networks": true,
	}
	// The home directory is only known once interchaintest has named the
	// chain, so the CA file and its path are set per node before genesis.
	spec.PreGenesis = func(c ibc.Chain) error {
		for _, n := range c.(*cosmos.CosmosChain).Nodes() {
			if err := n.WriteFile(ctx, server.CAPEM(), testlib.JWKSServerCAFile); err != nil {
				return fmt.Errorf("writing the JWKS CA to %s: %w", n.Name(), err)
			}
			if err := testutil.ModifyTomlConfigFile(ctx, zaptest.NewLogger(t), n.DockerClient, n.TestName, n.VolumeName,
				"config/app.toml", testutil.Toml{"jwk-fetcher": testutil.Toml{
					"extra-ca-file": path.Join(n.HomeDir(), testlib.JWKSServerCAFile),
				}}); err != nil {
				return fmt.Errorf("setting the JWKS CA path on %s: %w", n.Name(), err)
			}
		}
		return nil
	}

	xion := testlib.BuildXionChainOnNetwork(t, spec, cli, network)

	// Every suite runs with vote extensions on from height 2.
	consensus, err := testlib.ExecQuery(t, ctx, xion.GetNode(), "consensus", "params")
	require.NoError(t, err)
	require.Equal(t, int64(2), testlib.VoteExtensionsEnableHeight(t, consensus))

	users := ibctest.GetAndFundTestUsers(t, ctx, "default", math.NewInt(10_000_000_000), xion)
	require.NoError(t, testutil.WaitForBlocks(ctx, 2, xion))

	return &trackingChain{
		ctx: ctx, xion: xion, server: server, cli: cli, network: network,
		user: users[0], props: testlib.NewProposalTracker(1),
	}
}

func (c *trackingChain) node() *cosmos.ChainNode { return c.xion.GetNode() }

func (c *trackingChain) height(t *testing.T) int64 {
	t.Helper()
	h, err := c.xion.Height(c.ctx)
	require.NoError(t, err)
	return h
}

func (c *trackingChain) waitBlocks(t *testing.T, n int) {
	t.Helper()
	require.NoError(t, testutil.WaitForBlocks(c.ctx, n, c.xion))
}

// passProposal runs msgs through governance.
func (c *trackingChain) passProposal(t *testing.T, title string, msgs ...cosmos.ProtoMessage) {
	t.Helper()
	for _, m := range msgs {
		if v, ok := m.(sdk.HasValidateBasic); ok {
			require.NoError(t, v.ValidateBasic())
		}
	}
	require.NoError(t, testlib.SubmitAndPassProposal(t, c.ctx, c.xion, c.user, msgs, title, title, title, c.props.NextID()))
}

// addIssuer adds the test issuer through governance.
func (c *trackingChain) addIssuer(t *testing.T) {
	t.Helper()
	c.passProposal(t, "Trust the test JWKS issuer", &jwktypes.MsgSetTrustedIssuer{
		Authority: testlib.Authority,
		Id:        trackingIssuerID,
		JwksUri:   c.server.URL(),
	})
	issuers, err := testlib.ExecQuery(t, c.ctx, c.node(), "jwk", "trusted-issuers")
	require.NoError(t, err)
	t.Logf("trusted issuers: %v", issuers)
}

// trackedState is the issuer's committed key set as the chain reports it.
type trackedState struct {
	pinned        bool
	hash          string
	kids          []string
	retiring      map[string]time.Time
	updatedHeight int64
}

func (c *trackingChain) tracked(t *testing.T) trackedState {
	t.Helper()
	res, err := testlib.ExecQuery(t, c.ctx, c.node(), "jwk", "tracked-jwks", trackingIssuerID)
	require.NoError(t, err)
	issuer, _ := res["issuer"].(map[string]interface{})
	tracked, _ := res["tracked"].(map[string]interface{})
	st := trackedState{retiring: map[string]time.Time{}}
	st.pinned, _ = issuer["pinned"].(bool)
	st.hash, _ = tracked["set_hash"].(string)
	if raw, ok := tracked["updated_height"]; ok && raw != nil {
		st.updatedHeight, _ = strconv.ParseInt(fmt.Sprint(raw), 10, 64)
	}
	keys, _ := tracked["keys"].([]interface{})
	for _, k := range keys {
		st.kids = append(st.kids, k.(map[string]interface{})["kid"].(string))
	}
	retiring, _ := tracked["retiring"].([]interface{})
	for _, r := range retiring {
		rk := r.(map[string]interface{})
		until, err := time.Parse(time.RFC3339Nano, rk["until"].(string))
		require.NoError(t, err)
		st.retiring[rk["kid"].(string)] = until
	}
	return st
}

// waitForSet waits up to maxBlocks for the committed set to have hash, and
// returns the number of blocks it took.
func (c *trackingChain) waitForSet(t *testing.T, want servedSet, maxBlocks int) int {
	t.Helper()
	for waited := 0; ; waited++ {
		st := c.tracked(t)
		if st.hash == want.hash {
			t.Logf("committed set %s (kids %v) after %d blocks, updated at height %d", st.hash, st.kids, waited, st.updatedHeight)
			return waited
		}
		require.Less(t, waited, maxBlocks, "set %s not committed within %d blocks; committed is %s (kids %v)", want.hash, maxBlocks, st.hash, st.kids)
		c.waitBlocks(t, 1)
	}
}

// requireSetFor checks that the committed set stays want for n blocks.
func (c *trackingChain) requireSetFor(t *testing.T, want servedSet, n int) {
	t.Helper()
	c.requireSetUntil(t, want, n, time.Time{})
}

// requireSetUntil checks that the committed set stays want for at least n
// blocks and until deadline has passed, and returns the blocks it watched.
func (c *trackingChain) requireSetUntil(t *testing.T, want servedSet, n int, deadline time.Time) int {
	t.Helper()
	blocks := 0
	for blocks < n || time.Now().Before(deadline) {
		blocks++
		c.waitBlocks(t, 1)
		st := c.tracked(t)
		require.Equal(t, want.hash, st.hash, "committed set changed %d blocks in (kids %v)", blocks, st.kids)
	}
	return blocks
}

// blockTime returns a block's header time; height 0 is the latest block.
func (c *trackingChain) blockTime(t *testing.T, height int64) time.Time {
	t.Helper()
	var h *int64
	if height > 0 {
		h = &height
	}
	res, err := c.node().Client.Block(c.ctx, h)
	require.NoError(t, err)
	return res.Block.Header.Time
}

// meanInterval is the mean block interval between two heights, from header
// times.
func (c *trackingChain) meanInterval(t *testing.T, from, to int64) time.Duration {
	t.Helper()
	require.Greater(t, to, from)
	return c.blockTime(t, to).Sub(c.blockTime(t, from)) / time.Duration(to-from)
}

// requireOnlyInjections checks that no block in [from, to] carries a
// transaction other than the proposer's JWKS injection.
func (c *trackingChain) requireOnlyInjections(t *testing.T, from, to int64) {
	t.Helper()
	for h := from; h <= to; h++ {
		height := h
		res, err := c.node().Client.Block(c.ctx, &height)
		require.NoError(t, err)
		for i, tx := range res.Block.Txs {
			require.True(t, i == 0 && bytes.HasPrefix(tx, injectionPrefix),
				"block %d carries a transaction (index %d) that is not a JWKS injection", h, i)
		}
	}
}

// observations returns the latest recorded snapshot: the number of
// validators per observed hash ("" for abstaining) and the recorded height.
func (c *trackingChain) observations(t *testing.T) (map[string]int, int64) {
	t.Helper()
	res, err := testlib.ExecQuery(t, c.ctx, c.node(), "jwk", "validator-observations", trackingIssuerID)
	require.NoError(t, err)
	byHash := map[string]int{}
	obs, _ := res["observations"].([]interface{})
	for _, o := range obs {
		hash, _ := o.(map[string]interface{})["set_hash"].(string)
		byHash[hash]++
	}
	recorded, _ := strconv.ParseInt(fmt.Sprint(res["recorded_height"]), 10, 64)
	return byHash, recorded
}

// waitForSplitObservations waits up to maxBlocks for a recorded snapshot
// equal to want (validators per hash), checking every block that the
// committed set stays set. A snapshot can miss a vote that reached the
// proposer late, so one matching snapshot is enough.
func (c *trackingChain) waitForSplitObservations(t *testing.T, set servedSet, want map[string]int, maxBlocks int) {
	t.Helper()
	for waited := 0; ; waited++ {
		byHash, recorded := c.observations(t)
		if maps.Equal(byHash, want) {
			t.Logf("observations at height %d: %v", recorded, byHash)
			return
		}
		require.Less(t, waited, maxBlocks, "no snapshot showed %v within %d blocks; last at height %d: %v", want, maxBlocks, recorded, byHash)
		c.waitBlocks(t, 1)
		require.Equal(t, set.hash, c.tracked(t).hash, "committed set changed while validators disagreed")
	}
}

// sendAsUser signs msg with the user's key outside the CLI's message
// commands and broadcasts it; it returns the committed result.
func (c *trackingChain) sendAsUser(t *testing.T, user ibc.Wallet, msg sdk.Msg) (uint32, string) {
	t.Helper()
	txCfg := c.xion.Config().EncodingConfig.TxConfig
	b := txCfg.NewTxBuilder()
	require.NoError(t, b.SetMsgs(msg))
	b.SetGasLimit(400_000)
	unsigned, err := txCfg.TxJSONEncoder()(b.GetTx())
	require.NoError(t, err)
	require.NoError(t, c.node().WriteFile(c.ctx, unsigned, "unsigned-tx.json"))

	signCmd := c.node().NodeCommand("tx", "sign", path.Join(c.node().HomeDir(), "unsigned-tx.json"),
		"--from", user.KeyName(), "--keyring-backend", "test", "--chain-id", c.xion.Config().ChainID)
	signed, _, err := c.node().Exec(c.ctx, signCmd, nil)
	require.NoError(t, err)

	txHash, err := testlib.ExecBroadcastWithFlags(t, c.ctx, c.node(), signed, "--output", "json")
	require.NoError(t, err, "broadcast (CheckTx)")
	res, err := testlib.ExecQuery(t, c.ctx, c.node(), "tx", txHash)
	require.NoError(t, err)
	code, _ := res["code"].(float64)
	rawLog, _ := res["raw_log"].(string)
	return uint32(code), rawLog
}

// decodeJWT runs a token through the chain's JWT verification for the test
// audience.
func (c *trackingChain) decodeJWT(t *testing.T, signer jwtSigner) error {
	t.Helper()
	token := signer(t, jwtClaims(trackingAudience, trackingSub, "decode-check"))
	_, err := testlib.ExecQuery(t, c.ctx, c.node(), "jwk", "decode-jwt", trackingAudience, trackingSub, token)
	return err
}

// TestJWKSTrackingRotation adds an issuer by governance, binds an audience to
// it and rotates the served keys: the chain follows with no transaction, the
// old key verifies through the grace period and not after, and pinning stops
// tracking.
func TestJWKSTrackingRotation(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}
	t.Parallel()

	k1 := newTrackingKey(t, "k1")
	k2 := newTrackingKey(t, "k2")
	k3 := newTrackingKey(t, "k3")
	setK1, setK2, setK3 := newServedSet(t, k1), newServedSet(t, k2), newServedSet(t, k3)

	c := newTrackingChain(t)
	ctx, xion, node := c.ctx, c.xion, c.node()
	c.server.SetDefault(setK1.ok())

	// Only the module authority adds an issuer.
	code, rawLog := c.sendAsUser(t, c.user, &jwktypes.MsgSetTrustedIssuer{
		Authority: c.user.FormattedAddress(),
		Id:        trackingIssuerID,
		JwksUri:   c.server.URL(),
	})
	require.NotZero(t, code, "a plain account must not add a trusted issuer")
	require.Contains(t, rawLog, "invalid authority")
	t.Logf("plain-account set-issuer rejected: %s", rawLog)

	c.addIssuer(t)
	blocks := c.waitForSet(t, setK1, trackingWindow)
	t.Logf("initial set {k1} committed %d blocks after the proposal passed", blocks)

	// An audience created with K1, then bound to the issuer by governance.
	_, err := testlib.ExecTx(t, ctx, node, c.user.KeyName(), "jwk", "create-audience-claim", trackingAudience, "--chain-id", xion.Config().ChainID)
	require.NoError(t, err)
	k1AudienceKey := k1.audienceKey(t)
	_, err = testlib.ExecTx(t, ctx, node, c.user.KeyName(), "jwk", "create-audience", trackingAudience, k1AudienceKey, "--chain-id", xion.Config().ChainID)
	require.NoError(t, err)
	c.passProposal(t, "Bind the e2e audience to the test issuer", &jwktypes.MsgSetAudienceIssuer{
		Authority: testlib.Authority,
		Aud:       trackingAudience,
		IssuerId:  trackingIssuerID,
	})
	aud, err := testlib.ExecQuery(t, ctx, node, "jwk", "show-audience", trackingAudience)
	require.NoError(t, err)
	require.Equal(t, trackingIssuerID, aud["audience"].(map[string]interface{})["issuer_id"])

	// The admin cannot change a bound audience's key, but can still hand it
	// over with the key unchanged.
	_, err = testlib.ExecTx(t, ctx, node, c.user.KeyName(), "jwk", "update-audience", trackingAudience, k2.audienceKey(t), "--chain-id", xion.Config().ChainID)
	require.ErrorContains(t, err, "comes from its tracked key set")
	newAdmin := ibctest.GetAndFundTestUsers(t, ctx, "admin", math.NewInt(1_000_000), xion)[0]
	_, err = testlib.ExecTx(t, ctx, node, c.user.KeyName(), "jwk", "update-audience", trackingAudience, k1AudienceKey,
		"--new-admin", newAdmin.FormattedAddress(), "--chain-id", xion.Config().ChainID)
	require.NoError(t, err)
	aud, err = testlib.ExecQuery(t, ctx, node, "jwk", "show-audience", trackingAudience)
	require.NoError(t, err)
	require.Equal(t, newAdmin.FormattedAddress(), aud["audience"].(map[string]interface{})["admin"])

	// A JWT abstract account on the bound audience, registered with a K1 token.
	codeID, err := xion.StoreContract(ctx, c.user.FormattedAddress(),
		testlib.IntegrationTestPath("testdata", "contracts", "account_updatable-aarch64.wasm"))
	require.NoError(t, err)
	predicted, err := testlib.QueryAbstractAccountAddress(t, ctx, node, c.user.FormattedAddress(), "0")
	require.NoError(t, err)
	registerToken := k1.signer()(t, jwtClaims(trackingAudience, trackingSub, base64.StdEncoding.EncodeToString([]byte(predicted.String()))))
	instantiate, err := json.Marshal(map[string]interface{}{
		"authenticator": map[string]interface{}{
			"Jwt": map[string]interface{}{"sub": trackingSub, "aud": trackingAudience, "id": 0, "token": []byte(registerToken)},
		},
	})
	require.NoError(t, err)
	_, err = testlib.ExecTx(t, ctx, node, c.user.KeyName(), "abstract-account", "register", codeID, string(instantiate),
		"--salt", "0", "--funds", "100000uxion", "--chain-id", xion.Config().ChainID)
	require.NoError(t, err, "registering a JWT account on the bound audience with a K1 token")
	contract := predicted.String()

	balance := func() int64 {
		c.waitBlocks(t, 1)
		bal, err := xion.GetBalance(ctx, contract, xion.Config().Denom)
		require.NoError(t, err)
		return bal.Int64()
	}
	send := func(label string, k trackingKey) jwtSendResult {
		r := sendWithJWT(t, ctx, xion, contract, c.user.FormattedAddress(), trackingAudience, trackingSub, 1, k.signer())
		t.Logf("%s: tx %s code %.0f %s", label, r.txHash, r.code, r.rawLog)
		return r
	}
	require.Equal(t, int64(100_000), balance())
	require.Zero(t, send("K1 before rotation", k1).code)
	require.Equal(t, int64(99_999), balance())

	// Rotation: the server now publishes only K2. No transaction is sent
	// until the chain has committed it.
	c.server.SetDefault(setK2.ok())
	switchHeight := c.height(t)
	blocks = c.waitForSet(t, setK2, trackingWindow)
	committedHeight := c.height(t)
	c.requireOnlyInjections(t, switchHeight, committedHeight)
	st := c.tracked(t)
	require.Equal(t, []string{"k2"}, st.kids)
	k1Until, retiring := st.retiring["k1"]
	require.True(t, retiring, "k1 must be retiring after the rotation: %v", st.retiring)
	t.Logf("rotation K1 -> K2 committed %d blocks after the switch at height %d, with no transaction; k1 retiring until %s",
		blocks, switchHeight, k1Until.Format(time.RFC3339))

	// Within the grace period both keys verify.
	require.Zero(t, send("K2 after rotation", k2).code)
	require.Zero(t, send("K1 within grace", k1).code)
	require.Equal(t, int64(99_997), balance())

	// After the grace period only K2 verifies.
	for i := 0; !c.blockTime(t, 0).After(k1Until); i++ {
		require.Less(t, i, 3*trackingGraceSeconds, "block time did not pass the end of k1's grace period")
		c.waitBlocks(t, 1)
	}
	require.ErrorContains(t, c.decodeJWT(t, k1.signer()), "no matching audience key")
	require.NotZero(t, send("K1 after grace", k1).code, "a K1 token must be rejected after the grace period")
	require.Zero(t, send("K2 after grace", k2).code)
	require.Equal(t, int64(99_996), balance())

	// Pinning freezes the set while the server moves on to K3.
	c.passProposal(t, "Pin the test issuer", &jwktypes.MsgSetIssuerPinned{
		Authority: testlib.Authority,
		Id:        trackingIssuerID,
		Pinned:    true,
	})
	require.True(t, c.tracked(t).pinned)
	c.server.SetDefault(setK3.ok())
	c.requireSetFor(t, setK2, trackingWindow)
	t.Logf("pinned: the set stayed {k2} for %d blocks while the server served {k3}", trackingWindow)
}

// TestJWKSTrackingFailures checks that a split view under two thirds of
// power changes nothing, that more than two thirds commits, and that a down
// or misbehaving server neither changes the set nor slows the chain.
func TestJWKSTrackingFailures(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}
	t.Parallel()

	k1 := newTrackingKey(t, "k1")
	k2 := newTrackingKey(t, "k2")
	setK1, setK2 := newServedSet(t, k1), newServedSet(t, k2)

	c := newTrackingChain(t)
	c.server.SetDefault(setK1.ok())
	c.addIssuer(t)
	c.waitForSet(t, setK1, trackingWindow)

	// Requests reach the server from the validators' own addresses, so
	// per-client answers are per-validator answers.
	ips := testlib.ValidatorIPs(t, c.ctx, c.cli, c.network, c.xion)
	require.Len(t, ips, 4)
	for i := 0; len(c.server.SeenClients(c.ctx)) < len(ips); i++ {
		require.Less(t, i, trackingWindow, "not every validator fetched from the JWKS server: seen %v, validators %v", c.server.SeenClients(c.ctx), ips)
		c.waitBlocks(t, 1)
	}
	require.ElementsMatch(t, ips, c.server.SeenClients(c.ctx), "the server must see exactly the validators' addresses")

	baseline := c.baselineInterval(t)

	// Two of four validators (half the power) see K2: nothing changes, and
	// the observations show the split.
	c.server.SetForClients(ips[:2], setK2.ok())
	c.requireSetFor(t, setK1, trackingWindow)
	c.waitForSplitObservations(t, setK1, map[string]int{setK1.hash: 2, setK2.hash: 2}, trackingWindow)

	// A third validator joins them: three quarters of the power commits K2.
	c.server.SetForClients(ips[2:3], setK2.ok())
	blocks := c.waitForSet(t, setK2, trackingWindow)
	t.Logf("3 of 4 validators seeing {k2}: committed after %d blocks", blocks)

	// Bad answers from the server: the set stays {k2} and blocks keep their
	// pace.
	privateKey, err := jwk.FromRaw(newTrackingKey(t, "k3").sk)
	require.NoError(t, err)
	require.NoError(t, privateKey.Set(jwk.KeyIDKey, "k3"))
	require.NoError(t, privateKey.Set(jwk.AlgorithmKey, "RS256"))
	privateJSON, err := json.Marshal(privateKey)
	require.NoError(t, err)
	var privateMember map[string]interface{}
	require.NoError(t, json.Unmarshal(privateJSON, &privateMember))

	// An 8192-bit modulus; the size cap rejects it before any use.
	modulus, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 8191))
	require.NoError(t, err)
	modulus.SetBit(modulus, 8191, 1).SetBit(modulus, 0, 1)
	bigMember := map[string]interface{}{
		"kty": "RSA", "alg": "RS256", "kid": "big", "e": "AQAB",
		"n": base64.RawURLEncoding.EncodeToString(modulus.Bytes()),
	}

	tooMany := make([]map[string]interface{}, 0, trackingDefaultMaxKeys+1)
	for i := 0; i <= trackingDefaultMaxKeys; i++ {
		tooMany = append(tooMany, newTrackingKey(t, fmt.Sprintf("many-%d", i)).publicJWK())
	}

	failures := []struct {
		name string
		b    jwksserver.Behaviour
	}{
		{"down", jwksserver.Behaviour{Mode: jwksserver.ModeDown}},
		{"garbage", jwksserver.Behaviour{Mode: jwksserver.ModeGarbage}},
		{"private key", jwksserver.Behaviour{Mode: jwksserver.ModeOK, Body: jwksBody(t, k2.publicJWK(), privateMember)}},
		{"RSA-8192", jwksserver.Behaviour{Mode: jwksserver.ModeOK, Body: jwksBody(t, k2.publicJWK(), bigMember)}},
		{"too many keys", jwksserver.Behaviour{Mode: jwksserver.ModeOK, Body: jwksBody(t, tooMany...)}},
	}
	for _, f := range failures {
		if f.b.Mode == jwksserver.ModeOK {
			_, err := jwktypes.ParseTrackedJWKS([]byte(f.b.Body), trackingDefaultMaxKeys)
			require.Error(t, err, "%s: the served body must be one the chain rejects", f.name)
		}
		c.requireFailureIgnored(t, f.name, f.b, setK2, baseline, time.Time{})
	}
}

// TestJWKSTrackingSlowServer checks that a server too slow for the fetcher's
// timeout neither changes the set nor slows the chain. It has its own chain so
// that its long observation window runs beside TestJWKSTrackingFailures.
func TestJWKSTrackingSlowServer(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in short mode")
	}
	t.Parallel()

	setK1, setK2 := newServedSet(t, newTrackingKey(t, "k1")), newServedSet(t, newTrackingKey(t, "k2"))

	c := newTrackingChain(t)
	c.server.SetDefault(setK2.ok())
	c.addIssuer(t)
	c.waitForSet(t, setK2, trackingWindow)
	baseline := c.baselineInterval(t)

	// A slow answer would move the set to {k1} if one ever got through the
	// fetcher's timeout. With a broken timeout each slow answer lands after
	// SlowDelay, and a validator observes {k1} only after stable-fetches of
	// them. Watch long enough for that, plus 30s for fetch intervals and the
	// commit.
	slow := jwksserver.Behaviour{Mode: jwksserver.ModeSlow, Body: setK1.body}
	deadline := time.Now().Add(trackingStableFetches*jwksserver.SlowDelay + 30*time.Second)
	c.requireFailureIgnored(t, "slow", slow, setK2, baseline, deadline)
}

// baselineInterval measures the mean block interval while the server is healthy.
func (c *trackingChain) baselineInterval(t *testing.T) time.Duration {
	t.Helper()
	start := c.height(t)
	c.waitBlocks(t, 20)
	baseline := c.meanInterval(t, start, c.height(t))
	t.Logf("baseline mean block interval: %s", baseline)
	return baseline
}

// requireFailureIgnored serves b and requires the committed set to stay want
// and blocks to keep their pace, for failureWindow blocks and until deadline.
func (c *trackingChain) requireFailureIgnored(t *testing.T, name string, b jwksserver.Behaviour, want servedSet, baseline time.Duration, deadline time.Time) {
	t.Helper()
	c.server.SetDefault(b)
	from := c.height(t)
	blocks := c.requireSetUntil(t, want, failureWindow, deadline)
	interval := c.meanInterval(t, from, c.height(t))
	byHash, recorded := c.observations(t)
	t.Logf("%s: set unchanged for %d blocks, mean interval %s (baseline %s), observations at %d: %v",
		name, blocks, interval, baseline, recorded, byHash)
	require.LessOrEqual(t, interval, baseline*3/2, "%s: blocks slowed down", name)
}
