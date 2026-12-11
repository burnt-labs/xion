package keeper_test

import (
	"crypto/sha256"
	"testing"

	"github.com/stretchr/testify/require"

	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"

	"github.com/burnt-labs/xion/x/jwk/types"
)

func TestAudienceOperations(t *testing.T) {
	k, ctx := setupKeeper(t)

	// Test audience creation
	admin := authtypes.NewModuleAddress(govtypes.ModuleName).String()
	audience := types.Audience{
		Aud:   "test-audience",
		Admin: admin,
		Key:   "test-key",
	}

	// Test SetAudience
	k.SetAudience(ctx, audience)

	// Test GetAudience
	retrievedAudience, found := k.GetAudience(ctx, "test-audience")
	require.True(t, found)
	require.Equal(t, audience, retrievedAudience)

	// Test GetAudience with non-existent audience
	_, found = k.GetAudience(ctx, "non-existent")
	require.False(t, found)

	// Test GetAllAudience
	allAudiences := k.GetAllAudience(ctx)
	require.Len(t, allAudiences, 1)
	require.Equal(t, audience, allAudiences[0])

	// Add another audience
	audience2 := types.Audience{
		Aud:   "test-audience-2",
		Admin: admin,
		Key:   "test-key-2",
	}
	k.SetAudience(ctx, audience2)

	// Verify we now have 2 audiences
	allAudiences = k.GetAllAudience(ctx)
	require.Len(t, allAudiences, 2)

	// Test RemoveAudience
	k.RemoveAudience(ctx, "test-audience")

	// Verify audience was removed
	_, found = k.GetAudience(ctx, "test-audience")
	require.False(t, found)

	// Verify we now have 1 audience
	allAudiences = k.GetAllAudience(ctx)
	require.Len(t, allAudiences, 1)
	require.Equal(t, audience2, allAudiences[0])
}

func TestAudienceClaimOperations(t *testing.T) {
	k, ctx := setupKeeper(t)

	// Test audience claim creation
	claim := []byte("test-claim-hash")
	signer := authtypes.NewModuleAddress(govtypes.ModuleName)

	// Test SetAudienceClaim
	k.SetAudienceClaim(ctx, claim, signer)

	// Test GetAudienceClaim
	retrievedClaim, found := k.GetAudienceClaim(ctx, claim)
	require.True(t, found)
	require.Equal(t, signer.String(), retrievedClaim.Signer)

	// Test GetAudienceClaim with non-existent claim
	_, found = k.GetAudienceClaim(ctx, []byte("non-existent"))
	require.False(t, found)

	// Test RemoveAudienceClaim
	k.RemoveAudienceClaim(ctx, claim)

	// Verify claim was removed
	_, found = k.GetAudienceClaim(ctx, claim)
	require.False(t, found)
}

func TestGetAllAudienceClaimsAndRetiredAudiences(t *testing.T) {
	k, ctx := setupKeeper(t)

	require.Empty(t, k.GetAllAudienceClaims(ctx))
	require.Empty(t, k.GetAllRetiredAudiences(ctx))

	one := sha256.Sum256([]byte("app-one"))
	two := sha256.Sum256([]byte("app-two"))
	signerA := authtypes.NewModuleAddress("signer-a")
	signerB := authtypes.NewModuleAddress("signer-b")

	k.SetAudienceClaim(ctx, one[:], signerA)
	k.SetAudienceClaim(ctx, two[:], signerB)
	k.SetRetiredAudience(ctx, two[:], signerA)

	claims := k.GetAllAudienceClaims(ctx)
	require.ElementsMatch(t, []types.AudienceClaimEntry{
		{AudHash: one[:], Signer: signerA.String()},
		{AudHash: two[:], Signer: signerB.String()},
	}, claims)

	retired := k.GetAllRetiredAudiences(ctx)
	require.Equal(t, []types.AudienceClaimEntry{{AudHash: two[:], Signer: signerA.String()}}, retired)
	require.True(t, k.IsRetiredAudience(ctx, two[:]))
	require.False(t, k.IsRetiredAudience(ctx, one[:]))

	// Removing a claim leaves the retired list alone.
	k.RemoveAudienceClaim(ctx, two[:])
	require.Len(t, k.GetAllAudienceClaims(ctx), 1)
	require.Len(t, k.GetAllRetiredAudiences(ctx), 1)
}
