package abci_test

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/stretchr/testify/require"

	abci "github.com/cometbft/cometbft/abci/types"

	"github.com/cosmos/cosmos-sdk/codec"
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"

	jwkabci "github.com/burnt-labs/xion/x/jwk/abci"
	"github.com/burnt-labs/xion/x/jwk/fetcher"
	"github.com/burnt-labs/xion/x/jwk/keeper"
	"github.com/burnt-labs/xion/x/jwk/types"
)

func setupKeeper(t *testing.T) (keeper.Keeper, sdk.Context) {
	t.Helper()
	storeKey := storetypes.NewKVStoreKey(types.StoreKey)
	tkey := storetypes.NewTransientStoreKey("transient_test")
	ctx := testutil.DefaultContextWithDB(t, storeKey, tkey)
	k := keeper.NewKeeper(codec.NewProtoCodec(codectypes.NewInterfaceRegistry()), storeKey, authtypes.NewModuleAddress(govtypes.ModuleName).String())
	require.NoError(t, k.SetParams(ctx.Ctx, types.DefaultParams()))
	return k, ctx.Ctx
}

// stubCache serves fixed observations and records SetTargets calls.
type stubCache struct {
	mu      sync.Mutex
	sets    map[string]*types.CanonicalJWKS
	targets [][]fetcher.Target
	panics  bool
}

func (c *stubCache) SetTargets(targets []fetcher.Target) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.targets = append(c.targets, targets)
}

func (c *stubCache) Observation(id string, _ time.Time) (*types.CanonicalJWKS, bool) {
	if c.panics {
		panic("cache exploded")
	}
	set, ok := c.sets[id]
	return set, ok
}

// akpSet returns a canonical set of n ML-DSA-65 keys derived from seed.
func akpSet(t *testing.T, seed byte, n int) *types.CanonicalJWKS {
	t.Helper()
	members := make([]string, 0, n)
	for i := 0; i < n; i++ {
		pk, _ := mldsa65.NewKeyFromSeed(&[32]byte{seed, byte(i)})
		bz, err := json.Marshal(map[string]string{"kty": "AKP", "alg": "ML-DSA-65", "pub": base64.RawURLEncoding.EncodeToString(pk.Bytes())})
		require.NoError(t, err)
		members = append(members, string(bz))
	}
	set, err := types.ParseTrackedJWKS([]byte(`{"keys":[`+strings.Join(members, ",")+`]}`), types.MaxTrackedKeysHardCap)
	require.NoError(t, err)
	return set
}

func addIssuer(t *testing.T, k keeper.Keeper, ctx sdk.Context, id string, pinned bool) {
	t.Helper()
	k.SetTrustedIssuer(ctx, types.TrustedIssuer{Id: id, JwksUri: "https://" + id + ".example/jwks", Pinned: pinned})
}

func commit(t *testing.T, k keeper.Keeper, ctx sdk.Context, id string, set *types.CanonicalJWKS) {
	t.Helper()
	require.NoError(t, k.ApplyTrackedSetUpdate(ctx, id, set))
}

func extendVote(t *testing.T, k keeper.Keeper, ctx sdk.Context, cache jwkabci.JWKSCache) (types.JWKSVoteExtension, []byte) {
	t.Helper()
	h := jwkabci.NewVoteExtHandler(k, cache, nil, nil)
	resp, err := h.ExtendVoteHandler()(ctx, &abci.RequestExtendVote{Height: 5})
	require.NoError(t, err)
	var ext types.JWKSVoteExtension
	require.NoError(t, ext.Unmarshal(resp.VoteExtension))
	return ext, resp.VoteExtension
}

func TestExtendVote(t *testing.T) {
	k, ctx := setupKeeper(t)
	addIssuer(t, k, ctx, "a-same", false)
	addIssuer(t, k, ctx, "b-changed", false)
	addIssuer(t, k, ctx, "c-none", true)
	addIssuer(t, k, ctx, "d-new", false)

	setA, setB1, setB2, setD := akpSet(t, 1, 1), akpSet(t, 2, 1), akpSet(t, 3, 1), akpSet(t, 4, 1)
	commit(t, k, ctx, "a-same", setA)
	commit(t, k, ctx, "b-changed", setB1)
	cache := &stubCache{sets: map[string]*types.CanonicalJWKS{"a-same": setA, "b-changed": setB2, "d-new": setD}}

	ext, _ := extendVote(t, k, ctx, cache)
	require.Equal(t, uint32(1), ext.Version)
	require.Equal(t, []types.IssuerObservation{
		{IssuerId: "a-same", SetHash: setA.Hash[:]},
		{IssuerId: "b-changed", SetHash: setB2.Hash[:], CanonicalJwks: setB2.Bytes},
		{IssuerId: "d-new", SetHash: setD.Hash[:], CanonicalJwks: setD.Bytes},
	}, ext.Observations)

	// Every trusted issuer is a target, pinned ones included, ascending.
	require.Len(t, cache.targets, 1)
	require.Equal(t, []fetcher.Target{
		{IssuerID: "a-same", JWKSURI: "https://a-same.example/jwks", MaxKeys: 4},
		{IssuerID: "b-changed", JWKSURI: "https://b-changed.example/jwks", MaxKeys: 4},
		{IssuerID: "c-none", JWKSURI: "https://c-none.example/jwks", MaxKeys: 4},
		{IssuerID: "d-new", JWKSURI: "https://d-new.example/jwks", MaxKeys: 4},
	}, cache.targets[0])
}

