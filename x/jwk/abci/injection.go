package abci

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/burnt-labs/xion/x/jwk/types"
)

// InjectionPrefix starts the key-set injection a proposer puts at tx index
// 0. Its first byte, 0x00, is an invalid protobuf field tag, so the SDK tx
// decoder always rejects the blob and FinalizeBlock skips it with an
// ErrTxDecode result instead of executing it.
var InjectionPrefix = []byte{0x00, 'x', 'j', 'w', 'k', 0x01}

// EncodeInjection returns InjectionPrefix followed by the encoded injection.
func EncodeInjection(inj *types.JWKSInjection) ([]byte, error) {
	if inj == nil {
		return nil, errors.New("nil injection")
	}
	bz, err := inj.Marshal()
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(InjectionPrefix)+len(bz))
	out = append(out, InjectionPrefix...)
	return append(out, bz...), nil
}

// HasInjectionPrefix reports whether tx starts with InjectionPrefix.
func HasInjectionPrefix(tx []byte) bool {
	return bytes.HasPrefix(tx, InjectionPrefix)
}

// DecodeInjection decodes a key-set injection. ok is false when tx does not
// start with InjectionPrefix; err is set when it does but the rest does not
// decode.
func DecodeInjection(tx []byte) (inj *types.JWKSInjection, ok bool, err error) {
	if !HasInjectionPrefix(tx) {
		return nil, false, nil
	}
	inj = &types.JWKSInjection{}
	if err := inj.Unmarshal(tx[len(InjectionPrefix):]); err != nil {
		return nil, true, fmt.Errorf("decode jwks injection: %w", err)
	}
	return inj, true, nil
}
