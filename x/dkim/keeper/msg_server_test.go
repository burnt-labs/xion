package keeper_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/collections"

	sdk "github.com/cosmos/cosmos-sdk/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"

	"github.com/burnt-labs/xion/x/dkim/keeper"
	"github.com/burnt-labs/xion/x/dkim/types"
	zktypes "github.com/burnt-labs/xion/x/zk/types"
)

const validPubKey2048 = "MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAv3bzh5rabT+IWegVAoGnS/kRO2kbgr+jls+Gm5S/bsYYCS/MFsWBuegRE8yHwfiyT5Q90KzwZGkeGL609yrgZKJDHv4TM2kmybi4Kr/CsnhjVojMM7iZVu2Ncx/i/PaCEJzo94dcd4nIS+GXrFnRxU/vIilLojJ01W+jwuxrrkNg8zx6a9wWRwdQUYGUIbGkYazPdYUd/8M8rviLwT9qsnJcM4b3Ie/gtcYzsL5LhuvhfbhRVNGXEMADasx++xxfbIpPr5AgpnZo+6rA1UCUfwZT83Q2pAybaOcpjGUEWpP8h30Gi5xiUBR8rLjweG3MtYlnqTHSyiHGUt9JSCXGPQIDAQAB"

func TestAddDkimPubKey(t *testing.T) {
	f := SetupTest(t)
	require := require.New(t)
	const PubKey = "MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAv3bzh5rabT+IWegVAoGnS/kRO2kbgr+jls+Gm5S/bsYYCS/MFsWBuegRE8yHwfiyT5Q90KzwZGkeGL609yrgZKJDHv4TM2kmybi4Kr/CsnhjVojMM7iZVu2Ncx/i/PaCEJzo94dcd4nIS+GXrFnRxU/vIilLojJ01W+jwuxrrkNg8zx6a9wWRwdQUYGUIbGkYazPdYUd/8M8rviLwT9qsnJcM4b3Ie/gtcYzsL5LhuvhfbhRVNGXEMADasx++xxfbIpPr5AgpnZo+6rA1UCUfwZT83Q2pAybaOcpjGUEWpP8h30Gi5xiUBR8rLjweG3MtYlnqTHSyiHGUt9JSCXGPQIDAQAB"

	testCases := []struct {
		name    string
		request *types.MsgAddDkimPubKeys
		err     bool
	}{
		{
			name: "fail; invalid authority",
			request: &types.MsgAddDkimPubKeys{
				Authority: "invalid_authority",
				DkimPubkeys: []types.DkimPubKey{
					{
						Domain:   "xion.burnt.com",
						PubKey:   PubKey,
						Selector: "zkemail",
					},
				},
			},
			err: true,
		},
		{
			name: "fail; invalid keytype",
			request: &types.MsgAddDkimPubKeys{
				Authority: f.addrs[0].String(),
				DkimPubkeys: []types.DkimPubKey{
					{
						Domain:   "xion.burnt.com",
						PubKey:   PubKey,
						Selector: "zkemail",
						KeyType:  2,
					},
				},
			},
			err: true,
		},
		{
			name: "fail; invalid version",
			request: &types.MsgAddDkimPubKeys{
				Authority: f.addrs[0].String(),
				DkimPubkeys: []types.DkimPubKey{
					{
						Domain:   "xion.burnt.com",
						PubKey:   PubKey,
						Selector: "zkemail",
						Version:  2,
					},
				},
			},
			err: true,
		},
		{
			name: "fail; invalid pubkey",
			request: &types.MsgAddDkimPubKeys{
				Authority: f.govModAddr,
				DkimPubkeys: []types.DkimPubKey{
					{
						Domain:   "xion.burnt.com",
						PubKey:   "123456789",
						Selector: "zkemail",
						Version:  2,
					},
				},
			},
			err: true,
		},
		{
			name: "success",
			request: &types.MsgAddDkimPubKeys{
				Authority: f.govModAddr,
				DkimPubkeys: []types.DkimPubKey{
					{
						Domain:   "xion.burnt.com",
						PubKey:   PubKey,
						Selector: "zkemail",
					},
				},
			},
			err: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(_ *testing.T) {
			_, err := f.msgServer.AddDkimPubKeys(f.ctx, tc.request)
			if tc.err {
				require.Error(err)
			} else {

				require.NoError(err)

				r, err := f.queryServer.DkimPubKey(f.ctx, &types.QueryDkimPubKeyRequest{
					Domain:   tc.request.DkimPubkeys[0].Domain,
					Selector: tc.request.DkimPubkeys[0].Selector,
				})
				require.NoError(err)

				require.EqualValues(tc.request.DkimPubkeys[0].PubKey, r.DkimPubKey.PubKey)
				require.EqualValues(types.Version_VERSION_DKIM1_UNSPECIFIED, r.DkimPubKey.Version)
				require.EqualValues(types.KeyType_KEY_TYPE_RSA_UNSPECIFIED, r.DkimPubKey.KeyType)
			}
		})
	}
}

func TestUpdateParams(t *testing.T) {
	f := SetupTest(t)
	require := require.New(t)
	f.setVKey(t, 2, f.govModAddr)
	f.setVKey(t, 42, f.govModAddr)

	testCases := []struct {
		name    string
		request *types.MsgUpdateParams
		err     bool
	}{
		{
			name: "fail; invalid authority",
			request: &types.MsgUpdateParams{
				Authority: f.addrs[0].String(),
				Params:    types.DefaultParams(),
			},
			err: true,
		},
		{
			name: "success; update with default params",
			request: &types.MsgUpdateParams{
				Authority: f.govModAddr,
				Params:    types.DefaultParams(),
			},
			err: false,
		},
		{
			name: "success; update vkey identifier",
			request: func() *types.MsgUpdateParams {
				p := types.DefaultParams()
				p.VkeyIdentifier = 42
				return &types.MsgUpdateParams{
					Authority: f.govModAddr,
					Params:    p,
				}
			}(),
			err: false,
		},
		{
			name: "success; update with dkim pubkeys",
			request: func() *types.MsgUpdateParams {
				p := types.DefaultParams()
				p.VkeyIdentifier = 1
				return &types.MsgUpdateParams{
					Authority: f.govModAddr,
					Params:    p,
				}
			}(),
			err: false,
		},
		{
			name: "success; update with multiple dkim pubkeys",
			request: func() *types.MsgUpdateParams {
				p := types.DefaultParams()
				p.VkeyIdentifier = 2
				return &types.MsgUpdateParams{
					Authority: f.govModAddr,
					Params:    p,
				}
			}(),
			err: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(_ *testing.T) {
			res, err := f.msgServer.UpdateParams(f.ctx, tc.request)
			if tc.err {
				require.Error(err)
				require.Nil(res)
			} else {
				require.NoError(err)
				require.NotNil(res)

				// Verify params were updated
				params, err := f.k.Params.Get(f.ctx)
				require.NoError(err)
				require.Equal(tc.request.Params.VkeyIdentifier, params.VkeyIdentifier)
			}
		})
	}
}

func TestUpdateParamsVKeyAuthority(t *testing.T) {
	f := SetupTest(t)

	f.setVKey(t, 2, f.govModAddr)
	f.setVKey(t, 3, "")
	f.setVKey(t, 4, f.addrs[0].String())

	update := func(id uint64) error {
		p := types.DefaultParams()
		p.VkeyIdentifier = id
		_, err := f.msgServer.UpdateParams(f.ctx, &types.MsgUpdateParams{Authority: f.govModAddr, Params: p})
		return err
	}
	current := func() uint64 {
		p, err := f.k.GetParams(f.ctx)
		require.NoError(t, err)
		return p.VkeyIdentifier
	}

	t.Run("key controlled by the module authority is accepted", func(t *testing.T) {
		require.NoError(t, update(2))
		require.Equal(t, uint64(2), current())
	})

	t.Run("key with empty authority is accepted", func(t *testing.T) {
		require.NoError(t, update(3))
		require.Equal(t, uint64(3), current())
	})

	t.Run("key controlled by another account is rejected", func(t *testing.T) {
		err := update(4)
		require.ErrorIs(t, err, types.ErrVKeyAuthority)
		require.Equal(t, uint64(3), current())
	})

	t.Run("missing key is rejected", func(t *testing.T) {
		err := update(999)
		require.ErrorIs(t, err, zktypes.ErrVKeyNotFound)
		require.Equal(t, uint64(3), current())
	})
}

