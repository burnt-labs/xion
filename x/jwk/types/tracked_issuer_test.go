package types_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"

	"github.com/burnt-labs/xion/x/jwk/types"
)

func TestValidateTrustedIssuer(t *testing.T) {
	longURI := "https://h.example/" + strings.Repeat("a", types.MaxTrustedIssuerURI-len("https://h.example/")+1)
	require.Len(t, longURI, 513)
	maxURI := longURI[:types.MaxTrustedIssuerURI]

	tests := []struct {
		name string
		ti   types.TrustedIssuer
		err  string
	}{
		{name: "valid", ti: types.TrustedIssuer{Id: "burnt-testnet", JwksUri: "https://h.example/jwks"}},
		{name: "valid with iss and pin", ti: types.TrustedIssuer{Id: "a", JwksUri: "https://h.example/jwks", Iss: "stytch.com/project-test", Pinned: true}},
		{name: "uri at max length", ti: types.TrustedIssuer{Id: "a", JwksUri: maxURI}},
		{name: "http", ti: types.TrustedIssuer{Id: "a", JwksUri: "http://h.example/jwks"}, err: "https"},
		{name: "userinfo", ti: types.TrustedIssuer{Id: "a", JwksUri: "https://user@h/"}, err: "userinfo"},
		{name: "fragment", ti: types.TrustedIssuer{Id: "a", JwksUri: "https://h/#f"}, err: "fragment"},
		{name: "empty fragment", ti: types.TrustedIssuer{Id: "a", JwksUri: "https://h/#"}, err: "fragment"},
		{name: "no host", ti: types.TrustedIssuer{Id: "a", JwksUri: "https:///jwks"}, err: "host"},
		{name: "relative", ti: types.TrustedIssuer{Id: "a", JwksUri: "/jwks"}, err: "https"},
		{name: "empty uri", ti: types.TrustedIssuer{Id: "a"}, err: "https"},
		{name: "uri too long", ti: types.TrustedIssuer{Id: "a", JwksUri: longURI}, err: "exceeds"},
		{name: "iss too long", ti: types.TrustedIssuer{Id: "a", JwksUri: "https://h/", Iss: strings.Repeat("i", types.MaxTrustedIssuerURI+1)}, err: "iss"},
		{name: "bad id", ti: types.TrustedIssuer{Id: "Bad_ID", JwksUri: "https://h/"}, err: "issuer id"},
		{name: "id too long", ti: types.TrustedIssuer{Id: strings.Repeat("a", 65), JwksUri: "https://h/"}, err: "issuer id"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := types.ValidateTrustedIssuer(tt.ti)
			if tt.err == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.err)
		})
	}
}

func TestValidateIssuerID(t *testing.T) {
	for _, id := range []string{"a", "0", "burnt-mainnet", "a-", strings.Repeat("a", 64)} {
		require.NoError(t, types.ValidateIssuerID(id), id)
	}
	for _, id := range []string{"", "-a", "A", "a_b", "a/b", "a.b", "a b", strings.Repeat("a", 65)} {
		require.Error(t, types.ValidateIssuerID(id), id)
	}
}

func TestParamsValidateTracked(t *testing.T) {
	withTracked := func(grace uint64, maxKeys uint32, interval uint64) types.Params {
		p := types.DefaultParams()
		p.JwksKeyGracePeriodSeconds = grace
		p.MaxKeysPerIssuer = maxKeys
		p.ObservationRecordInterval = interval
		return p
	}
	tests := []struct {
		name   string
		params types.Params
		err    string
	}{
		{name: "defaults", params: types.DefaultParams()},
		{name: "bounds", params: withTracked(0, 1, 0)},
		{name: "upper bounds", params: withTracked(604800, types.MaxTrackedKeysHardCap, 100000)},
		{name: "zero max keys", params: withTracked(3600, 0, 100), err: "max keys per issuer"},
		{name: "eleven max keys", params: withTracked(3600, 11, 100), err: "max keys per issuer"},
		{name: "grace too long", params: withTracked(604801, 4, 100), err: "grace period"},
		{name: "interval too long", params: withTracked(3600, 4, 100001), err: "observation record interval"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.params.Validate()
			if tt.err == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.err)
		})
	}

	d := types.DefaultParams()
	require.Equal(t, uint64(3600), d.JwksKeyGracePeriodSeconds)
	require.Equal(t, uint32(4), d.MaxKeysPerIssuer)
	require.Equal(t, uint64(100), d.ObservationRecordInterval)
}

func TestTrackedKeys(t *testing.T) {
	require.Equal(t, []byte("burnt/"), types.TrustedIssuerKey("burnt"))
	require.Equal(t, []byte("burnt/"), types.TrackedJWKSKey("burnt"))
	require.Equal(t, []byte("burnt/"), types.ValidatorObservationIssuerPrefix("burnt"))
	require.Equal(t, append([]byte("burnt/"), 0x01, 0x02), types.ValidatorObservationKey("burnt", []byte{0x01, 0x02}))
}

