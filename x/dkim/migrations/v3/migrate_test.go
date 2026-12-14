package v3

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/collections"
	"cosmossdk.io/log/v2"

	"github.com/cosmos/cosmos-sdk/codec"
	"github.com/cosmos/cosmos-sdk/runtime"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"
	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"

	"github.com/burnt-labs/xion/x/dkim/types"
)

type stores struct {
	ctx         sdk.Context
	params      collections.Item[types.Params]
	dkimPubKeys collections.Map[collections.Pair[string, string], types.DkimPubKey]
	revokedKeys collections.Map[string, bool]
}

func setup(t *testing.T) stores {
	t.Helper()
	encCfg := moduletestutil.MakeTestEncodingConfig()
	types.RegisterInterfaces(encCfg.InterfaceRegistry)

	key := storetypes.NewKVStoreKey(types.ModuleName)
	tkey := storetypes.NewTransientStoreKey("transient_test")
	ctx := testutil.DefaultContextWithDB(t, key, tkey).Ctx.WithLogger(log.NewNopLogger())

	sb := collections.NewSchemaBuilder(runtime.NewKVStoreService(key))
	s := stores{
		ctx:    ctx,
		params: collections.NewItem(sb, types.ParamsKey, "params", codec.CollValue[types.Params](encCfg.Codec)),
		dkimPubKeys: collections.NewMap(sb, types.DkimPrefix, "dkim_pubkeys",
			collections.PairKeyCodec(collections.StringKey, collections.StringKey),
			codec.CollValue[types.DkimPubKey](encCfg.Codec)),
		revokedKeys: collections.NewMap(sb, types.DkimRevokedPrefix, "dkim_revoked_pubkeys",
			collections.StringKey, collections.BoolValue),
	}
	_, err := sb.Build()
	require.NoError(t, err)
	require.NoError(t, s.params.Set(ctx, types.DefaultParams()))
	return s
}

func (s stores) migrate() error {
	return MigrateStore(s.ctx, s.params, s.dkimPubKeys, s.revokedKeys)
}

func TestMigrateStore(t *testing.T) {
	key := collections.Join(YahooDomain, YahooS2048Selector)

	t.Run("adds yahoo.com/s2048 when missing", func(t *testing.T) {
		s := setup(t)
		require.NoError(t, s.migrate())

		got, err := s.dkimPubKeys.Get(s.ctx, key)
		require.NoError(t, err)
		want, err := defaultRecord(YahooDomain, YahooS2048Selector)
		require.NoError(t, err)
		require.Equal(t, want.PubKey, got.PubKey)
		require.NotEmpty(t, got.PoseidonHash)
		require.Equal(t, want.PoseidonHash, got.PoseidonHash)
	})

	t.Run("is idempotent and leaves an existing record alone", func(t *testing.T) {
		s := setup(t)
		existing := types.DkimPubKey{Domain: YahooDomain, Selector: YahooS2048Selector, PubKey: "existing", PoseidonHash: []byte("existing")}
		//nolint:govet // copylocks: protobuf message stored in collections.Map
		require.NoError(t, s.dkimPubKeys.Set(s.ctx, key, existing))

		require.NoError(t, s.migrate())
		require.NoError(t, s.migrate())

		got, err := s.dkimPubKeys.Get(s.ctx, key)
		require.NoError(t, err)
		require.Equal(t, "existing", got.PubKey)
	})

	t.Run("skips a revoked key", func(t *testing.T) {
		s := setup(t)
		record, err := defaultRecord(YahooDomain, YahooS2048Selector)
		require.NoError(t, err)
		params := types.DefaultParams()
		pubKeyBytes, err := types.DecodePubKeyWithLimit(record.PubKey, params.MaxPubkeySizeBytes)
		require.NoError(t, err)
		rsaKey, err := types.ParseRSAPublicKey(pubKeyBytes)
		require.NoError(t, err)
		canonical, err := types.CanonicalizeRSAPublicKey(rsaKey)
		require.NoError(t, err)
		require.NoError(t, s.revokedKeys.Set(s.ctx, canonical, true))

		require.NoError(t, s.migrate())

		has, err := s.dkimPubKeys.Has(s.ctx, key)
		require.NoError(t, err)
		require.False(t, has)
	})

	t.Run("fails when params are missing", func(t *testing.T) {
		s := setup(t)
		require.NoError(t, s.params.Remove(s.ctx))
		require.Error(t, s.migrate())
	})

	t.Run("fails when the key breaks the params", func(t *testing.T) {
		s := setup(t)
		s.set(t, yahooS1024)
		params := types.DefaultParams()
		params.MaxPubkeySizeBytes = 16
		require.NoError(t, s.params.Set(s.ctx, params))
		require.Error(t, s.migrate())

		has, err := s.dkimPubKeys.Has(s.ctx, key)
		require.NoError(t, err)
		require.False(t, has)
		// s2048 could not be added, so s1024 must still be there: Yahoo is
		// never left without a key.
		require.True(t, s.has(t, yahooS1024))
	})
}

