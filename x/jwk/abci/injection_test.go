package abci_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	sdk "github.com/cosmos/cosmos-sdk/types"
	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"
	banktypes "github.com/cosmos/cosmos-sdk/x/bank/types"

	jwkabci "github.com/burnt-labs/xion/x/jwk/abci"
	"github.com/burnt-labs/xion/x/jwk/types"
)

func TestInjectionCodec(t *testing.T) {
	inj := &types.JWKSInjection{
		ExtendedCommitInfo: []byte{1, 2, 3},
		Updates:            []types.TrackedSetUpdate{{IssuerId: "test", SetHash: make([]byte, 32), CanonicalJwks: []byte(`{"keys":[]}`)}},
	}
	blob, err := jwkabci.EncodeInjection(inj)
	require.NoError(t, err)
	require.True(t, jwkabci.HasInjectionPrefix(blob))

	got, ok, err := jwkabci.DecodeInjection(blob)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, inj, got)

	_, err = jwkabci.EncodeInjection(nil)
	require.Error(t, err)

	_, ok, err = jwkabci.DecodeInjection(append(append([]byte(nil), jwkabci.InjectionPrefix...), 0xff))
	require.True(t, ok)
	require.Error(t, err)

	// A real transaction is never taken for an injection.
	enc := moduletestutil.MakeTestEncodingConfig()
	builder := enc.TxConfig.NewTxBuilder()
	require.NoError(t, builder.SetMsgs(&banktypes.MsgSend{FromAddress: "a", ToAddress: "b", Amount: sdk.NewCoins(sdk.NewInt64Coin("stake", 1))}))
	txBz, err := enc.TxConfig.TxEncoder()(builder.GetTx())
	require.NoError(t, err)
	require.False(t, jwkabci.HasInjectionPrefix(txBz))
	_, ok, err = jwkabci.DecodeInjection(txBz)
	require.NoError(t, err)
	require.False(t, ok)

	// The SDK tx decoder rejects the blob, so FinalizeBlock skips it.
	_, err = enc.TxConfig.TxDecoder()(blob)
	require.Error(t, err)
	_, err = enc.TxConfig.TxDecoder()(jwkabci.InjectionPrefix)
	require.Error(t, err)
}
