package authenticator_test

import (
	"crypto/elliptic"
	"encoding/hex"
	"math/big"
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	"github.com/burnt-labs/xion/x/abstractaccount/internal/parity"
)

// The differential fuzz targets run the deployed contract and the native
// verifier on mutations of every corpus and edge case of a kind, and fail
// when the native side accepts an input the contract rejects. Mutations
// change the sign bytes, the signature and the authenticator id; the edge
// accounts hold several public key and address encodings under different
// ids, so changing the id also changes the stored key or address.
//
//	go test -run '^$' -fuzz '^FuzzSecp256K1Differential$' -fuzztime 10m ./x/abstractaccount/authenticator/

func FuzzSecp256K1Differential(f *testing.F) { fuzzClassical(f, "Secp256K1") }

func FuzzEd25519Differential(f *testing.F) { fuzzClassical(f, "Ed25519") }

func FuzzSecp256R1Differential(f *testing.F) { fuzzClassical(f, "Secp256R1") }

func FuzzEthWalletDifferential(f *testing.F) { fuzzClassical(f, "EthWallet") }

func fuzzClassical(f *testing.F, kind string) {
	seeds := classicalCases(f, kind)
	reg := authenticator.NewRegistry(authenticator.Deps{})
	parity.FuzzDifferential(f, seeds, mutateClassical, func(ctx sdk.Context, c parity.Case) bool {
		checksum, err := hex.DecodeString(c.CodeChecksum)
		if err != nil {
			return false
		}
		return nativeAccepts(ctx, c, checksum, caseLookup(c), reg)
	})
}

// mutateClassical applies the operations encoded in data, two bytes each, to
// the seed's sign bytes and credential. Account state is left unchanged.
func mutateClassical(c parity.Case, data []byte) parity.Case {
	// copies are never nil: the contract reads a nil tx_bytes or cred_bytes
	// as JSON null and refuses the message, which no chain input produces
	out := c
	out.SignBytes = append([]byte{}, c.SignBytes...)
	out.CredBytes = append([]byte{}, c.CredBytes...)
	for len(data) >= 2 {
		op, arg := data[0], data[1]
		data = data[2:]
		bit := byte(1) << (op >> 4 & 7)
		switch op % 9 {
		case 0: // flip a bit of the sign bytes
			if len(out.SignBytes) > 0 {
				out.SignBytes[int(arg)%len(out.SignBytes)] ^= bit
			}
		case 1: // flip a bit of the signature
			if len(out.CredBytes) > 1 {
				out.CredBytes[1+int(arg)%(len(out.CredBytes)-1)] ^= bit
			}
		case 2: // select another authenticator id
			if len(out.CredBytes) > 0 {
				out.CredBytes[0] = arg
			}
		case 3: // overwrite a signature byte
			if len(out.CredBytes) > 1 && len(data) > 0 {
				out.CredBytes[1+int(arg)%(len(out.CredBytes)-1)] = data[0]
				data = data[1:]
			}
		case 4: // set the last credential byte (the EthWallet v byte)
			if len(out.CredBytes) > 0 {
				out.CredBytes[len(out.CredBytes)-1] = arg
			}
		case 5: // replace s with its negation or another encoding of it
			out.CredBytes = otherS(c.Kind, out.CredBytes)
		case 6: // shorten or lengthen the credential
			if arg&1 == 0 && len(out.CredBytes) > 0 {
				out.CredBytes = out.CredBytes[:len(out.CredBytes)-1]
			} else {
				out.CredBytes = append(out.CredBytes, arg)
			}
		case 7: // replace the sign bytes with the rest of the input
			out.SignBytes = append([]byte{}, data...)
			data = nil
		case 8: // set r or s to a small value
			if len(out.CredBytes) >= 65 {
				start := 1
				if arg&0x80 != 0 {
					start = 33
				}
				copy(out.CredBytes[start:start+32], make([]byte, 32))
				out.CredBytes[start+31] = arg & 0x7f
			}
		}
	}
	return out
}

// otherS replaces s in an id || r || s [|| v] credential: n - s for the ECDSA
// kinds, s + l for Ed25519 (whose s is little endian).
func otherS(kind string, cred []byte) []byte {
	if len(cred) < 65 {
		return cred
	}
	out := append([]byte(nil), cred...)
	switch kind {
	case "Ed25519":
		copy(out[1:65], ed25519AddL(out[1:65]))
	case "Secp256R1":
		copy(out[1:65], negateS(out[1:65], elliptic.P256().Params().N))
	default:
		n := secp256k1.S256().N
		s := new(big.Int).SetBytes(out[33:65])
		if s.Cmp(n) < 0 {
			copy(out[1:65], negateS(out[1:65], n))
		}
	}
	return out
}