// Keys as they are stored on xion-mainnet-1 and xion-testnet-2.
var (
	// yahoo.com/s1024 (both networks), 1024-bit.
	yahooS1024 = types.DkimPubKey{
		Domain:   "yahoo.com",
		Selector: "s1024",
		PubKey:   "MIGfMA0GCSqGSIb3DQEBAQUAA4GNADCBiQKBgQDrEee0Ri4Juz+QfiWYui/E9UGSXau/2P8LjnTD8V4Unn+2FAZVGE3kL23bzeoULYv4PeleB3gfmJiDJOKU3Ns5L4KJAUUHjFwDebt0NP+sBK0VKeTATL2Yr/S3bT/xhy+1xtj4RkdV7fVxTn56Lb4udUnwuxK4V5b5PdOKj/+XcwIDAQAB",
	}
	// burnt.com/google (xion-testnet-2), 1024-bit.
	burntGoogle = types.DkimPubKey{
		Domain:   "burnt.com",
		Selector: "google",
		PubKey:   "MIGfMA0GCSqGSIb3DQEBAQUAA4GNADCBiQKBgQDl/NganeSWTkvH+myXHF1xw10h9do+CniB5C8ppjLViGTfT9fH487djdKKXP1DcOHYq/Q4uDNySr9ObqkiFRwALv+CemPbS7MAoFTLAL1YvqP/qCdR6n/kg3s10AwLObbokyTwb7e31z0fDSNRMs9aovA9gI80LRSf7Y/k8XKoRwIDAQAB",
	}
)

func (s stores) set(t *testing.T, record types.DkimPubKey) {
	t.Helper()
	require.NoError(t, s.dkimPubKeys.Set(s.ctx, collections.Join(record.Domain, record.Selector), record))
}

func (s stores) has(t *testing.T, record types.DkimPubKey) bool {
	t.Helper()
	has, err := s.dkimPubKeys.Has(s.ctx, collections.Join(record.Domain, record.Selector))
	require.NoError(t, err)
	return has
}

// removedEvents returns domain/selector/key_bits of every weak-key event.
func removedEvents(ctx sdk.Context) []string {
	var out []string
	for _, ev := range ctx.EventManager().Events() {
		if ev.Type != EventTypeWeakKeyRemoved {
			continue
		}
		attrs := map[string]string{}
		for _, a := range ev.Attributes {
			attrs[a.Key] = a.Value
		}
		out = append(out, attrs[AttributeKeyDomain]+"/"+attrs[AttributeKeySelector]+"/"+attrs[AttributeKeyKeyBits]+"/"+attrs[AttributeKeyMinBits])
	}
	return out
}

// defaultKey returns a 2048-bit default genesis record other than Yahoo's.
func defaultKey(t *testing.T, domain string) types.DkimPubKey {
	t.Helper()
	for _, record := range types.DefaultDkimPubKeys() {
		if record.Domain == domain {
			return record
		}
	}
	t.Fatalf("no default DKIM record for %s", domain)
	return types.DkimPubKey{}
}

