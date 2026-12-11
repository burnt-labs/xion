package keeper_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"

	"github.com/burnt-labs/xion/x/jwk/keeper"
	"github.com/burnt-labs/xion/x/jwk/types"
)

func trackedFixture(id string) types.TrackedJWKS {
	return types.TrackedJWKS{
		IssuerId:      id,
		Keys:          []types.TrackedKey{{Kid: "k1", Jwk: `{"alg":"RS256","e":"AQAB","kid":"k1","kty":"RSA","n":"AQ"}`}},
		SetHash:       []byte{0x01, 0x02},
		UpdatedHeight: 7,
		UpdatedTime:   time.Unix(1_700_000_000, 0).UTC(),
		Retiring:      []types.RetiringKey{{Kid: "k0", Jwk: `{}`, Until: time.Unix(1_700_003_600, 0).UTC()}},
	}
}

func TestTrustedIssuerAuthorityOnly(t *testing.T) {
	k, ctx := setupKeeper(t)
	srv := keeper.NewMsgServerImpl(k)
	authority := k.GetAuthority()
	random := authtypes.NewModuleAddress("random").String()

	_, err := srv.SetTrustedIssuer(ctx, &types.MsgSetTrustedIssuer{Authority: random, Id: "burnt", JwksUri: "https://h.example/jwks"})
	require.ErrorIs(t, err, types.ErrInvalidAuthority)
	_, found := k.GetTrustedIssuer(ctx, "burnt")
	require.False(t, found)

	_, err = srv.SetTrustedIssuer(ctx, &types.MsgSetTrustedIssuer{Authority: authority, Id: "burnt", JwksUri: "https://h.example/jwks", Iss: "iss"})
	require.NoError(t, err)
	ti, found := k.GetTrustedIssuer(ctx, "burnt")
	require.True(t, found)
	require.Equal(t, types.TrustedIssuer{Id: "burnt", JwksUri: "https://h.example/jwks", Iss: "iss"}, ti)

	_, err = srv.SetIssuerPinned(ctx, &types.MsgSetIssuerPinned{Authority: random, Id: "burnt", Pinned: true})
	require.ErrorIs(t, err, types.ErrInvalidAuthority)
	ti, _ = k.GetTrustedIssuer(ctx, "burnt")
	require.False(t, ti.Pinned)

	_, err = srv.SetIssuerPinned(ctx, &types.MsgSetIssuerPinned{Authority: authority, Id: "burnt", Pinned: true})
	require.NoError(t, err)
	ti, _ = k.GetTrustedIssuer(ctx, "burnt")
	require.True(t, ti.Pinned)

	_, err = srv.RemoveTrustedIssuer(ctx, &types.MsgRemoveTrustedIssuer{Authority: random, Id: "burnt"})
	require.ErrorIs(t, err, types.ErrInvalidAuthority)
	_, found = k.GetTrustedIssuer(ctx, "burnt")
	require.True(t, found)

	_, err = srv.RemoveTrustedIssuer(ctx, &types.MsgRemoveTrustedIssuer{Authority: authority, Id: "burnt"})
	require.NoError(t, err)
	_, found = k.GetTrustedIssuer(ctx, "burnt")
	require.False(t, found)

	_, err = srv.SetAudienceIssuer(ctx, &types.MsgSetAudienceIssuer{Authority: random, Aud: "aud", IssuerId: "burnt"})
	require.ErrorIs(t, err, types.ErrInvalidAuthority)
	_, err = srv.SetAudienceIssuer(ctx, &types.MsgSetAudienceIssuer{Authority: authority, Aud: "aud", IssuerId: "burnt"})
	require.ErrorContains(t, err, "audience binding is not enabled yet")
}

func TestTrustedIssuerMsgErrors(t *testing.T) {
	k, ctx := setupKeeper(t)
	srv := keeper.NewMsgServerImpl(k)
	authority := k.GetAuthority()

	_, err := srv.SetTrustedIssuer(ctx, &types.MsgSetTrustedIssuer{Authority: authority, Id: "burnt", JwksUri: "http://h.example/jwks"})
	require.ErrorContains(t, err, "https")
	_, err = srv.SetIssuerPinned(ctx, &types.MsgSetIssuerPinned{Authority: authority, Id: "missing", Pinned: true})
	require.ErrorContains(t, err, "not found")
	_, err = srv.RemoveTrustedIssuer(ctx, &types.MsgRemoveTrustedIssuer{Authority: authority, Id: "missing"})
	require.ErrorContains(t, err, "not found")
}

func TestSetTrustedIssuerUpsertKeepsPinAndKeys(t *testing.T) {
	k, ctx := setupKeeper(t)
	srv := keeper.NewMsgServerImpl(k)
	authority := k.GetAuthority()

	_, err := srv.SetTrustedIssuer(ctx, &types.MsgSetTrustedIssuer{Authority: authority, Id: "burnt", JwksUri: "https://a.example/jwks"})
	require.NoError(t, err)
	_, err = srv.SetIssuerPinned(ctx, &types.MsgSetIssuerPinned{Authority: authority, Id: "burnt", Pinned: true})
	require.NoError(t, err)
	tracked := trackedFixture("burnt")
	k.SetTrackedJWKS(ctx, tracked)

	_, err = srv.SetTrustedIssuer(ctx, &types.MsgSetTrustedIssuer{Authority: authority, Id: "burnt", JwksUri: "https://b.example/jwks", Iss: "new-iss"})
	require.NoError(t, err)

	ti, found := k.GetTrustedIssuer(ctx, "burnt")
	require.True(t, found)
	require.Equal(t, types.TrustedIssuer{Id: "burnt", JwksUri: "https://b.example/jwks", Iss: "new-iss", Pinned: true}, ti)
	got, found := k.GetTrackedJWKS(ctx, "burnt")
	require.True(t, found)
	require.Equal(t, tracked, got)
}

