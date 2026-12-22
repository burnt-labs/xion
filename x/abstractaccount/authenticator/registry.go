package authenticator

import (
	"sync"

	"github.com/lestrrat-go/jwx/v2/jwt"

	sdk "github.com/cosmos/cosmos-sdk/types"
	signingtypes "github.com/cosmos/cosmos-sdk/types/tx/signing"

	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// Input is everything a verifier sees for one credential.
type Input struct {
	Ctx       sdk.Context // a discarded cache context with its own gas meter in the shadow path
	Account   sdk.AccAddress
	Profile   Profile
	SignMode  signingtypes.SignMode
	SignBytes []byte // the tx_bytes handed to the contract
	Cred      []byte // the full credential, id byte included
}

// Verifier verifies one authenticator kind.
type Verifier interface {
	Kind() types.AuthenticatorKind
	// Verify mirrors the deployed contract for sig (Cred without its id byte); envelope checks are done already.
	Verify(in Input, a Authenticator, sig []byte) (Outcome, Reason)
	// Gas is this kind's native schedule for the input (recorded in v36, charged when authoritative).
	Gas(a Authenticator, sig []byte) uint64
}

// SignBytesGasVerifier is implemented by verifiers whose schedule also grows
// with the sign bytes. VerifyBeforeTx records GasForSignBytes for them instead
// of Gas.
type SignBytesGasVerifier interface {
	GasForSignBytes(a Authenticator, sig, signBytes []byte) uint64
}

// JWKVerifier is the x/jwk verification entry point.
type JWKVerifier interface {
	ParseAndVerifyJWT(ctx sdk.Context, aud, sub, compact string) (jwt.Token, error)
}

// ZKEmailVerifier verifies a ZKEmail credential.
type ZKEmailVerifier interface {
	VerifyZKEmail(ctx sdk.Context, a Authenticator, signBytes, sig []byte) (Outcome, Reason)
}

// Deps are the chain services verifiers may call. A nil field disables the verifiers that need it.
type Deps struct {
	JWK     JWKVerifier
	ZKEmail ZKEmailVerifier
}

// VerifierConstructor builds a kind's verifier from Deps; ok=false when the
// Deps it needs are missing.
type VerifierConstructor func(Deps) (Verifier, bool)

var (
	constructorsMu sync.RWMutex
	constructors   = map[types.AuthenticatorKind]VerifierConstructor{}
)

// RegisterVerifier adds a constructor; each verifier file calls it from init(). The constructor
// returns ok=false when its Deps are missing. Registering a kind twice, the
// unknown kind, or a nil constructor panics.
func RegisterVerifier(kind types.AuthenticatorKind, ctor func(Deps) (Verifier, bool)) {
	if kind == types.AuthenticatorUnknown {
		panic(types.ErrNativeVerifierConfig.Wrap("cannot register a verifier for the unknown kind"))
	}
	if ctor == nil {
		panic(types.ErrNativeVerifierConfig.Wrapf("nil verifier constructor for %s", kind))
	}
	constructorsMu.Lock()
	defer constructorsMu.Unlock()
	if _, exists := constructors[kind]; exists {
		panic(types.ErrNativeVerifierConfig.Wrapf("verifier for %s registered twice", kind))
	}
	constructors[kind] = ctor
}

// Registry holds the verifiers available for one set of Deps.
type Registry struct {
	verifiers map[types.AuthenticatorKind]Verifier
}

// NewRegistry builds every registered verifier whose Deps are present. A
// constructor that returns a verifier for a different kind is a programming
// error and panics.
func NewRegistry(d Deps) *Registry {
	constructorsMu.RLock()
	defer constructorsMu.RUnlock()
	r := &Registry{verifiers: make(map[types.AuthenticatorKind]Verifier, len(constructors))}
	for kind, ctor := range constructors {
		v, ok := ctor(d)
		if !ok || v == nil {
			continue
		}
		if v.Kind() != kind {
			panic(types.ErrNativeVerifierConfig.Wrapf("verifier registered for %s reports kind %s", kind, v.Kind()))
		}
		r.verifiers[kind] = v
	}
	return r
}

// Lookup returns the verifier of kind, if one is available.
func (r *Registry) Lookup(kind types.AuthenticatorKind) (Verifier, bool) {
	if r == nil {
		return nil, false
	}
	v, ok := r.verifiers[kind]
	return v, ok
}