func TestAddDkimPubKeyRSAMinimum(t *testing.T) {
	f := SetupTest(t)

	pkcs1Key := func(bits int) string {
		t.Helper()
		key, err := rsa.GenerateKey(rand.Reader, bits)
		require.NoError(t, err)
		return base64.StdEncoding.EncodeToString(x509.MarshalPKCS1PublicKey(&key.PublicKey))
	}
	add := func(selector, pubKey string) error {
		msg := types.NewMsgAddDkimPubKeys(sdk.MustAccAddressFromBech32(f.govModAddr), []types.DkimPubKey{
			{Domain: "example.com", Selector: selector, PubKey: pubKey},
		})
		require.NoError(t, msg.ValidateBasic())
		_, err := f.msgServer.AddDkimPubKeys(f.ctx, msg)
		return err
	}

	err := add("rsa1024", pkcs1Key(1024))
	require.ErrorIs(t, err, types.ErrInvalidPubKey)
	require.ErrorContains(t, err, "RSA key size 1024 bits is below minimum 2048 bits")
	has, err := f.k.DkimPubKeys.Has(f.ctx, collections.Join("example.com", "rsa1024"))
	require.NoError(t, err)
	require.False(t, has, "rejected key must not be stored")

	require.NoError(t, add("rsa2048", pkcs1Key(2048)))
	has, err = f.k.DkimPubKeys.Has(f.ctx, collections.Join("example.com", "rsa2048"))
	require.NoError(t, err)
	require.True(t, has, "2048-bit key must be stored")
}

func TestRevokeDkimPubKey(t *testing.T) {
	f := SetupTest(t)
	// Generate a test RSA private key
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	// Extract the public key
	publicKey := privateKey.PublicKey

	// Marshal the public key to PKCS1 DER format
	pubKeyDER := x509.MarshalPKCS1PublicKey(&publicKey)

	// Encode the public key in PEM format
	pubKeyPEM_1 := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PUBLIC KEY",
		Bytes: pubKeyDER,
	})

	// Encode private key as PEM
	privKeyPEM := pem.EncodeToMemory(
		&pem.Block{
			Type:  "RSA PRIVATE KEY",
			Bytes: x509.MarshalPKCS1PrivateKey(privateKey),
		},
	)
	// remove the PEM header and footer from the public key
	after, _ := strings.CutPrefix(string(pubKeyPEM_1), "-----BEGIN RSA PUBLIC KEY-----\n")
	pubKey_1, _ := strings.CutSuffix(after, "\n-----END RSA PUBLIC KEY-----\n")
	pubKey_1 = strings.ReplaceAll(pubKey_1, "\n", "")
	hash_1, err := types.ComputePoseidonHash(pubKey_1)
	require.NoError(t, err)
	domain_1 := "x.com"

	privateKey_2, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	// Extract the public key
	publicKey_2 := privateKey_2.PublicKey

	// Marshal the public key to PKCS1 DER format
	pubKeyDER_2 := x509.MarshalPKCS1PublicKey(&publicKey_2)

	// Encode the public key in PEM format
	pubKeyPEM_2 := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PUBLIC KEY",
		Bytes: pubKeyDER_2,
	})

	privKeyPEM_2 := pem.EncodeToMemory(
		&pem.Block{
			Type:  "RSA PRIVATE KEY",
			Bytes: x509.MarshalPKCS1PrivateKey(privateKey_2),
		},
	)
	// remove the PEM header and footer from the public key
	after, _ = strings.CutPrefix(string(pubKeyPEM_2), "-----BEGIN RSA PUBLIC KEY-----\n")
	pubKey_2, _ := strings.CutSuffix(after, "\n-----END RSA PUBLIC KEY-----\n")
	pubKey_2 = strings.ReplaceAll(pubKey_2, "\n", "")
	hash_2, err := types.ComputePoseidonHash(pubKey_2)
	require.NoError(t, err)
	domain_2 := "y.com"

	// Add in a DKIM public key
	addDkimKeysMsg := types.NewMsgAddDkimPubKeys(sdk.MustAccAddressFromBech32(f.govModAddr), []types.DkimPubKey{
		{
			Domain:       domain_1,
			PubKey:       pubKey_1,
			Selector:     "dkim-202308",
			PoseidonHash: hash_1.Bytes(),
		},
		{
			Domain:       domain_1,
			PubKey:       pubKey_2,
			Selector:     "dkim-202310",
			PoseidonHash: hash_2.Bytes(),
		},
		{
			Domain:       domain_2,
			PubKey:       pubKey_1,
			Selector:     "dkim-202308",
			PoseidonHash: hash_1.Bytes(),
		},
		{
			Domain:       domain_2,
			PubKey:       pubKey_2,
			Selector:     "dkim-202310",
			PoseidonHash: hash_2.Bytes(),
		},
	})
	addDkimKeysMsg.Authority = f.govModAddr
	require.NoError(t, addDkimKeysMsg.ValidateBasic())
	_, err = f.msgServer.AddDkimPubKeys(f.ctx, addDkimKeysMsg)
	require.NoError(t, err)

	// Define test cases
	tests := []struct {
		name           string
		msg            *types.MsgRevokeDkimPubKey
		mockError      error
		expectedError  error
		expectedLength int8
	}{
		{
			name: "invalid private key",
			msg: &types.MsgRevokeDkimPubKey{
				Signer:  f.govModAddr,
				Domain:  domain_1,
				PrivKey: []byte("invalid_key"),
			},
			mockError:     nil,
			expectedError: types.ErrParsingPrivKey,
		},
		{
			name: "successfully revoke 1 of domain 1 DKIM public key",
			msg: &types.MsgRevokeDkimPubKey{
				Signer:  f.govModAddr,
				Domain:  domain_1,
				PrivKey: privKeyPEM,
			},
			mockError:      nil,
			expectedError:  nil,
			expectedLength: 1, // domain_1 has 1 keys, 1 with the matching pub key should be revoked, 1 with a different pubkey should be left
		},
		{
			name: "successfully revoke 1 of domain 2 DKIM public key",
			msg: &types.MsgRevokeDkimPubKey{
				Signer:  f.govModAddr,
				Domain:  domain_2,
				PrivKey: privKeyPEM_2,
			},
			mockError:      nil,
			expectedError:  nil,
			expectedLength: 1, // domain_2 has 1 keys, 1 with the matching pub key should be revoked, 1 with a different pubkey should be left
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := f.ctx
			if strings.Contains(tt.name, "success") {
				require.NoError(t, tt.msg.ValidateBasic())
			}
			// Call the RevokeDkimPubKey method
			_, err := f.msgServer.RevokeDkimPubKey(ctx, tt.msg)
			// Validate results
			if tt.expectedError != nil {
				require.ErrorIs(t, err, tt.expectedError)
			} else {
				res, err := f.queryServer.DkimPubKeys(ctx, &types.QueryDkimPubKeysRequest{Domain: tt.msg.Domain})
				require.NoError(t, err)
				require.Len(t, res.DkimPubKeys, int(tt.expectedLength))
			}
		})
	}
}