func TestMigrateStoreRemovesWeakKeys(t *testing.T) {
	t.Run("removes 1024-bit records and keeps 2048-bit ones", func(t *testing.T) {
		s := setup(t)
		gmail := defaultKey(t, "gmail.com")
		s.set(t, yahooS1024)
		s.set(t, burntGoogle)
		s.set(t, gmail)

		require.NoError(t, s.migrate())

		require.False(t, s.has(t, yahooS1024))
		require.False(t, s.has(t, burntGoogle))
		require.True(t, s.has(t, gmail))
		got, err := s.dkimPubKeys.Get(s.ctx, collections.Join(gmail.Domain, gmail.Selector))
		require.NoError(t, err)
		require.Equal(t, gmail.PubKey, got.PubKey)
		require.Equal(t, gmail.PoseidonHash, got.PoseidonHash)

		require.Equal(t, []string{
			"burnt.com/google/1024/2048",
			"yahoo.com/s1024/1024/2048",
		}, removedEvents(s.ctx))
	})

	t.Run("replaces yahoo.com/s1024 with s2048", func(t *testing.T) {
		s := setup(t)
		s.set(t, yahooS1024)

		require.NoError(t, s.migrate())

		require.False(t, s.has(t, yahooS1024))
		require.True(t, s.has(t, types.DkimPubKey{Domain: YahooDomain, Selector: YahooS2048Selector}))
	})

	t.Run("is idempotent", func(t *testing.T) {
		s := setup(t)
		gmail := defaultKey(t, "gmail.com")
		s.set(t, yahooS1024)
		s.set(t, gmail)
		require.NoError(t, s.migrate())
		require.Len(t, removedEvents(s.ctx), 1)

		var before []string
		require.NoError(t, s.dkimPubKeys.Walk(s.ctx, nil, func(k collections.Pair[string, string], v types.DkimPubKey) (bool, error) {
			before = append(before, k.K1()+"/"+k.K2()+"/"+v.PubKey)
			return false, nil
		}))

		s.ctx = s.ctx.WithEventManager(sdk.NewEventManager())
		require.NoError(t, s.migrate())
		require.Empty(t, removedEvents(s.ctx))

		var after []string
		require.NoError(t, s.dkimPubKeys.Walk(s.ctx, nil, func(k collections.Pair[string, string], v types.DkimPubKey) (bool, error) {
			after = append(after, k.K1()+"/"+k.K2()+"/"+v.PubKey)
			return false, nil
		}))
		require.Equal(t, before, after)
	})

	t.Run("leaves non-RSA and undecodable keys alone and logs them", func(t *testing.T) {
		s := setup(t)
		var logs bytes.Buffer
		s.ctx = s.ctx.WithLogger(log.NewLogger(&logs, log.OutputJSONOption()))

		edPub, _, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		edDER, err := x509.MarshalPKIXPublicKey(edPub)
		require.NoError(t, err)
		nonRSA := types.DkimPubKey{Domain: "ed.example", Selector: "ed", PubKey: base64.StdEncoding.EncodeToString(edDER)}
		undecodable := types.DkimPubKey{Domain: "bad.example", Selector: "b64", PubKey: "not base64!"}
		garbage := types.DkimPubKey{Domain: "bad.example", Selector: "der", PubKey: base64.StdEncoding.EncodeToString([]byte("not a key"))}
		// A 1024-bit RSA key under a key type this module does not know.
		otherType := yahooS1024
		otherType.Domain = "type.example"
		otherType.KeyType = types.KeyType(7)

		for _, r := range []types.DkimPubKey{nonRSA, undecodable, garbage, otherType, yahooS1024} {
			s.set(t, r)
		}

		require.NotPanics(t, func() { require.NoError(t, s.migrate()) })

		for _, r := range []types.DkimPubKey{nonRSA, undecodable, garbage, otherType} {
			require.True(t, s.has(t, r), "%s/%s must be left in place", r.Domain, r.Selector)
		}
		require.False(t, s.has(t, yahooS1024))
		require.Equal(t, []string{"yahoo.com/s1024/1024/2048"}, removedEvents(s.ctx))

		out := logs.String()
		require.Equal(t, 4, strings.Count(out, "Leaving DKIM record whose key cannot be read as RSA"), out)
		for _, r := range []types.DkimPubKey{nonRSA, undecodable, garbage, otherType} {
			require.Contains(t, out, `"domain":"`+r.Domain+`","selector":"`+r.Selector+`"`)
		}
		require.Contains(t, out, `"weak_keys_removed":1`)
	})
}

func TestRSAKeyBits(t *testing.T) {
	bits, err := rsaKeyBits(yahooS1024)
	require.NoError(t, err)
	require.Equal(t, 1024, bits)

	s2048, err := defaultRecord(YahooDomain, YahooS2048Selector)
	require.NoError(t, err)
	bits, err = rsaKeyBits(s2048)
	require.NoError(t, err)
	require.Equal(t, 2048, bits)

	_, err = rsaKeyBits(types.DkimPubKey{PubKey: "not base64!"})
	require.ErrorIs(t, err, types.ErrInvalidPubKey)
}

func TestDefaultRecord(t *testing.T) {
	record, err := defaultRecord(YahooDomain, YahooS2048Selector)
	require.NoError(t, err)
	require.Equal(t, YahooS2048Selector, record.Selector)

	_, err = defaultRecord("example.com", "missing")
	require.ErrorContains(t, err, "no default DKIM record for example.com/missing")
}
