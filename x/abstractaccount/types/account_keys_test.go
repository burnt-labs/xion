package types_test

import (
	"bytes"
	"testing"

	"github.com/cloudflare/circl/sign/mldsa/mldsa87"
	"github.com/stretchr/testify/require"

	"github.com/cosmos/cosmos-sdk/crypto/keys/mldsa65"
	"github.com/cosmos/cosmos-sdk/crypto/keys/multisig"
	"github.com/cosmos/cosmos-sdk/crypto/keys/secp256k1"
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	multisigtypes "github.com/cosmos/cosmos-sdk/crypto/types/multisig"
	sdk "github.com/cosmos/cosmos-sdk/types"
	txsigning "github.com/cosmos/cosmos-sdk/types/tx/signing"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

func fakeKey(scheme types.KeyScheme, fill byte) types.AccountKey {
	size := 1952
	if scheme == types.KEY_SCHEME_ML_DSA_87 {
		size = 2592
	}
	return types.AccountKey{Scheme: scheme, Key: bytes.Repeat([]byte{fill}, size)}
}

const (
	scheme65 = types.KEY_SCHEME_ML_DSA_65
	scheme87 = types.KEY_SCHEME_ML_DSA_87
)

func TestAccountKeysValidate(t *testing.T) {
	addr := sdk.AccAddress("account-with-pq-keys").String()
	eight := make([]types.AccountKey, types.MaxAccountKeys+1)
	for i := range eight {
		eight[i] = fakeKey(scheme65, byte(i+1))
	}
	valid := func() types.AccountKeys {
		return types.AccountKeys{Address: addr, Threshold: 2, Keys: []types.AccountKey{fakeKey(scheme65, 1), fakeKey(scheme87, 2)}}
	}
	require.NoError(t, valid().Validate())
	require.NoError(t, types.AccountKeys{Address: addr, Threshold: 7, Keys: eight[:7]}.Validate())

	for name, mutate := range map[string]func(*types.AccountKeys){
		"bad address":          func(a *types.AccountKeys) { a.Address = "xion1nope" },
		"upper-case address":   func(a *types.AccountKeys) { a.Address = string(bytes.ToUpper([]byte(a.Address))) },
		"no keys":              func(a *types.AccountKeys) { a.Keys = nil },
		"too many keys":        func(a *types.AccountKeys) { a.Keys = eight },
		"zero threshold":       func(a *types.AccountKeys) { a.Threshold = 0 },
		"threshold above keys": func(a *types.AccountKeys) { a.Threshold = 3 },
		"unspecified scheme":   func(a *types.AccountKeys) { a.Keys[0].Scheme = 0 },
		"unknown scheme":       func(a *types.AccountKeys) { a.Keys[0].Scheme = 3 },
		"65 key labelled 87":   func(a *types.AccountKeys) { a.Keys[0].Scheme = scheme87 },
		"87 key labelled 65":   func(a *types.AccountKeys) { a.Keys[1].Scheme = scheme65 },
		"one byte short":       func(a *types.AccountKeys) { a.Keys[0].Key = a.Keys[0].Key[1:] },
		"the same key twice":   func(a *types.AccountKeys) { a.Keys[1] = a.Keys[0] },
	} {
		t.Run(name, func(t *testing.T) {
			keys := valid()
			mutate(&keys)
			require.ErrorIs(t, keys.Validate(), types.ErrInvalidAccountKeys)
			msg := types.MsgSetAccountKeys{Address: keys.Address, Threshold: keys.Threshold, Keys: keys.Keys, Proofs: make([][]byte, len(keys.Keys))}
			require.ErrorIs(t, msg.ValidateBasic(), types.ErrInvalidAccountKeys)
			genesis := types.DefaultGenesisState()
			genesis.AccountKeys = []types.AccountKeys{keys}
			require.Error(t, genesis.Validate())
		})
	}

	genesis := types.DefaultGenesisState()
	genesis.AccountKeys = []types.AccountKeys{valid()}
	require.NoError(t, genesis.Validate())
	genesis.AccountKeys = append(genesis.AccountKeys, valid())
	require.ErrorIs(t, genesis.Validate(), types.ErrInvalidAccountKeys)
}

func TestAccountKeysMatches(t *testing.T) {
	const direct = txsigning.SignMode_SIGN_MODE_DIRECT
	single := func(size int, mode txsigning.SignMode) *txsigning.SingleSignatureData {
		return &txsigning.SingleSignatureData{SignMode: mode, Signature: make([]byte, size)}
	}
	multi := func(n int, set []int, sizes ...int) *txsigning.MultiSignatureData {
		data := multisigtypes.NewMultisig(n)
		for _, i := range set {
			data.BitArray.SetIndex(i, true)
		}
		for _, size := range sizes {
			data.Signatures = append(data.Signatures, single(size, direct))
		}
		return data
	}
	key65 := types.AccountKeys{Threshold: 1, Keys: []types.AccountKey{fakeKey(scheme65, 1)}}
	key87 := types.AccountKeys{Threshold: 1, Keys: []types.AccountKey{fakeKey(scheme87, 1)}}
	mixed := types.AccountKeys{Threshold: 2, Keys: []types.AccountKey{fakeKey(scheme65, 1), fakeKey(scheme87, 2), fakeKey(scheme65, 3)}}

	require.True(t, key65.Matches(single(3309, direct)))
	require.True(t, key65.Matches(single(3309, txsigning.SignMode_SIGN_MODE_LEGACY_AMINO_JSON)))
	require.True(t, key87.Matches(single(4627, direct)))
	require.True(t, mixed.Matches(multi(3, []int{0, 1}, 3309, 4627)))
	require.True(t, mixed.Matches(multi(3, []int{0, 2}, 3309, 3309)))

	require.False(t, key65.Matches(single(4627, direct)))
	require.False(t, key87.Matches(single(3309, direct)))
	require.False(t, key65.Matches(single(64, direct)))
	require.False(t, key65.Matches(single(3309, txsigning.SignMode_SIGN_MODE_DIRECT_AUX)))
	require.False(t, key65.Matches(multi(1, []int{0}, 3309)))
	require.False(t, key65.Matches(nil))
	require.False(t, mixed.Matches(single(3309, direct)))
	require.False(t, mixed.Matches(multi(3, []int{0, 1}, 4627, 3309)), "sizes in the wrong order")
	require.False(t, mixed.Matches(multi(3, []int{0, 1}, 3309)), "a set bit without a signature")
	require.False(t, mixed.Matches(multi(3, []int{0}, 3309, 4627)), "a signature without a set bit")
	require.False(t, mixed.Matches(multi(4, []int{0, 1}, 3309, 4627)), "the wrong number of members")
	require.False(t, mixed.Matches(multi(3, nil)))
	require.False(t, mixed.Matches(&txsigning.MultiSignatureData{}))

	require.True(t, types.MayBeAccountKeySignature(multi(3, []int{0, 1}, 64, 4627)))
	require.False(t, types.MayBeAccountKeySignature(multi(3, []int{0, 1}, 64, 64)))
	require.False(t, types.MayBeAccountKeySignature(single(64, direct)))
	require.False(t, types.MayBeAccountKeySignature(nil))
}

func TestHoldsMLDSAKey(t *testing.T) {
	priv, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	classical := secp256k1.GenPrivKey().PubKey()
	inner := multisig.NewLegacyAminoPubKey(1, []cryptotypes.PubKey{classical, priv.PubKey()})

	require.True(t, types.HoldsMLDSAKey(priv.PubKey()))
	require.True(t, types.HoldsMLDSAKey(inner))
	require.True(t, types.HoldsMLDSAKey(multisig.NewLegacyAminoPubKey(1, []cryptotypes.PubKey{classical, inner})))
	require.False(t, types.HoldsMLDSAKey(classical))
	require.False(t, types.HoldsMLDSAKey(multisig.NewLegacyAminoPubKey(1, []cryptotypes.PubKey{classical})))
	require.False(t, types.HoldsMLDSAKey(nil))
}

func TestMlDsa87PubKey(t *testing.T) {
	a := &types.MlDsa87PubKey{Key: fakeKey(scheme87, 1).Key}
	b := &types.MlDsa87PubKey{Key: fakeKey(scheme87, 2).Key}
	require.True(t, a.Equals(&types.MlDsa87PubKey{Key: bytes.Clone(a.Key)}))
	require.False(t, a.Equals(b))
	require.False(t, a.Equals(nil))
	require.False(t, a.Equals(&mldsa65.PubKey{Key: a.Key}))
	require.Len(t, a.Address(), 20)
	require.Equal(t, "ml_dsa_87", a.Type())
	require.Contains(t, a.String(), "PubKeyMlDsa87{0101")
}

// TestAccountKeysProofBytes pins the encoding that outside signers build.
func TestAccountKeysProofBytes(t *testing.T) {
	got := types.AccountKeysProofBytes("chain-1", types.AccountKeys{
		Address: "xion1abc", Threshold: 2,
		Keys: []types.AccountKey{{Scheme: scheme65, Key: []byte{0xAA, 0xBB}}, {Scheme: scheme87, Key: []byte{0xCC}}},
	})
	want := "abstractaccount.v1.MsgSetAccountKeys" +
		"\x00\x00\x00\x07chain-1" +
		"\x00\x00\x00\x08xion1abc" +
		"\x00\x00\x00\x02" +
		"\x00\x00\x00\x01" + "\x00\x00\x00\x02\xaa\xbb" +
		"\x00\x00\x00\x02" + "\x00\x00\x00\x01\xcc"
	require.Equal(t, []byte(want), got)
}

// signingKey is a registered key with the function that signs with it.
type signingKey struct {
	types.AccountKey
	sign func(msg []byte) []byte
}

func newSigningKey65(t *testing.T) signingKey {
	t.Helper()
	priv, err := mldsa65.GenPrivKey()
	require.NoError(t, err)
	return signingKey{types.AccountKey{Scheme: scheme65, Key: priv.PubKey().Bytes()}, func(msg []byte) []byte {
		sig, err := priv.Sign(msg)
		require.NoError(t, err)
		return sig
	}}
}

func newSigningKey87(t *testing.T) signingKey {
	t.Helper()
	pub, priv, err := mldsa87.GenerateKey(nil)
	require.NoError(t, err)
	return signingKey{types.AccountKey{Scheme: scheme87, Key: pub.Bytes()}, func(msg []byte) []byte {
		sig := make([]byte, mldsa87.SignatureSize)
		require.NoError(t, mldsa87.SignTo(priv, msg, nil, false, sig))
		return sig
	}}
}

func TestAccountKeysPubKey(t *testing.T) {
	msg := []byte("sign bytes")
	key65, key87 := newSigningKey65(t), newSigningKey87(t)

	for name, key := range map[string]signingKey{"ML-DSA-65": key65, "ML-DSA-87": key87} {
		t.Run(name, func(t *testing.T) {
			pk := types.AccountKeys{Threshold: 1, Keys: []types.AccountKey{key.AccountKey}}.PubKey()
			require.Equal(t, key.Key, pk.Bytes())
			sig := key.sign(msg)
			require.True(t, pk.VerifySignature(msg, sig))
			require.False(t, pk.VerifySignature([]byte("other bytes"), sig))
			sig[0] ^= 1
			require.False(t, pk.VerifySignature(msg, sig))
		})
	}

	threshold, ok := types.AccountKeys{Threshold: 2, Keys: []types.AccountKey{key65.AccountKey, key87.AccountKey, fakeKey(scheme65, 3)}}.PubKey().(multisigtypes.PubKey)
	require.True(t, ok)
	require.Equal(t, uint(2), threshold.GetThreshold())
	members := threshold.GetPubKeys()
	require.Len(t, members, 3)
	require.IsType(t, &mldsa65.PubKey{}, members[0])
	require.IsType(t, &types.MlDsa87PubKey{}, members[1])
	require.Equal(t, key87.Key, members[1].Bytes(), "members keep their registered order")
}

func TestMsgSetAccountKeysVerifyProofs(t *testing.T) {
	const chainID = "chain-1"
	addr := sdk.AccAddress("account-with-pq-keys")
	key65, key87 := newSigningKey65(t), newSigningKey87(t)

	signed := func(chainID string) *types.MsgSetAccountKeys {
		msg := &types.MsgSetAccountKeys{Address: addr.String(), Threshold: 2, Keys: []types.AccountKey{key65.AccountKey, key87.AccountKey}}
		toSign := types.AccountKeysProofBytes(chainID, msg.AccountKeys())
		msg.Proofs = [][]byte{key65.sign(toSign), key87.sign(toSign)}
		return msg
	}
	require.Equal(t, []sdk.AccAddress{addr}, signed(chainID).GetSigners())

	for name, tc := range map[string]struct {
		msg    *types.MsgSetAccountKeys
		mutate func(*types.MsgSetAccountKeys)
		err    error
		checks uint64 // proofs paid for
	}{
		"every key signed":         {signed(chainID), func(*types.MsgSetAccountKeys) {}, nil, 2},
		"signed for another chain": {signed("chain-2"), func(*types.MsgSetAccountKeys) {}, types.ErrAccountKeyProof, 1},
		"another account": {signed(chainID), func(m *types.MsgSetAccountKeys) {
			m.Address = sdk.AccAddress("another-account_____").String()
		}, types.ErrAccountKeyProof, 1},
		"another threshold": {signed(chainID), func(m *types.MsgSetAccountKeys) { m.Threshold = 1 }, types.ErrAccountKeyProof, 1},
		"keys in another order": {signed(chainID), func(m *types.MsgSetAccountKeys) {
			m.Keys[0], m.Keys[1] = m.Keys[1], m.Keys[0]
			m.Proofs[0], m.Proofs[1] = m.Proofs[1], m.Proofs[0]
		}, types.ErrAccountKeyProof, 1},
		"the last proof is bad": {signed(chainID), func(m *types.MsgSetAccountKeys) { m.Proofs[1][0] ^= 1 }, types.ErrAccountKeyProof, 2},
		"a proof is missing":    {signed(chainID), func(m *types.MsgSetAccountKeys) { m.Proofs = m.Proofs[:1] }, types.ErrAccountKeyProof, 0},
		"invalid keys":          {signed(chainID), func(m *types.MsgSetAccountKeys) { m.Threshold = 3 }, types.ErrInvalidAccountKeys, 0},
	} {
		t.Run(name, func(t *testing.T) {
			tc.mutate(tc.msg)
			var gas uint64
			err := tc.msg.VerifyProofs(chainID, func(cost uint64) { gas += cost })
			if tc.err == nil {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, tc.err)
			}
			require.Equal(t, tc.checks*types.AccountKeyProofGas, gas)
		})
	}
}

