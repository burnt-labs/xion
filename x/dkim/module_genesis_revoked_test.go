package module_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/log/v2"

	sdkruntime "github.com/cosmos/cosmos-sdk/runtime"
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	"github.com/cosmos/cosmos-sdk/testutil"
	moduletestutil "github.com/cosmos/cosmos-sdk/types/module/testutil"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"

	dkimmodule "github.com/burnt-labs/xion/x/dkim"
	"github.com/burnt-labs/xion/x/dkim/keeper"
	"github.com/burnt-labs/xion/x/dkim/types"
	zkkeeper "github.com/burnt-labs/xion/x/zk/keeper"
)

// InitGenesis stores every revoked entry in the canonical hash form: a hash
// entry as given, a legacy DER entry as the hash of its key. An entry that is
// neither stops the chain from starting.
func TestAppModule_InitGenesisRevokedEntries(t *testing.T) {
	encCfg := moduletestutil.MakeTestEncodingConfig()
	govModAddr := authtypes.NewModuleAddress(govtypes.ModuleName).String()

	newModule := func(t *testing.T) (*dkimmodule.AppModule, keeper.Keeper, testutil.TestContext) {
		key := storetypes.NewKVStoreKey(types.ModuleName)
		testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test"))
		storeService := sdkruntime.NewKVStoreService(key)
		logger := log.NewTestLogger(t)
		k := keeper.NewKeeper(encCfg.Codec, storeService, logger, govModAddr, zkkeeper.NewKeeper(encCfg.Codec, storeService, logger, govModAddr))
		return dkimmodule.NewAppModule(encCfg.Codec, k), k, testCtx
	}

	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	pkcs1 := x509.MarshalPKCS1PublicKey(&priv.PublicKey)
	sum := sha256.Sum256(pkcs1)
	hashEntry := base64.StdEncoding.EncodeToString(sum[:])
	legacyEntry := base64.StdEncoding.EncodeToString(pkcs1)

	t.Run("hash and legacy entries are stored as the hash", func(t *testing.T) {
		for name, entry := range map[string]string{"hash": hashEntry, "legacy": legacyEntry} {
			appModule, k, testCtx := newModule(t)
			genesis := encCfg.Codec.MustMarshalJSON(&types.GenesisState{Params: types.DefaultParams(), RevokedPubkeys: []string{entry}})
			require.NotPanics(t, func() { appModule.InitGenesis(testCtx.Ctx, encCfg.Codec, genesis) }, name)

			var stored []string
			require.NoError(t, k.RevokedKeys.Walk(testCtx.Ctx, nil, func(key string, _ bool) (bool, error) {
				stored = append(stored, key)
				return false, nil
			}))
			require.Equal(t, []string{hashEntry}, stored, name)
		}
	})

	t.Run("an entry that is neither panics", func(t *testing.T) {
		appModule, _, testCtx := newModule(t)
		genesis := encCfg.Codec.MustMarshalJSON(&types.GenesisState{
			Params:         types.DefaultParams(),
			RevokedPubkeys: []string{base64.StdEncoding.EncodeToString([]byte("not a key"))},
		})
		require.Panics(t, func() { appModule.InitGenesis(testCtx.Ctx, encCfg.Codec, genesis) })
	})
}