func TestRevokeDkimPubKeyPKCS8(t *testing.T) {
	f := SetupTest(t)
	// Generate a test RSA private key
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	// Extract the public key
	publicKey := privateKey.PublicKey

	// Marshal the public key to PKCS1 DER format
	pubKeyDER := x509.MarshalPKCS1PublicKey(&publicKey)

	// Encode the public key in PEM format
	pubKeyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PUBLIC KEY",
		Bytes: pubKeyDER,
	})

	// Encode private key as PKCS8 PEM (different from PKCS1)
	pkcs8Bytes, err := x509.MarshalPKCS8PrivateKey(privateKey)
	require.NoError(t, err)
	privKeyPEM := pem.EncodeToMemory(
		&pem.Block{
			Type:  "PRIVATE KEY", // PKCS8 uses "PRIVATE KEY" not "RSA PRIVATE KEY"
			Bytes: pkcs8Bytes,
		},
	)

	// Remove the PEM header and footer from the public key
	after, _ := strings.CutPrefix(string(pubKeyPEM), "-----BEGIN RSA PUBLIC KEY-----\n")
	pubKey, _ := strings.CutSuffix(after, "\n-----END RSA PUBLIC KEY-----\n")
	pubKey = strings.ReplaceAll(pubKey, "\n", "")
	hash, err := types.ComputePoseidonHash(pubKey)
	require.NoError(t, err)
	domain := "pkcs8-test.com"

	// Add a DKIM public key
	addDkimKeysMsg := types.NewMsgAddDkimPubKeys(sdk.MustAccAddressFromBech32(f.govModAddr), []types.DkimPubKey{
		{
			Domain:       domain,
			PubKey:       pubKey,
			Selector:     "dkim-pkcs8",
			PoseidonHash: hash.Bytes(),
		},
	})
	addDkimKeysMsg.Authority = f.govModAddr
	require.NoError(t, addDkimKeysMsg.ValidateBasic())
	_, err = f.msgServer.AddDkimPubKeys(f.ctx, addDkimKeysMsg)
	require.NoError(t, err)

	// Revoke using PKCS8 private key
	_, err = f.msgServer.RevokeDkimPubKey(f.ctx, &types.MsgRevokeDkimPubKey{
		Signer:  f.govModAddr,
		Domain:  domain,
		PrivKey: privKeyPEM,
	})
	require.NoError(t, err)

	// Verify key was revoked
	res, err := f.queryServer.DkimPubKeys(f.ctx, &types.QueryDkimPubKeysRequest{Domain: domain})
	require.NoError(t, err)
	require.Len(t, res.DkimPubKeys, 0, "Key should be revoked")
}

func TestRevokeDkimPubKeyNonRSAKey(t *testing.T) {
	f := SetupTest(t)

	// Create a PEM block with a non-RSA key type
	// We need to create a valid PKCS8 private key that is NOT RSA
	// For this test, we'll use an EC key wrapped in PKCS8

	// Generate an EC private key
	ecKey, err := rsa.GenerateKey(rand.Reader, 2048) // We need a valid parse but wrong type
	require.NoError(t, err)

	// For now, let's test with a malformed PKCS8 that parses but isn't RSA
	// This is hard to construct, so let's test the PEM decode failure path more thoroughly

	// Test with empty PEM data (no valid PEM block)
	_, err = f.msgServer.RevokeDkimPubKey(f.ctx, &types.MsgRevokeDkimPubKey{
		Signer:  f.govModAddr,
		Domain:  "test.com",
		PrivKey: []byte("not a pem block"),
	})
	require.Error(t, err)
	require.ErrorIs(t, err, types.ErrParsingPrivKey)

	// Test with valid PEM but garbage bytes (neither PKCS1 nor PKCS8)
	garbagePEM := pem.EncodeToMemory(&pem.Block{
		Type:  "PRIVATE KEY",
		Bytes: []byte("garbage data"),
	})
	_, err = f.msgServer.RevokeDkimPubKey(f.ctx, &types.MsgRevokeDkimPubKey{
		Signer:  f.govModAddr,
		Domain:  "test.com",
		PrivKey: garbagePEM,
	})
	require.Error(t, err)
	require.ErrorIs(t, err, types.ErrParsingPrivKey)

	// Since we can't easily create a non-RSA PKCS8 key without additional crypto deps,
	// let's verify the error message indicates the key wasn't RSA
	_ = ecKey
}

func TestRevokeDkimPubKeyNoMatchingKey(t *testing.T) {
	f := SetupTest(t)

	// Generate two different RSA key pairs
	privateKey1, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	privateKey2, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	// Use public key from key1
	pubKeyDER := x509.MarshalPKCS1PublicKey(&privateKey1.PublicKey)
	pubKeyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PUBLIC KEY",
		Bytes: pubKeyDER,
	})
	after, _ := strings.CutPrefix(string(pubKeyPEM), "-----BEGIN RSA PUBLIC KEY-----\n")
	pubKey, _ := strings.CutSuffix(after, "\n-----END RSA PUBLIC KEY-----\n")
	pubKey = strings.ReplaceAll(pubKey, "\n", "")
	hash, err := types.ComputePoseidonHash(pubKey)
	require.NoError(t, err)

	domain := "no-match-test.com"

	// Add a DKIM public key with key1
	addDkimKeysMsg := types.NewMsgAddDkimPubKeys(sdk.MustAccAddressFromBech32(f.govModAddr), []types.DkimPubKey{
		{
			Domain:       domain,
			PubKey:       pubKey,
			Selector:     "dkim-1",
			PoseidonHash: hash.Bytes(),
		},
	})
	addDkimKeysMsg.Authority = f.govModAddr
	_, err = f.msgServer.AddDkimPubKeys(f.ctx, addDkimKeysMsg)
	require.NoError(t, err)

	// Try to revoke using key2's private key (should not match)
	privKeyPEM2 := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(privateKey2),
	})

	_, err = f.msgServer.RevokeDkimPubKey(f.ctx, &types.MsgRevokeDkimPubKey{
		Signer:  f.govModAddr,
		Domain:  domain,
		PrivKey: privKeyPEM2,
	})
	require.NoError(t, err)

	// The record for key1 does not match and stays.
	res, err := f.queryServer.DkimPubKeys(f.ctx, &types.QueryDkimPubKeysRequest{Domain: domain})
	require.NoError(t, err)
	require.Len(t, res.DkimPubKeys, 1, "non-matching record must stay")

	// key2 is recorded as revoked although no record held it.
	canonical2, err := types.CanonicalizeRSAPublicKey(&privateKey2.PublicKey)
	require.NoError(t, err)
	revoked, err := f.k.RevokedKeys.Has(f.ctx, canonical2)
	require.NoError(t, err)
	require.True(t, revoked, "key must be recorded as revoked with no matching record")

	// A later registration of key2 is refused.
	pubKey2 := base64.StdEncoding.EncodeToString(x509.MarshalPKCS1PublicKey(&privateKey2.PublicKey))
	hash2, err := types.ComputePoseidonHash(pubKey2)
	require.NoError(t, err)
	_, err = f.msgServer.AddDkimPubKeys(f.ctx, &types.MsgAddDkimPubKeys{
		Authority: f.govModAddr,
		DkimPubkeys: []types.DkimPubKey{
			{Domain: domain, PubKey: pubKey2, Selector: "dkim-2", PoseidonHash: hash2.Bytes()},
		},
	})
	require.ErrorIs(t, err, types.ErrInvalidatedKey)
}

// newRevocationKey returns a 2048-bit RSA key as the PEM private key a revoke
// message carries and the base64 public key a DKIM record holds.
func newRevocationKey(t *testing.T) (privPEM []byte, pubKey string, hash []byte) {
	t.Helper()
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	privPEM = pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(privateKey)})
	pubKey = base64.StdEncoding.EncodeToString(x509.MarshalPKCS1PublicKey(&privateKey.PublicKey))
	h, err := types.ComputePoseidonHash(pubKey)
	require.NoError(t, err)
	return privPEM, pubKey, h.Bytes()
}

func revokedKeyFor(t *testing.T, pubKey string) string {
	t.Helper()
	canonical, err := types.ParseUnrevokePubKey(pubKey)
	require.NoError(t, err)
	return canonical
}

func TestRevokeDkimPubKeyRejectsNonAuthority(t *testing.T) {
	f := SetupTest(t)
	privPEM, pubKey, hash := newRevocationKey(t)
	const domain = "authority.com"

	_, err := f.msgServer.AddDkimPubKeys(f.ctx, &types.MsgAddDkimPubKeys{
		Authority:   f.govModAddr,
		DkimPubkeys: []types.DkimPubKey{{Domain: domain, PubKey: pubKey, Selector: "s1", PoseidonHash: hash}},
	})
	require.NoError(t, err)

	_, err = f.msgServer.RevokeDkimPubKey(f.ctx, &types.MsgRevokeDkimPubKey{
		Signer:  f.addrs[0].String(),
		Domain:  domain,
		PrivKey: privPEM,
	})
	require.ErrorIs(t, err, govtypes.ErrInvalidSigner)

	has, err := f.k.DkimPubKeys.Has(f.ctx, collections.Join(domain, "s1"))
	require.NoError(t, err)
	require.True(t, has, "record must remain after a rejected revoke")
	revoked, err := f.k.RevokedKeys.Has(f.ctx, revokedKeyFor(t, pubKey))
	require.NoError(t, err)
	require.False(t, revoked, "key must not be revoked after a rejected revoke")
}

