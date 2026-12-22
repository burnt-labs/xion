package authenticator

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// withConstructors runs fn against an empty constructor table and restores
// the package's table afterwards.
func withConstructors(t *testing.T, fn func()) {
	t.Helper()
	constructorsMu.Lock()
	saved := constructors
	constructors = map[types.AuthenticatorKind]VerifierConstructor{}
	constructorsMu.Unlock()
	t.Cleanup(func() {
		constructorsMu.Lock()
		constructors = saved
		constructorsMu.Unlock()
	})
	fn()
}

type stubJWK struct{ JWKVerifier }

func TestRegistry(t *testing.T) {
	withConstructors(t, func() {
		RegisterVerifier(types.AuthenticatorSecp256K1, func(Deps) (Verifier, bool) {
			return &fakeVerifier{kind: types.AuthenticatorSecp256K1}, true
		})
		// a verifier that needs the x/jwk service
		RegisterVerifier(types.AuthenticatorJwt, func(d Deps) (Verifier, bool) {
			if d.JWK == nil {
				return nil, false
			}
			return &fakeVerifier{kind: types.AuthenticatorJwt}, true
		})
		// a constructor that reports ok without a verifier
		RegisterVerifier(types.AuthenticatorPasskey, func(Deps) (Verifier, bool) { return nil, true })

		reg := NewRegistry(Deps{})
		v, ok := reg.Lookup(types.AuthenticatorSecp256K1)
		require.True(t, ok)
		require.Equal(t, types.AuthenticatorSecp256K1, v.Kind())
		_, ok = reg.Lookup(types.AuthenticatorJwt)
		require.False(t, ok, "missing Deps leave the verifier out")
		_, ok = reg.Lookup(types.AuthenticatorPasskey)
		require.False(t, ok)
		_, ok = reg.Lookup(types.AuthenticatorEd25519)
		require.False(t, ok, "kinds without a constructor are absent")

		reg = NewRegistry(Deps{JWK: stubJWK{}})
		v, ok = reg.Lookup(types.AuthenticatorJwt)
		require.True(t, ok)
		require.Equal(t, types.AuthenticatorJwt, v.Kind())
	})
}

func TestRegisterVerifierRejectsBadRegistrations(t *testing.T) {
	withConstructors(t, func() {
		ctor := func(Deps) (Verifier, bool) { return &fakeVerifier{kind: types.AuthenticatorEd25519}, true }
		require.Panics(t, func() { RegisterVerifier(types.AuthenticatorUnknown, ctor) })
		require.Panics(t, func() { RegisterVerifier(types.AuthenticatorEd25519, nil) })
		RegisterVerifier(types.AuthenticatorEd25519, ctor)
		require.Panics(t, func() { RegisterVerifier(types.AuthenticatorEd25519, ctor) })
	})
}

func TestNewRegistryRejectsAMismatchedKind(t *testing.T) {
	withConstructors(t, func() {
		RegisterVerifier(types.AuthenticatorEd25519, func(Deps) (Verifier, bool) {
			return &fakeVerifier{kind: types.AuthenticatorSecp256K1}, true
		})
		require.Panics(t, func() { NewRegistry(Deps{}) })
	})
}

func TestNilRegistryLookup(t *testing.T) {
	var reg *Registry
	_, ok := reg.Lookup(types.AuthenticatorSecp256K1)
	require.False(t, ok)
}