func TestRemoveTrustedIssuerDeletesTrackedAndObservations(t *testing.T) {
	k, ctx := setupKeeper(t)
	srv := keeper.NewMsgServerImpl(k)
	authority := k.GetAuthority()

	for _, id := range []string{"burnt", "burnt-2", "other"} {
		_, err := srv.SetTrustedIssuer(ctx, &types.MsgSetTrustedIssuer{Authority: authority, Id: id, JwksUri: "https://h.example/" + id})
		require.NoError(t, err)
		k.SetTrackedJWKS(ctx, trackedFixture(id))
		k.SetValidatorObservations(ctx, id, []types.ValidatorObservation{
			{ValidatorConsAddress: []byte{1}, IssuerId: id, SetHash: []byte{9}, Power: 10, RecordedHeight: 5},
			{ValidatorConsAddress: []byte{2}, IssuerId: id, Power: 10, RecordedHeight: 5},
		})
	}

	_, err := srv.RemoveTrustedIssuer(ctx, &types.MsgRemoveTrustedIssuer{Authority: authority, Id: "burnt"})
	require.NoError(t, err)

	_, found := k.GetTrustedIssuer(ctx, "burnt")
	require.False(t, found)
	_, found = k.GetTrackedJWKS(ctx, "burnt")
	require.False(t, found)
	require.Empty(t, k.GetValidatorObservations(ctx, "burnt"))

	// Issuers whose ids share a prefix are untouched.
	for _, id := range []string{"burnt-2", "other"} {
		_, found = k.GetTrustedIssuer(ctx, id)
		require.True(t, found, id)
		_, found = k.GetTrackedJWKS(ctx, id)
		require.True(t, found, id)
		require.Len(t, k.GetValidatorObservations(ctx, id), 2, id)
	}
}

func TestSetValidatorObservationsReplacesSnapshot(t *testing.T) {
	k, ctx := setupKeeper(t)
	k.SetValidatorObservations(ctx, "burnt", []types.ValidatorObservation{
		{ValidatorConsAddress: []byte{1}, IssuerId: "burnt", SetHash: []byte{9}, Power: 10, RecordedHeight: 5},
		{ValidatorConsAddress: []byte{2}, IssuerId: "burnt", SetHash: []byte{9}, Power: 10, RecordedHeight: 5},
	})
	next := []types.ValidatorObservation{
		{ValidatorConsAddress: []byte{3}, IssuerId: "burnt", Power: 7, RecordedHeight: 6},
	}
	k.SetValidatorObservations(ctx, "burnt", next)
	require.Equal(t, next, k.GetValidatorObservations(ctx, "burnt"))
}

func TestMaxTrustedIssuers(t *testing.T) {
	k, ctx := setupKeeper(t)
	srv := keeper.NewMsgServerImpl(k)
	authority := k.GetAuthority()

	for i := 0; i < types.MaxTrustedIssuers; i++ {
		_, err := srv.SetTrustedIssuer(ctx, &types.MsgSetTrustedIssuer{Authority: authority, Id: fmt.Sprintf("issuer-%d", i), JwksUri: "https://h.example/jwks"})
		require.NoError(t, err)
	}
	_, err := srv.SetTrustedIssuer(ctx, &types.MsgSetTrustedIssuer{Authority: authority, Id: "issuer-16", JwksUri: "https://h.example/jwks"})
	require.ErrorContains(t, err, "at most 16 trusted issuers")

	// Updating an existing issuer at the cap still works.
	_, err = srv.SetTrustedIssuer(ctx, &types.MsgSetTrustedIssuer{Authority: authority, Id: "issuer-3", JwksUri: "https://other.example/jwks"})
	require.NoError(t, err)
	require.Len(t, k.GetAllTrustedIssuers(ctx), types.MaxTrustedIssuers)
}

func TestGetAllTrustedIssuersAscending(t *testing.T) {
	k, ctx := setupKeeper(t)
	// "a-b" sorts before "a" in store key order ("a-b/" < "a/"); the getter
	// must still return ascending ids.
	for _, id := range []string{"b", "a", "a-b", "a0"} {
		k.SetTrustedIssuer(ctx, types.TrustedIssuer{Id: id, JwksUri: "https://h/"})
	}
	var ids []string
	for _, ti := range k.GetAllTrustedIssuers(ctx) {
		ids = append(ids, ti.Id)
	}
	require.Equal(t, []string{"a", "a-b", "a0", "b"}, ids)
}

func TestGetAllTrackedJWKS(t *testing.T) {
	k, ctx := setupKeeper(t)
	require.Empty(t, k.GetAllTrackedJWKS(ctx))
	for _, id := range []string{"b", "a-b", "a"} {
		k.SetTrackedJWKS(ctx, trackedFixture(id))
	}
	var ids []string
	for _, tr := range k.GetAllTrackedJWKS(ctx) {
		ids = append(ids, tr.IssuerId)
	}
	require.Equal(t, []string{"a", "a-b", "b"}, ids)
}