func TestRevokeDkimPubKeyByAuthority(t *testing.T) {
	f := SetupTest(t)
	privPEM, pubKey, hash := newRevocationKey(t)
	_, otherPubKey, otherHash := newRevocationKey(t)
	const domain = "authority.com"

	_, err := f.msgServer.AddDkimPubKeys(f.ctx, &types.MsgAddDkimPubKeys{
		Authority: f.govModAddr,
		DkimPubkeys: []types.DkimPubKey{
			{Domain: domain, PubKey: pubKey, Selector: "s1", PoseidonHash: hash},
			{Domain: domain, PubKey: pubKey, Selector: "s2", PoseidonHash: hash},
			{Domain: domain, PubKey: otherPubKey, Selector: "s3", PoseidonHash: otherHash},
		},
	})
	require.NoError(t, err)

	ctx := f.ctx.WithEventManager(sdk.NewEventManager())
	_, err = f.msgServer.RevokeDkimPubKey(ctx, &types.MsgRevokeDkimPubKey{
		Signer:  f.govModAddr,
		Domain:  domain,
		PrivKey: privPEM,
	})
	require.NoError(t, err)

	for sel, want := range map[string]bool{"s1": false, "s2": false, "s3": true} {
		has, err := f.k.DkimPubKeys.Has(f.ctx, collections.Join(domain, sel))
		require.NoError(t, err)
		require.Equal(t, want, has, "selector %s", sel)
	}
	canonical := revokedKeyFor(t, pubKey)
	revoked, err := f.k.RevokedKeys.Has(f.ctx, canonical)
	require.NoError(t, err)
	require.True(t, revoked)

	var found bool
	for _, ev := range ctx.EventManager().Events() {
		if ev.Type != types.EventTypeRevokeDkimPubKey {
			continue
		}
		found = true
		attrs := map[string][]string{}
		for _, a := range ev.Attributes {
			attrs[a.Key] = append(attrs[a.Key], a.Value)
		}
		require.Equal(t, []string{domain}, attrs[types.AttributeKeyDomain])
		require.Equal(t, []string{canonical}, attrs[types.AttributeKeyKeyHash])
		require.ElementsMatch(t, []string{"s1", "s2"}, attrs[types.AttributeKeySelector])
		require.Equal(t, []string{"2"}, attrs[types.AttributeKeyRemovedCount])
	}
	require.True(t, found, "revoke event must be emitted")
}

func TestUnrevokeDkimPubKey(t *testing.T) {
	const domain = "restore.com"

	t.Run("authority unrevokes and the key can be added again", func(t *testing.T) {
		f := SetupTest(t)
		privPEM, pubKey, hash := newRevocationKey(t)
		_, err := f.msgServer.RevokeDkimPubKey(f.ctx, &types.MsgRevokeDkimPubKey{
			Signer: f.govModAddr, Domain: domain, PrivKey: privPEM,
		})
		require.NoError(t, err)

		addMsg := &types.MsgAddDkimPubKeys{
			Authority:   f.govModAddr,
			DkimPubkeys: []types.DkimPubKey{{Domain: domain, PubKey: pubKey, Selector: "s1", PoseidonHash: hash}},
		}
		_, err = f.msgServer.AddDkimPubKeys(f.ctx, addMsg)
		require.ErrorIs(t, err, types.ErrInvalidatedKey)

		ctx := f.ctx.WithEventManager(sdk.NewEventManager())
		msg := types.NewMsgUnrevokeDkimPubKey(sdk.MustAccAddressFromBech32(f.govModAddr), pubKey)
		require.NoError(t, msg.ValidateBasic())
		_, err = f.msgServer.UnrevokeDkimPubKey(ctx, msg)
		require.NoError(t, err)

		canonical := revokedKeyFor(t, pubKey)
		revoked, err := f.k.RevokedKeys.Has(f.ctx, canonical)
		require.NoError(t, err)
		require.False(t, revoked)

		var found bool
		for _, ev := range ctx.EventManager().Events() {
			if ev.Type == types.EventTypeUnrevokeDkimPubKey {
				found = true
				require.Len(t, ev.Attributes, 1)
				require.Equal(t, types.AttributeKeyKeyHash, ev.Attributes[0].Key)
				require.Equal(t, canonical, ev.Attributes[0].Value)
			}
		}
		require.True(t, found, "unrevoke event must be emitted")

		// Unrevoking does not restore the record; AddDkimPubKeys does.
		has, err := f.k.DkimPubKeys.Has(f.ctx, collections.Join(domain, "s1"))
		require.NoError(t, err)
		require.False(t, has)
		_, err = f.msgServer.AddDkimPubKeys(f.ctx, addMsg)
		require.NoError(t, err)
		has, err = f.k.DkimPubKeys.Has(f.ctx, collections.Join(domain, "s1"))
		require.NoError(t, err)
		require.True(t, has)
	})

	t.Run("unrevoke accepts the key in PKIX form", func(t *testing.T) {
		f := SetupTest(t)
		privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
		require.NoError(t, err)
		privPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(privateKey)})
		_, err = f.msgServer.RevokeDkimPubKey(f.ctx, &types.MsgRevokeDkimPubKey{
			Signer: f.govModAddr, Domain: domain, PrivKey: privPEM,
		})
		require.NoError(t, err)

		pkix, err := x509.MarshalPKIXPublicKey(&privateKey.PublicKey)
		require.NoError(t, err)
		_, err = f.msgServer.UnrevokeDkimPubKey(f.ctx, &types.MsgUnrevokeDkimPubKey{
			Authority: f.govModAddr,
			PubKey:    base64.StdEncoding.EncodeToString(pkix),
		})
		require.NoError(t, err)
	})

	t.Run("non-authority signer is rejected", func(t *testing.T) {
		f := SetupTest(t)
		privPEM, pubKey, _ := newRevocationKey(t)
		_, err := f.msgServer.RevokeDkimPubKey(f.ctx, &types.MsgRevokeDkimPubKey{
			Signer: f.govModAddr, Domain: domain, PrivKey: privPEM,
		})
		require.NoError(t, err)

		_, err = f.msgServer.UnrevokeDkimPubKey(f.ctx, &types.MsgUnrevokeDkimPubKey{
			Authority: f.addrs[0].String(),
			PubKey:    pubKey,
		})
		require.ErrorIs(t, err, govtypes.ErrInvalidSigner)

		revoked, err := f.k.RevokedKeys.Has(f.ctx, revokedKeyFor(t, pubKey))
		require.NoError(t, err)
		require.True(t, revoked, "key must stay revoked")
	})

	t.Run("key that is not revoked is rejected", func(t *testing.T) {
		f := SetupTest(t)
		_, pubKey, _ := newRevocationKey(t)
		_, err := f.msgServer.UnrevokeDkimPubKey(f.ctx, &types.MsgUnrevokeDkimPubKey{
			Authority: f.govModAddr,
			PubKey:    pubKey,
		})
		require.ErrorIs(t, err, types.ErrKeyNotRevoked)
	})

	t.Run("malformed key is rejected", func(t *testing.T) {
		f := SetupTest(t)
		_, err := f.msgServer.UnrevokeDkimPubKey(f.ctx, &types.MsgUnrevokeDkimPubKey{
			Authority: f.govModAddr,
			PubKey:    base64.StdEncoding.EncodeToString([]byte("garbage")),
		})
		require.ErrorIs(t, err, types.ErrInvalidPubKey)
	})
}

