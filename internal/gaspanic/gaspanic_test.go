package gaspanic_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"

	"github.com/burnt-labs/xion/internal/gaspanic"
)

func TestIsGasPanic(t *testing.T) {
	cases := []struct {
		name string
		r    any
		want bool
	}{
		{"out of gas value", storetypes.ErrorOutOfGas{Descriptor: "read"}, true},
		{"out of gas pointer", &storetypes.ErrorOutOfGas{Descriptor: "read"}, true},
		{"gas overflow value", storetypes.ErrorGasOverflow{Descriptor: "read"}, true},
		{"gas overflow pointer", &storetypes.ErrorGasOverflow{Descriptor: "read"}, true},
		{"nil out of gas pointer", (*storetypes.ErrorOutOfGas)(nil), false},
		{"nil gas overflow pointer", (*storetypes.ErrorGasOverflow)(nil), false},
		{"negative gas consumed", storetypes.ErrorNegativeGasConsumed{Descriptor: "refund"}, false},
		{"string", "index out of range", false},
		{"error", errors.New("boom"), false},
		{"nil", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, gaspanic.IsGasPanic(tc.r))
		})
	}
}

// recoverWith runs f under a recover block that uses Rethrow and converts
// any other panic into an error, the way the query handlers do.
func recoverWith(f func()) (err error) {
	defer func() {
		if r := recover(); r != nil {
			gaspanic.Rethrow(r)
			err = errors.New("recovered")
		}
	}()
	f()
	return nil
}

func TestRethrowGasMeterPanics(t *testing.T) {
	t.Run("out of gas from the meter", func(t *testing.T) {
		meter := storetypes.NewGasMeter(10)
		require.PanicsWithValue(t, storetypes.ErrorOutOfGas{Descriptor: "read"}, func() {
			_ = recoverWith(func() { meter.ConsumeGas(11, "read") })
		})
	})

	t.Run("gas overflow from the meter", func(t *testing.T) {
		meter := storetypes.NewInfiniteGasMeter()
		meter.ConsumeGas(1, "first")
		require.PanicsWithValue(t, storetypes.ErrorGasOverflow{Descriptor: "second"}, func() {
			_ = recoverWith(func() { meter.ConsumeGas(^uint64(0), "second") })
		})
	})

	t.Run("out of gas pointer", func(t *testing.T) {
		p := &storetypes.ErrorOutOfGas{Descriptor: "read"}
		require.PanicsWithValue(t, p, func() {
			_ = recoverWith(func() { panic(p) })
		})
	})

	t.Run("gas overflow pointer", func(t *testing.T) {
		p := &storetypes.ErrorGasOverflow{Descriptor: "read"}
		require.PanicsWithValue(t, p, func() {
			_ = recoverWith(func() { panic(p) })
		})
	})
}

func TestRethrowLeavesOtherPanics(t *testing.T) {
	for _, r := range []any{
		"index out of range",
		errors.New("boom"),
		storetypes.ErrorNegativeGasConsumed{Descriptor: "refund"},
	} {
		var err error
		require.NotPanics(t, func() {
			err = recoverWith(func() { panic(r) })
		})
		require.EqualError(t, err, "recovered")
	}

	require.NotPanics(t, func() { gaspanic.Rethrow(nil) })
}
