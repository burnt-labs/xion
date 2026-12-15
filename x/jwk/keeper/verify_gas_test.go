package keeper_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/jwk/types"
)

const jwtVerifyChargeDesc = "jwk/ParseAndVerifyJWT: JWT verification cost"

// recordingGasMeter records the descriptor of every charge, and the gas
// consumed right after the JWT verification charge.
type recordingGasMeter struct {
	storetypes.GasMeter
	descriptors       []string
	consumedAtCharged uint64
}

func (m *recordingGasMeter) ConsumeGas(amount storetypes.Gas, descriptor string) {
	m.GasMeter.ConsumeGas(amount, descriptor)
	m.descriptors = append(m.descriptors, descriptor)
	if descriptor == jwtVerifyChargeDesc {
		m.consumedAtCharged = m.GasConsumed()
	}
}

// TestParseAndVerifyJWTOutOfGasInClock gives each JWT entry point exactly the
// gas it needs up to and including the verification charge. The next charge
// is the params read in the clock that jwt.Parse calls while validating the
// claims, so the gas runs out there. That must surface as the gas meter's
// out-of-gas panic, not as a "panic during jwt parse" error.
func TestParseAndVerifyJWTOutOfGasInClock(t *testing.T) {
	k, ctx := limitsContext(t)
	const aud = "clock-gas-aud"
	alg, key := limitsAudience(t, k, ctx, aud, "RS256")
	token := signLimitsToken(t, ctx, aud, alg, key, nil, false)

	calls := map[string]func(ctx sdk.Context) error{
		"ParseAndVerifyJWT": func(ctx sdk.Context) error {
			_, err := k.ParseAndVerifyJWT(ctx, aud, limitsSub, token)
			return err
		},
		"ValidateJWT": func(ctx sdk.Context) error {
			_, err := k.ValidateJWT(ctx, &types.QueryValidateJWTRequest{Aud: aud, Sub: limitsSub, SigBytes: token})
			return err
		},
		"DecodeJWT": func(ctx sdk.Context) error {
			_, err := k.DecodeJWT(ctx, &types.QueryDecodeJWTRequest{Aud: aud, Sub: limitsSub, SigBytes: token})
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			// With enough gas the token verifies, and the first charges after
			// the verification charge are the params read in the clock.
			rec := &recordingGasMeter{GasMeter: storetypes.NewInfiniteGasMeter()}
			require.NoError(t, call(ctx.WithGasMeter(rec)))
			require.NotZero(t, rec.consumedAtCharged)
			afterCharge := rec.descriptors[indexOf(t, rec.descriptors, jwtVerifyChargeDesc)+1:]
			require.NotEmpty(t, afterCharge)
			require.Equal(t, storetypes.GasReadCostFlatDesc, afterCharge[0])

			limited := ctx.WithGasMeter(storetypes.NewGasMeter(rec.consumedAtCharged))
			require.PanicsWithValue(t,
				storetypes.ErrorOutOfGas{Descriptor: storetypes.GasReadCostFlatDesc},
				func() { _ = call(limited) },
			)
		})
	}
}

// TestParseAndVerifyJWTClockReadIsInsideParse pins the premise of
// TestParseAndVerifyJWTOutOfGasInClock: the params read it runs out of gas on
// happens in the clock, during jwt.Parse, and not before it.
func TestParseAndVerifyJWTClockReadIsInsideParse(t *testing.T) {
	k, ctx := limitsContext(t)
	const aud = "clock-read-aud"
	alg, key := limitsAudience(t, k, ctx, aud, "RS256")
	token := signLimitsToken(t, ctx, aud, alg, key, nil, false)

	// A token that fails the signature check never reaches claim
	// validation, so no clock read follows the verification charge.
	_, otherKey := limitsAudience(t, k, ctx, "other-aud", "RS256")
	badToken := signLimitsToken(t, ctx, aud, alg, otherKey, nil, false)

	afterCharge := func(token string) []string {
		rec := &recordingGasMeter{GasMeter: storetypes.NewInfiniteGasMeter()}
		_, _ = k.ParseAndVerifyJWT(ctx.WithGasMeter(rec), aud, limitsSub, token)
		return rec.descriptors[indexOf(t, rec.descriptors, jwtVerifyChargeDesc)+1:]
	}

	require.NotEmpty(t, afterCharge(token))
	require.Empty(t, afterCharge(badToken))
}

// TestParseAndVerifyJWTOtherPanicsStillReturnErrors checks that a panic that
// is not a gas meter panic still becomes the query error.
func TestParseAndVerifyJWTOtherPanicsStillReturnErrors(t *testing.T) {
	k, ctx := limitsContext(t)
	const aud = "clock-other-panic-aud"
	alg, key := limitsAudience(t, k, ctx, aud, "RS256")
	token := signLimitsToken(t, ctx, aud, alg, key, nil, false)

	// A gas meter that panics with something other than a gas error on the
	// first charge after the verification charge, i.e. in the clock.
	m := &panickingGasMeter{GasMeter: storetypes.NewInfiniteGasMeter()}
	var err error
	require.NotPanics(t, func() {
		_, err = k.ParseAndVerifyJWT(ctx.WithGasMeter(m), aud, limitsSub, token)
	})
	require.ErrorContains(t, err, "panic during jwt parse")
}

type panickingGasMeter struct {
	storetypes.GasMeter
	armed bool
}

func (m *panickingGasMeter) ConsumeGas(amount storetypes.Gas, descriptor string) {
	if m.armed {
		panic("unexpected failure")
	}
	m.GasMeter.ConsumeGas(amount, descriptor)
	if descriptor == jwtVerifyChargeDesc {
		m.armed = true
	}
}

func indexOf(t *testing.T, s []string, v string) int {
	t.Helper()
	for i, x := range s {
		if x == v {
			return i
		}
	}
	t.Fatalf("%q not found in %v", v, s)
	return -1
}