func TestExtendVoteEmpty(t *testing.T) {
	k, ctx := setupKeeper(t)
	addIssuer(t, k, ctx, "test", false)

	// No observations at all.
	_, bz := extendVote(t, k, ctx, &stubCache{})
	require.Empty(t, bz)
	_, bz = extendVote(t, k, ctx, jwkabci.NoopCache{})
	require.Empty(t, bz)
	_, bz = extendVote(t, k, ctx, nil)
	require.Empty(t, bz)

	// A cache that panics.
	_, bz = extendVote(t, k, ctx, &stubCache{panics: true})
	require.Empty(t, bz)

	// A set over max_keys_per_issuer is left out.
	params := k.GetParams(ctx)
	params.MaxKeysPerIssuer = 1
	require.NoError(t, k.SetParams(ctx, params))
	_, bz = extendVote(t, k, ctx, &stubCache{sets: map[string]*types.CanonicalJWKS{"test": akpSet(t, 1, 2)}})
	require.Empty(t, bz)
}

func TestExtendVoteSizeCap(t *testing.T) {
	k, ctx := setupKeeper(t)
	params := k.GetParams(ctx)
	params.MaxKeysPerIssuer = types.MaxTrackedKeysHardCap
	require.NoError(t, k.SetParams(ctx, params))

	cache := &stubCache{sets: map[string]*types.CanonicalJWKS{}}
	for i, id := range []string{"i1", "i2", "i3"} {
		addIssuer(t, k, ctx, id, false)
		cache.sets[id] = akpSet(t, byte(10+i), types.MaxTrackedKeysHardCap)
		require.Greater(t, len(cache.sets[id].Bytes), 26*1024)
	}

	ext, bz := extendVote(t, k, ctx, cache)
	require.LessOrEqual(t, len(bz), types.MaxVoteExtensionBytes)
	require.Len(t, ext.Observations, 3)
	require.Equal(t, cache.sets["i1"].Bytes, ext.Observations[0].CanonicalJwks)
	require.Equal(t, cache.sets["i2"].Bytes, ext.Observations[1].CanonicalJwks)
	require.Empty(t, ext.Observations[2].CanonicalJwks, "the third set does not fit and goes hash-only")
	require.Equal(t, cache.sets["i3"].Hash[:], ext.Observations[2].SetHash)
}

// TestExtendVotePinnedHashOnly checks that pinned issuers are reported by
// hash only, so their sets cannot crowd an unpinned issuer's set out of the
// size cap: with i1 and i2 pinned, i3's set is the one that fits.
func TestExtendVotePinnedHashOnly(t *testing.T) {
	k, ctx := setupKeeper(t)
	params := k.GetParams(ctx)
	params.MaxKeysPerIssuer = types.MaxTrackedKeysHardCap
	require.NoError(t, k.SetParams(ctx, params))

	cache := &stubCache{sets: map[string]*types.CanonicalJWKS{}}
	for i, id := range []string{"i1", "i2", "i3"} {
		addIssuer(t, k, ctx, id, id != "i3")
		cache.sets[id] = akpSet(t, byte(10+i), types.MaxTrackedKeysHardCap)
	}

	ext, _ := extendVote(t, k, ctx, cache)
	require.Len(t, ext.Observations, 3)
	for i, id := range []string{"i1", "i2", "i3"} {
		require.Equal(t, cache.sets[id].Hash[:], ext.Observations[i].SetHash)
	}
	require.Empty(t, ext.Observations[0].CanonicalJwks)
	require.Empty(t, ext.Observations[1].CanonicalJwks)
	require.Equal(t, cache.sets["i3"].Bytes, ext.Observations[2].CanonicalJwks)
}

func TestVerifyVoteExtension(t *testing.T) {
	k, ctx := setupKeeper(t)
	verify := jwkabci.NewVoteExtHandler(k, nil, nil, nil).VerifyVoteExtensionHandler()
	status := func(bz []byte) abci.ResponseVerifyVoteExtension_VerifyStatus {
		resp, err := verify(ctx, &abci.RequestVerifyVoteExtension{Height: 5, VoteExtension: bz})
		require.NoError(t, err)
		return resp.Status
	}

	valid, err := (&types.JWKSVoteExtension{Version: 1, Observations: []types.IssuerObservation{{IssuerId: "test", SetHash: make([]byte, 32)}}}).Marshal()
	require.NoError(t, err)
	v2, err := (&types.JWKSVoteExtension{Version: 2}).Marshal()
	require.NoError(t, err)
	v2 = append(v2, 0x78, 0x01) // unknown field 15, varint 1

	require.Equal(t, abci.ResponseVerifyVoteExtension_ACCEPT, status(nil))
	require.Equal(t, abci.ResponseVerifyVoteExtension_ACCEPT, status(valid))
	require.Equal(t, abci.ResponseVerifyVoteExtension_ACCEPT, status(v2))
	require.Equal(t, abci.ResponseVerifyVoteExtension_REJECT, status(make([]byte, types.MaxVoteExtensionBytes+1)))
	require.Equal(t, abci.ResponseVerifyVoteExtension_REJECT, status([]byte{0xff, 0xff, 0xff, 0xff}))
}