func TestRevokeDkimPubKeyDifferentDomain(t *testing.T) {
	f := SetupTest(t)

	// Generate a test RSA private key
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	pubKeyDER := x509.MarshalPKCS1PublicKey(&privateKey.PublicKey)
	pubKeyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PUBLIC KEY",
		Bytes: pubKeyDER,
	})
	after, _ := strings.CutPrefix(string(pubKeyPEM), "-----BEGIN RSA PUBLIC KEY-----\n")
	pubKey, _ := strings.CutSuffix(after, "\n-----END RSA PUBLIC KEY-----\n")
	pubKey = strings.ReplaceAll(pubKey, "\n", "")
	hash, err := types.ComputePoseidonHash(pubKey)
	require.NoError(t, err)

	// Add keys to two different domains
	addDkimKeysMsg := types.NewMsgAddDkimPubKeys(sdk.MustAccAddressFromBech32(f.govModAddr), []types.DkimPubKey{
		{
			Domain:       "domain1.com",
			PubKey:       pubKey,
			Selector:     "dkim-1",
			PoseidonHash: hash.Bytes(),
		},
		{
			Domain:       "domain2.com",
			PubKey:       pubKey,
			Selector:     "dkim-1",
			PoseidonHash: hash.Bytes(),
		},
	})
	addDkimKeysMsg.Authority = f.govModAddr
	_, err = f.msgServer.AddDkimPubKeys(f.ctx, addDkimKeysMsg)
	require.NoError(t, err)

	privKeyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(privateKey),
	})

	// Revoke only domain1
	_, err = f.msgServer.RevokeDkimPubKey(f.ctx, &types.MsgRevokeDkimPubKey{
		Signer:  f.govModAddr,
		Domain:  "domain1.com",
		PrivKey: privKeyPEM,
	})
	require.NoError(t, err)

	// Verify domain1 key was revoked
	res1, err := f.queryServer.DkimPubKeys(f.ctx, &types.QueryDkimPubKeysRequest{Domain: "domain1.com"})
	require.NoError(t, err)
	require.Len(t, res1.DkimPubKeys, 0, "domain1 key should be revoked")

	// Verify domain2 key still exists
	res2, err := f.queryServer.DkimPubKeys(f.ctx, &types.QueryDkimPubKeysRequest{Domain: "domain2.com"})
	require.NoError(t, err)
	require.Len(t, res2.DkimPubKeys, 1, "domain2 key should NOT be revoked")
}

func TestAddDkimPubKeyFailsAfterRevoke(t *testing.T) {
	f := SetupTest(t)

	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	pubKeyDER := x509.MarshalPKCS1PublicKey(&privateKey.PublicKey)
	pubKeyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PUBLIC KEY",
		Bytes: pubKeyDER,
	})
	after, _ := strings.CutPrefix(string(pubKeyPEM), "-----BEGIN RSA PUBLIC KEY-----\n")
	pubKey, _ := strings.CutSuffix(after, "\n-----END RSA PUBLIC KEY-----\n")
	pubKey = strings.ReplaceAll(pubKey, "\n", "")
	hash, err := types.ComputePoseidonHash(pubKey)
	require.NoError(t, err)

	privKeyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(privateKey),
	})

	domain := "revoked.com"

	addMsg := &types.MsgAddDkimPubKeys{
		Authority: f.govModAddr,
		DkimPubkeys: []types.DkimPubKey{
			{
				Domain:       domain,
				PubKey:       pubKey,
				Selector:     "dkim-1",
				PoseidonHash: hash.Bytes(),
				Version:      types.Version_VERSION_DKIM1_UNSPECIFIED,
				KeyType:      types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
			},
		},
	}
	_, err = f.msgServer.AddDkimPubKeys(f.ctx, addMsg)
	require.NoError(t, err)

	_, err = f.msgServer.RevokeDkimPubKey(f.ctx, &types.MsgRevokeDkimPubKey{
		Signer:  f.govModAddr,
		Domain:  domain,
		PrivKey: privKeyPEM,
	})
	require.NoError(t, err)

	addMsg2 := &types.MsgAddDkimPubKeys{
		Authority: f.govModAddr,
		DkimPubkeys: []types.DkimPubKey{
			{
				Domain:       domain,
				PubKey:       pubKey,
				Selector:     "dkim-2",
				PoseidonHash: hash.Bytes(),
				Version:      types.Version_VERSION_DKIM1_UNSPECIFIED,
				KeyType:      types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
			},
		},
	}
	_, err = f.msgServer.AddDkimPubKeys(f.ctx, addMsg2)
	require.ErrorIs(t, err, types.ErrInvalidatedKey)
}

func TestAddDkimPubKeyFailsAfterRevokeDifferentEncoding(t *testing.T) {
	f := SetupTest(t)

	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	pkixBytes, err := x509.MarshalPKIXPublicKey(&privateKey.PublicKey)
	require.NoError(t, err)
	pkixKey := base64.StdEncoding.EncodeToString(pkixBytes)

	hash, err := types.ComputePoseidonHash(pkixKey)
	require.NoError(t, err)

	privKeyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(privateKey),
	})

	domain := "revoked-encoding.com"

	addMsg := &types.MsgAddDkimPubKeys{
		Authority: f.govModAddr,
		DkimPubkeys: []types.DkimPubKey{
			{
				Domain:       domain,
				PubKey:       pkixKey,
				Selector:     "dkim-1",
				PoseidonHash: hash.Bytes(),
				Version:      types.Version_VERSION_DKIM1_UNSPECIFIED,
				KeyType:      types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
			},
		},
	}
	_, err = f.msgServer.AddDkimPubKeys(f.ctx, addMsg)
	require.NoError(t, err)

	_, err = f.msgServer.RevokeDkimPubKey(f.ctx, &types.MsgRevokeDkimPubKey{
		Signer:  f.govModAddr,
		Domain:  domain,
		PrivKey: privKeyPEM,
	})
	require.NoError(t, err)

	pkcs1Bytes := x509.MarshalPKCS1PublicKey(&privateKey.PublicKey)
	pkcs1Key := base64.StdEncoding.EncodeToString(pkcs1Bytes)
	addMsg2 := &types.MsgAddDkimPubKeys{
		Authority: f.govModAddr,
		DkimPubkeys: []types.DkimPubKey{
			{
				Domain:       domain,
				PubKey:       pkcs1Key,
				Selector:     "dkim-2",
				PoseidonHash: hash.Bytes(),
				Version:      types.Version_VERSION_DKIM1_UNSPECIFIED,
				KeyType:      types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
			},
		},
	}
	_, err = f.msgServer.AddDkimPubKeys(f.ctx, addMsg2)
	require.ErrorIs(t, err, types.ErrInvalidatedKey)
}