func TestAccountKeysKey(t *testing.T) {
	addr := []byte{1, 2, 3}
	require.Equal(t, []byte{0x0A, 1, 2, 3}, types.AccountKeysKey(addr))
	require.Equal(t, []byte{0x0A}, types.KeyAccountKeysPrefix, "building a key leaves the prefix alone")
}

func TestAccountKeysConstants(t *testing.T) {
	require.Equal(t, 7, types.MaxAccountKeys)
	require.Equal(t, uint64(1000), types.AccountKeyProofGas)
}

func TestAccountKeysValidateRejects(t *testing.T) {
	addr := sdk.AccAddress("account-with-pq-keys").String()
	a, b := fakeKey(scheme65, 1), fakeKey(scheme65, 2)
	for name, keys := range map[string]types.AccountKeys{
		"unspecified scheme, empty key": {Address: addr, Threshold: 1, Keys: []types.AccountKey{{}}},
		"unknown scheme, empty key":     {Address: addr, Threshold: 1, Keys: []types.AccountKey{{Scheme: 3}}},
		"empty address":                 {Threshold: 1, Keys: []types.AccountKey{a}},
		"same key, not next to it":      {Address: addr, Threshold: 2, Keys: []types.AccountKey{a, b, a}},
	} {
		t.Run(name, func(t *testing.T) { require.ErrorIs(t, keys.Validate(), types.ErrInvalidAccountKeys) })
	}
}

// Nesting too deep to inspect counts as holding an ML-DSA key.
func TestHoldsMLDSAKeyTooDeep(t *testing.T) {
	var pk cryptotypes.PubKey = secp256k1.GenPrivKey().PubKey()
	for range 9 {
		pk = multisig.NewLegacyAminoPubKey(1, []cryptotypes.PubKey{pk})
	}
	require.True(t, types.HoldsMLDSAKey(pk))
}