func TestTrackedMsgsValidateBasic(t *testing.T) {
	authority := authtypes.NewModuleAddress(govtypes.ModuleName).String()
	require.NoError(t, (&types.MsgSetTrustedIssuer{Authority: authority, Id: "a", JwksUri: "https://h/"}).ValidateBasic())
	require.Error(t, (&types.MsgSetTrustedIssuer{Authority: "bad", Id: "a", JwksUri: "https://h/"}).ValidateBasic())
	require.Error(t, (&types.MsgSetTrustedIssuer{Authority: authority, Id: "A", JwksUri: "https://h/"}).ValidateBasic())
	require.Error(t, (&types.MsgSetTrustedIssuer{Authority: authority, Id: "a", JwksUri: "http://h/"}).ValidateBasic())

	require.NoError(t, (&types.MsgRemoveTrustedIssuer{Authority: authority, Id: "a"}).ValidateBasic())
	require.Error(t, (&types.MsgRemoveTrustedIssuer{Authority: "bad", Id: "a"}).ValidateBasic())
	require.Error(t, (&types.MsgRemoveTrustedIssuer{Authority: authority, Id: ""}).ValidateBasic())

	require.NoError(t, (&types.MsgSetIssuerPinned{Authority: authority, Id: "a", Pinned: true}).ValidateBasic())
	require.Error(t, (&types.MsgSetIssuerPinned{Authority: "bad", Id: "a"}).ValidateBasic())
	require.Error(t, (&types.MsgSetIssuerPinned{Authority: authority, Id: "a b"}).ValidateBasic())

	require.NoError(t, (&types.MsgSetAudienceIssuer{Authority: authority, Aud: "aud", IssuerId: "a"}).ValidateBasic())
	require.NoError(t, (&types.MsgSetAudienceIssuer{Authority: authority, Aud: "aud", Key: "{}"}).ValidateBasic())
	require.Error(t, (&types.MsgSetAudienceIssuer{Authority: "bad", Aud: "aud", IssuerId: "a"}).ValidateBasic())
	require.Error(t, (&types.MsgSetAudienceIssuer{Authority: authority, Aud: "", IssuerId: "a"}).ValidateBasic())
	require.Error(t, (&types.MsgSetAudienceIssuer{Authority: authority, Aud: "aud", IssuerId: "A"}).ValidateBasic())
	require.Error(t, (&types.MsgSetAudienceIssuer{Authority: authority, Aud: "aud", Key: strings.Repeat("k", types.MaxJWKKeySize+1)}).ValidateBasic())
}

func TestParamsWithTrackingDefaults(t *testing.T) {
	p := types.Params{TimeOffset: 7, DeploymentGas: 9, JwksKeyGracePeriodSeconds: 1, MaxKeysPerIssuer: 2, ObservationRecordInterval: 3}
	got := p.WithTrackingDefaults()
	require.Equal(t, types.Params{
		TimeOffset:                7,
		DeploymentGas:             9,
		JwksKeyGracePeriodSeconds: types.DefaultJWKSKeyGracePeriodSeconds,
		MaxKeysPerIssuer:          types.DefaultMaxKeysPerIssuer,
		ObservationRecordInterval: types.DefaultObservationRecordInterval,
	}, got)
	require.Equal(t, types.DefaultParams(), types.NewParams(types.DefaultParams().TimeOffset, types.DefaultParams().DeploymentGas))
}

func TestGenesisValidateTrackedTypes(t *testing.T) {
	admin := authtypes.NewModuleAddress(govtypes.ModuleName).String()
	base := func() types.GenesisState {
		return types.GenesisState{
			Params:         types.DefaultParams(),
			TrustedIssuers: []types.TrustedIssuer{{Id: "burnt", JwksUri: "https://h.example/jwks"}},
			TrackedJwks:    []types.TrackedJWKS{{IssuerId: "burnt"}},
			AudienceList:   []types.Audience{{Aud: "aud", Admin: admin, IssuerId: "burnt"}},
		}
	}
	require.NoError(t, base().Validate())
	require.NoError(t, types.DefaultGenesis().Validate())

	tests := []struct {
		name   string
		mutate func(*types.GenesisState)
		err    string
	}{
		{"duplicate issuer id", func(g *types.GenesisState) {
			g.TrustedIssuers = append(g.TrustedIssuers, types.TrustedIssuer{Id: "burnt", JwksUri: "https://x.example/"})
		}, "duplicate trusted issuer"},
		{"invalid uri", func(g *types.GenesisState) { g.TrustedIssuers[0].JwksUri = "http://h.example/jwks" }, "https"},
		{"invalid id", func(g *types.GenesisState) { g.TrustedIssuers[0].Id = "Burnt" }, "issuer id"},
		{"audience bound to unknown issuer", func(g *types.GenesisState) { g.AudienceList[0].IssuerId = "nope" }, "unknown trusted issuer"},
		{"tracked set for unknown issuer", func(g *types.GenesisState) { g.TrackedJwks[0].IssuerId = "nope" }, "unknown trusted issuer"},
		{"duplicate tracked set", func(g *types.GenesisState) {
			g.TrackedJwks = append(g.TrackedJwks, types.TrackedJWKS{IssuerId: "burnt"})
		}, "duplicate tracked"},
		{"too many issuers", func(g *types.GenesisState) {
			for i := 0; i < types.MaxTrustedIssuers; i++ {
				g.TrustedIssuers = append(g.TrustedIssuers, types.TrustedIssuer{Id: fmt.Sprintf("i-%d", i), JwksUri: "https://h/"})
			}
		}, "at most 16 trusted issuers"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := base()
			tt.mutate(&g)
			require.ErrorContains(t, g.Validate(), tt.err)
		})
	}
}