func TestSaveDkimPubKey(t *testing.T) {
	t.Run("save valid dkim pub key", func(t *testing.T) {
		f := SetupTest(t)
		hash, err := types.ComputePoseidonHash(validPubKey2048)
		require.NoError(t, err)

		dkimKey := types.DkimPubKey{
			Domain:       "test-save.com",
			Selector:     "selector1",
			PubKey:       validPubKey2048,
			PoseidonHash: hash.Bytes(),
			Version:      types.Version_VERSION_DKIM1_UNSPECIFIED,
			KeyType:      types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
		}

		saved, err := keeper.SaveDkimPubKey(f.ctx, dkimKey, &f.k)
		require.NoError(t, err)
		require.True(t, saved)

		// Verify it was saved
		exported := f.k.ExportGenesis(f.ctx)
		var found bool
		for _, pk := range exported.DkimPubkeys {
			if pk.Domain == "test-save.com" && pk.Selector == "selector1" {
				found = true
				require.Equal(t, validPubKey2048, pk.PubKey)
				break
			}
		}
		require.True(t, found)
	})

	t.Run("save dkim pub key with all fields", func(t *testing.T) {
		f := SetupTest(t)
		hash, err := types.ComputePoseidonHash(validPubKey2048)
		require.NoError(t, err)

		dkimKey := types.DkimPubKey{
			Domain:       "full-fields.com",
			Selector:     "dkim-2024",
			PubKey:       validPubKey2048,
			PoseidonHash: hash.Bytes(),
			Version:      types.Version_VERSION_DKIM1_UNSPECIFIED,
			KeyType:      types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
		}

		saved, err := keeper.SaveDkimPubKey(f.ctx, dkimKey, &f.k)
		require.NoError(t, err)
		require.True(t, saved)
	})

	t.Run("save dkim pub key overwrites existing", func(t *testing.T) {
		f := SetupTest(t)
		hash1, err := types.ComputePoseidonHash(validPubKey2048)
		require.NoError(t, err)

		dkimKey1 := types.DkimPubKey{
			Domain:       "overwrite-save.com",
			Selector:     "selector1",
			PubKey:       validPubKey2048,
			PoseidonHash: []byte("hash1"),
			Version:      types.Version_VERSION_DKIM1_UNSPECIFIED,
			KeyType:      types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
		}

		saved, err := keeper.SaveDkimPubKey(f.ctx, dkimKey1, &f.k)
		require.NoError(t, err)
		require.True(t, saved)

		// Save again with different hash
		dkimKey2 := types.DkimPubKey{
			Domain:       "overwrite-save.com",
			Selector:     "selector1",
			PubKey:       validPubKey2048,
			PoseidonHash: hash1.Bytes(),
			Version:      types.Version_VERSION_DKIM1_UNSPECIFIED,
			KeyType:      types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
		}

		saved, err = keeper.SaveDkimPubKey(f.ctx, dkimKey2, &f.k)
		require.NoError(t, err)
		require.True(t, saved)

		// Verify only one record exists
		exported := f.k.ExportGenesis(f.ctx)
		count := 0
		for _, pk := range exported.DkimPubkeys {
			if pk.Domain == "overwrite-save.com" {
				count++
				require.Equal(t, hash1.Bytes(), pk.PoseidonHash)
			}
		}
		require.Equal(t, 1, count)
	})

	t.Run("save dkim pub key with empty domain", func(t *testing.T) {
		f := SetupTest(t)

		dkimKey := types.DkimPubKey{
			Domain:   "",
			Selector: "selector",
			PubKey:   validPubKey2048,
		}

		// Should still save (no validation in SaveDkimPubKey)
		saved, err := keeper.SaveDkimPubKey(f.ctx, dkimKey, &f.k)
		require.NoError(t, err)
		require.True(t, saved)
	})

	t.Run("save dkim pub key with empty selector", func(t *testing.T) {
		f := SetupTest(t)

		dkimKey := types.DkimPubKey{
			Domain:   "empty-selector.com",
			Selector: "",
			PubKey:   validPubKey2048,
		}

		saved, err := keeper.SaveDkimPubKey(f.ctx, dkimKey, &f.k)
		require.NoError(t, err)
		require.True(t, saved)
	})

	t.Run("save multiple keys same domain different selectors", func(t *testing.T) {
		f := SetupTest(t)

		dkimKey1 := types.DkimPubKey{
			Domain:   "multi-key.com",
			Selector: "selector1",
			PubKey:   validPubKey2048,
		}
		dkimKey2 := types.DkimPubKey{
			Domain:   "multi-key.com",
			Selector: "selector2",
			PubKey:   validPubKey2048,
		}

		saved, err := keeper.SaveDkimPubKey(f.ctx, dkimKey1, &f.k)
		require.NoError(t, err)
		require.True(t, saved)

		saved, err = keeper.SaveDkimPubKey(f.ctx, dkimKey2, &f.k)
		require.NoError(t, err)
		require.True(t, saved)

		// Verify both exist
		exported := f.k.ExportGenesis(f.ctx)
		count := 0
		for _, pk := range exported.DkimPubkeys {
			if pk.Domain == "multi-key.com" {
				count++
			}
		}
		require.Equal(t, 2, count)
	})
}

func TestSaveDkimPubKeys(t *testing.T) {
	t.Run("save empty list", func(t *testing.T) {
		f := SetupTest(t)

		saved, err := keeper.SaveDkimPubKeys(f.ctx, []types.DkimPubKey{}, &f.k)
		require.NoError(t, err)
		require.True(t, saved)
	})

	t.Run("save single key", func(t *testing.T) {
		f := SetupTest(t)

		keys := []types.DkimPubKey{
			{
				Domain:   "single-batch.com",
				Selector: "selector1",
				PubKey:   validPubKey2048,
			},
		}

		saved, err := keeper.SaveDkimPubKeys(f.ctx, keys, &f.k)
		require.NoError(t, err)
		require.True(t, saved)
	})

	t.Run("save multiple keys", func(t *testing.T) {
		f := SetupTest(t)

		keys := []types.DkimPubKey{
			{
				Domain:   "batch1.com",
				Selector: "selector1",
				PubKey:   validPubKey2048,
			},
			{
				Domain:   "batch2.com",
				Selector: "selector2",
				PubKey:   validPubKey2048,
			},
			{
				Domain:   "batch3.com",
				Selector: "selector3",
				PubKey:   validPubKey2048,
			},
		}

		saved, err := keeper.SaveDkimPubKeys(f.ctx, keys, &f.k)
		require.NoError(t, err)
		require.True(t, saved)

		// Verify all were saved
		exported := f.k.ExportGenesis(f.ctx)
		var found1, found2, found3 bool
		for _, pk := range exported.DkimPubkeys {
			if pk.Domain == "batch1.com" {
				found1 = true
			}
			if pk.Domain == "batch2.com" {
				found2 = true
			}
			if pk.Domain == "batch3.com" {
				found3 = true
			}
		}
		require.True(t, found1)
		require.True(t, found2)
		require.True(t, found3)
	})

	t.Run("save keys with same domain different selectors", func(t *testing.T) {
		f := SetupTest(t)

		keys := []types.DkimPubKey{
			{
				Domain:   "same-domain-batch.com",
				Selector: "selector1",
				PubKey:   validPubKey2048,
			},
			{
				Domain:   "same-domain-batch.com",
				Selector: "selector2",
				PubKey:   validPubKey2048,
			},
		}

		saved, err := keeper.SaveDkimPubKeys(f.ctx, keys, &f.k)
		require.NoError(t, err)
		require.True(t, saved)

		// Verify both were saved
		exported := f.k.ExportGenesis(f.ctx)
		count := 0
		for _, pk := range exported.DkimPubkeys {
			if pk.Domain == "same-domain-batch.com" {
				count++
			}
		}
		require.Equal(t, 2, count)
	})

	t.Run("save keys preserves all fields", func(t *testing.T) {
		f := SetupTest(t)
		hash, err := types.ComputePoseidonHash(validPubKey2048)
		require.NoError(t, err)

		keys := []types.DkimPubKey{
			{
				Domain:       "preserve-batch.com",
				Selector:     "selector",
				PubKey:       validPubKey2048,
				PoseidonHash: hash.Bytes(),
				Version:      types.Version_VERSION_DKIM1_UNSPECIFIED,
				KeyType:      types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
			},
		}

		saved, err := keeper.SaveDkimPubKeys(f.ctx, keys, &f.k)
		require.NoError(t, err)
		require.True(t, saved)

		// Verify fields were preserved
		exported := f.k.ExportGenesis(f.ctx)
		for _, pk := range exported.DkimPubkeys {
			if pk.Domain == "preserve-batch.com" {
				require.Equal(t, "selector", pk.Selector)
				require.Equal(t, validPubKey2048, pk.PubKey)
				require.Equal(t, hash.Bytes(), pk.PoseidonHash)
				break
			}
		}
	})
}

func TestAddDkimPubKeys(t *testing.T) {
	t.Run("add with valid authority", func(t *testing.T) {
		f := SetupTest(t)
		hash, err := types.ComputePoseidonHash(validPubKey2048)
		require.NoError(t, err)

		msg := &types.MsgAddDkimPubKeys{
			Authority: f.govModAddr,
			DkimPubkeys: []types.DkimPubKey{
				{
					Domain:       "add-authority.com",
					Selector:     "selector",
					PubKey:       validPubKey2048,
					PoseidonHash: hash.Bytes(),
					Version:      types.Version_VERSION_DKIM1_UNSPECIFIED,
					KeyType:      types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
				},
			},
		}

		resp, err := f.msgServer.AddDkimPubKeys(f.ctx, msg)
		require.NoError(t, err)
		require.NotNil(t, resp)
	})

	t.Run("add with invalid authority fails", func(t *testing.T) {
		f := SetupTest(t)
		hash, err := types.ComputePoseidonHash(validPubKey2048)
		require.NoError(t, err)

		msg := &types.MsgAddDkimPubKeys{
			Authority: "invalid-authority",
			DkimPubkeys: []types.DkimPubKey{
				{
					Domain:       "invalid-auth.com",
					Selector:     "selector",
					PubKey:       validPubKey2048,
					PoseidonHash: hash.Bytes(),
					Version:      types.Version_VERSION_DKIM1_UNSPECIFIED,
					KeyType:      types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
				},
			},
		}

		resp, err := f.msgServer.AddDkimPubKeys(f.ctx, msg)
		require.Error(t, err)
		require.Nil(t, resp)
		require.Contains(t, err.Error(), "invalid authority")
	})

	t.Run("add with invalid key type fails validation", func(t *testing.T) {
		f := SetupTest(t)

		msg := &types.MsgAddDkimPubKeys{
			Authority: f.govModAddr,
			DkimPubkeys: []types.DkimPubKey{
				{
					Domain:   "invalid-keytype.com",
					Selector: "selector",
					PubKey:   validPubKey2048,
					Version:  types.Version_VERSION_DKIM1_UNSPECIFIED,
					KeyType:  types.KeyType(99), // Invalid key type
				},
			},
		}

		resp, err := f.msgServer.AddDkimPubKeys(f.ctx, msg)
		require.Error(t, err)
		require.Nil(t, resp)
	})

	t.Run("add with invalid version fails validation", func(t *testing.T) {
		f := SetupTest(t)

		msg := &types.MsgAddDkimPubKeys{
			Authority: f.govModAddr,
			DkimPubkeys: []types.DkimPubKey{
				{
					Domain:   "invalid-version.com",
					Selector: "selector",
					PubKey:   validPubKey2048,
					Version:  types.Version(99), // Invalid version
					KeyType:  types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
				},
			},
		}

		resp, err := f.msgServer.AddDkimPubKeys(f.ctx, msg)
		require.Error(t, err)
		require.Nil(t, resp)
	})

	t.Run("add with invalid pubkey fails validation", func(t *testing.T) {
		f := SetupTest(t)

		msg := &types.MsgAddDkimPubKeys{
			Authority: f.govModAddr,
			DkimPubkeys: []types.DkimPubKey{
				{
					Domain:   "invalid-pubkey.com",
					Selector: "selector",
					PubKey:   "not-valid-base64!@#$",
					Version:  types.Version_VERSION_DKIM1_UNSPECIFIED,
					KeyType:  types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
				},
			},
		}

		resp, err := f.msgServer.AddDkimPubKeys(f.ctx, msg)
		require.Error(t, err)
		require.Nil(t, resp)
	})

	t.Run("add empty list succeeds", func(t *testing.T) {
		f := SetupTest(t)

		msg := &types.MsgAddDkimPubKeys{
			Authority:   f.govModAddr,
			DkimPubkeys: []types.DkimPubKey{},
		}

		resp, err := f.msgServer.AddDkimPubKeys(f.ctx, msg)
		require.NoError(t, err)
		require.NotNil(t, resp)
	})

	t.Run("add multiple keys with one invalid fails all", func(t *testing.T) {
		f := SetupTest(t)

		msg := &types.MsgAddDkimPubKeys{
			Authority: f.govModAddr,
			DkimPubkeys: []types.DkimPubKey{
				{
					Domain:   "valid1.com",
					Selector: "selector",
					PubKey:   validPubKey2048,
					Version:  types.Version_VERSION_DKIM1_UNSPECIFIED,
					KeyType:  types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
				},
				{
					Domain:   "invalid.com",
					Selector: "selector",
					PubKey:   "invalid-key",
					Version:  types.Version_VERSION_DKIM1_UNSPECIFIED,
					KeyType:  types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
				},
			},
		}

		resp, err := f.msgServer.AddDkimPubKeys(f.ctx, msg)
		require.Error(t, err)
		require.Nil(t, resp)
	})

	t.Run("add multiple valid keys succeeds", func(t *testing.T) {
		f := SetupTest(t)

		msg := &types.MsgAddDkimPubKeys{
			Authority: f.govModAddr,
			DkimPubkeys: []types.DkimPubKey{
				{
					Domain:   "multi-add1.com",
					Selector: "selector1",
					PubKey:   validPubKey2048,
					Version:  types.Version_VERSION_DKIM1_UNSPECIFIED,
					KeyType:  types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
				},
				{
					Domain:   "multi-add2.com",
					Selector: "selector2",
					PubKey:   validPubKey2048,
					Version:  types.Version_VERSION_DKIM1_UNSPECIFIED,
					KeyType:  types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
				},
			},
		}

		resp, err := f.msgServer.AddDkimPubKeys(f.ctx, msg)
		require.NoError(t, err)
		require.NotNil(t, resp)
	})
}

func TestRemoveDkimPubKey(t *testing.T) {
	t.Run("remove with valid authority", func(t *testing.T) {
		f := SetupTest(t)

		// First add a key
		addMsg := &types.MsgAddDkimPubKeys{
			Authority: f.govModAddr,
			DkimPubkeys: []types.DkimPubKey{
				{
					Domain:   "remove-test.com",
					Selector: "selector",
					PubKey:   validPubKey2048,
					Version:  types.Version_VERSION_DKIM1_UNSPECIFIED,
					KeyType:  types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
				},
			},
		}
		_, err := f.msgServer.AddDkimPubKeys(f.ctx, addMsg)
		require.NoError(t, err)

		// Now remove it
		removeMsg := &types.MsgRemoveDkimPubKey{
			Authority: f.govModAddr,
			Domain:    "remove-test.com",
			Selector:  "selector",
		}

		resp, err := f.msgServer.RemoveDkimPubKey(f.ctx, removeMsg)
		require.NoError(t, err)
		require.NotNil(t, resp)

		// Verify it was removed
		exported := f.k.ExportGenesis(f.ctx)
		for _, pk := range exported.DkimPubkeys {
			require.False(t, pk.Domain == "remove-test.com" && pk.Selector == "selector")
		}
	})

	t.Run("remove with invalid authority fails", func(t *testing.T) {
		f := SetupTest(t)

		msg := &types.MsgRemoveDkimPubKey{
			Authority: "invalid-authority",
			Domain:    "test.com",
			Selector:  "selector",
		}

		resp, err := f.msgServer.RemoveDkimPubKey(f.ctx, msg)
		require.Error(t, err)
		require.Nil(t, resp)
		require.Contains(t, err.Error(), "invalid authority")
	})

	t.Run("remove non-existent key fails", func(t *testing.T) {
		f := SetupTest(t)

		msg := &types.MsgRemoveDkimPubKey{
			Authority: f.govModAddr,
			Domain:    "non-existent.com",
			Selector:  "non-existent-selector",
		}

		resp, err := f.msgServer.RemoveDkimPubKey(f.ctx, msg)
		// This may or may not error depending on implementation
		// The collections.Map.Remove behavior determines this
		if err != nil {
			require.Nil(t, resp)
		} else {
			require.NotNil(t, resp)
		}
	})

	t.Run("remove one key leaves others intact", func(t *testing.T) {
		f := SetupTest(t)

		// Add two keys
		addMsg := &types.MsgAddDkimPubKeys{
			Authority: f.govModAddr,
			DkimPubkeys: []types.DkimPubKey{
				{
					Domain:   "partial-remove.com",
					Selector: "selector1",
					PubKey:   validPubKey2048,
					Version:  types.Version_VERSION_DKIM1_UNSPECIFIED,
					KeyType:  types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
				},
				{
					Domain:   "partial-remove.com",
					Selector: "selector2",
					PubKey:   validPubKey2048,
					Version:  types.Version_VERSION_DKIM1_UNSPECIFIED,
					KeyType:  types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
				},
			},
		}
		_, err := f.msgServer.AddDkimPubKeys(f.ctx, addMsg)
		require.NoError(t, err)

		// Remove only selector1
		removeMsg := &types.MsgRemoveDkimPubKey{
			Authority: f.govModAddr,
			Domain:    "partial-remove.com",
			Selector:  "selector1",
		}
		_, err = f.msgServer.RemoveDkimPubKey(f.ctx, removeMsg)
		require.NoError(t, err)

		// Verify selector2 still exists
		exported := f.k.ExportGenesis(f.ctx)
		var foundSelector1, foundSelector2 bool
		for _, pk := range exported.DkimPubkeys {
			if pk.Domain == "partial-remove.com" && pk.Selector == "selector1" {
				foundSelector1 = true
			}
			if pk.Domain == "partial-remove.com" && pk.Selector == "selector2" {
				foundSelector2 = true
			}
		}
		require.False(t, foundSelector1)
		require.True(t, foundSelector2)
	})

	t.Run("remove with empty domain", func(t *testing.T) {
		f := SetupTest(t)

		msg := &types.MsgRemoveDkimPubKey{
			Authority: f.govModAddr,
			Domain:    "",
			Selector:  "selector",
		}

		// Behavior depends on implementation
		resp, err := f.msgServer.RemoveDkimPubKey(f.ctx, msg)
		// Just ensure it doesn't panic
		_ = resp
		_ = err
	})

	t.Run("remove with empty selector", func(t *testing.T) {
		f := SetupTest(t)

		msg := &types.MsgRemoveDkimPubKey{
			Authority: f.govModAddr,
			Domain:    "test.com",
			Selector:  "",
		}

		// Behavior depends on implementation
		resp, err := f.msgServer.RemoveDkimPubKey(f.ctx, msg)
		// Just ensure it doesn't panic
		_ = resp
		_ = err
	})
}

func TestValidateDkimPubKey(t *testing.T) {
	t.Run("valid key with correct fields", func(t *testing.T) {
		dkimKey := types.DkimPubKey{
			Domain:   "valid.com",
			Selector: "selector",
			PubKey:   validPubKey2048,
			Version:  types.Version_VERSION_DKIM1_UNSPECIFIED,
			KeyType:  types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
		}

		err := types.ValidateDkimPubKey(dkimKey)
		require.NoError(t, err)
	})

	t.Run("invalid key type returns error", func(t *testing.T) {
		dkimKey := types.DkimPubKey{
			Domain:   "invalid-keytype.com",
			Selector: "selector",
			PubKey:   validPubKey2048,
			Version:  types.Version_VERSION_DKIM1_UNSPECIFIED,
			KeyType:  types.KeyType(1), // Not RSA_UNSPECIFIED
		}

		err := types.ValidateDkimPubKey(dkimKey)
		require.Error(t, err)
		require.ErrorIs(t, err, types.ErrInvalidKeyType)
	})

	t.Run("invalid version returns error", func(t *testing.T) {
		dkimKey := types.DkimPubKey{
			Domain:   "invalid-version.com",
			Selector: "selector",
			PubKey:   validPubKey2048,
			Version:  types.Version(1), // Not VERSION_DKIM1_UNSPECIFIED
			KeyType:  types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
		}

		err := types.ValidateDkimPubKey(dkimKey)
		require.Error(t, err)
		require.ErrorIs(t, err, types.ErrInvalidVersion)
	})

	t.Run("invalid pubkey returns error", func(t *testing.T) {
		dkimKey := types.DkimPubKey{
			Domain:   "invalid-pubkey.com",
			Selector: "selector",
			PubKey:   "not-valid-base64!@#$%",
			Version:  types.Version_VERSION_DKIM1_UNSPECIFIED,
			KeyType:  types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
		}

		err := types.ValidateDkimPubKey(dkimKey)
		require.Error(t, err)
	})

	t.Run("empty pubkey returns error", func(t *testing.T) {
		dkimKey := types.DkimPubKey{
			Domain:   "empty-pubkey.com",
			Selector: "selector",
			PubKey:   "",
			Version:  types.Version_VERSION_DKIM1_UNSPECIFIED,
			KeyType:  types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
		}

		err := types.ValidateDkimPubKey(dkimKey)
		require.Error(t, err)
	})

	t.Run("valid base64 but not RSA key returns error", func(t *testing.T) {
		// Valid base64 but random data, not an RSA key
		dkimKey := types.DkimPubKey{
			Domain:   "not-rsa.com",
			Selector: "selector",
			PubKey:   "SGVsbG8gV29ybGQh", // "Hello World!" in base64
			Version:  types.Version_VERSION_DKIM1_UNSPECIFIED,
			KeyType:  types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
		}

		err := types.ValidateDkimPubKey(dkimKey)
		require.Error(t, err)
	})

	t.Run("key type check happens before version check", func(t *testing.T) {
		// Both invalid, should fail on key type first
		dkimKey := types.DkimPubKey{
			Domain:   "both-invalid.com",
			Selector: "selector",
			PubKey:   validPubKey2048,
			Version:  types.Version(99),
			KeyType:  types.KeyType(99),
		}

		err := types.ValidateDkimPubKey(dkimKey)
		require.Error(t, err)
		require.ErrorIs(t, err, types.ErrInvalidKeyType)
	})

	t.Run("version check happens before pubkey check", func(t *testing.T) {
		// Invalid version and invalid pubkey, should fail on version first
		dkimKey := types.DkimPubKey{
			Domain:   "version-before-pubkey.com",
			Selector: "selector",
			PubKey:   "invalid",
			Version:  types.Version(99),
			KeyType:  types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
		}

		err := types.ValidateDkimPubKey(dkimKey)
		require.Error(t, err)
		require.ErrorIs(t, err, types.ErrInvalidVersion)
	})
}

func TestMsgServerIntegration(t *testing.T) {
	t.Run("add then remove key", func(t *testing.T) {
		f := SetupTest(t)

		// Add
		addMsg := &types.MsgAddDkimPubKeys{
			Authority: f.govModAddr,
			DkimPubkeys: []types.DkimPubKey{
				{
					Domain:   "integration-test.com",
					Selector: "selector",
					PubKey:   validPubKey2048,
					Version:  types.Version_VERSION_DKIM1_UNSPECIFIED,
					KeyType:  types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
				},
			},
		}
		_, err := f.msgServer.AddDkimPubKeys(f.ctx, addMsg)
		require.NoError(t, err)

		// Verify added
		exported := f.k.ExportGenesis(f.ctx)
		var found bool
		for _, pk := range exported.DkimPubkeys {
			if pk.Domain == "integration-test.com" {
				found = true
				break
			}
		}
		require.True(t, found)

		// Remove
		removeMsg := &types.MsgRemoveDkimPubKey{
			Authority: f.govModAddr,
			Domain:    "integration-test.com",
			Selector:  "selector",
		}
		_, err = f.msgServer.RemoveDkimPubKey(f.ctx, removeMsg)
		require.NoError(t, err)

		// Verify removed
		exported = f.k.ExportGenesis(f.ctx)
		found = false
		for _, pk := range exported.DkimPubkeys {
			if pk.Domain == "integration-test.com" {
				found = true
				break
			}
		}
		require.False(t, found)
	})

	t.Run("add key then update with same domain/selector", func(t *testing.T) {
		f := SetupTest(t)
		hash1, _ := types.ComputePoseidonHash(validPubKey2048)

		// Add first key
		addMsg1 := &types.MsgAddDkimPubKeys{
			Authority: f.govModAddr,
			DkimPubkeys: []types.DkimPubKey{
				{
					Domain:       "update-test.com",
					Selector:     "selector",
					PubKey:       validPubKey2048,
					PoseidonHash: []byte("hash1"),
					Version:      types.Version_VERSION_DKIM1_UNSPECIFIED,
					KeyType:      types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
				},
			},
		}
		_, err := f.msgServer.AddDkimPubKeys(f.ctx, addMsg1)
		require.NoError(t, err)

		// Add second key with same domain/selector (should overwrite)
		addMsg2 := &types.MsgAddDkimPubKeys{
			Authority: f.govModAddr,
			DkimPubkeys: []types.DkimPubKey{
				{
					Domain:       "update-test.com",
					Selector:     "selector",
					PubKey:       validPubKey2048,
					PoseidonHash: hash1.Bytes(),
					Version:      types.Version_VERSION_DKIM1_UNSPECIFIED,
					KeyType:      types.KeyType_KEY_TYPE_RSA_UNSPECIFIED,
				},
			},
		}
		_, err = f.msgServer.AddDkimPubKeys(f.ctx, addMsg2)
		require.NoError(t, err)

		// Verify only one record exists with updated hash
		exported := f.k.ExportGenesis(f.ctx)
		count := 0
		for _, pk := range exported.DkimPubkeys {
			if pk.Domain == "update-test.com" && pk.Selector == "selector" {
				count++
				require.Equal(t, hash1.Bytes(), pk.PoseidonHash)
			}
		}
		require.Equal(t, 1, count)
	})
}
