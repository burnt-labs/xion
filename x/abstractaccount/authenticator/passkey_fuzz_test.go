package authenticator_test

import (
	"bytes"
	"encoding/binary"
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	"github.com/burnt-labs/xion/x/abstractaccount/internal/parity"
)

// mutatePasskeyCase derives a case from data: the first byte picks what to
// change, the rest says where and with what.
func mutatePasskeyCase(c parity.Case, data []byte) parity.Case {
	if len(data) == 0 {
		return c
	}
	op, rest := data[0], data[1:]
	pos := 0
	if len(rest) >= 2 {
		pos = int(binary.BigEndian.Uint16(rest))
		rest = rest[2:]
	}
	signBytes := append([]byte(nil), c.SignBytes...)
	cred := append([]byte(nil), c.CredBytes...)
	switch op % 7 {
	case 0: // change a sign bytes byte
		if len(signBytes) > 0 {
			signBytes[pos%len(signBytes)] ^= 1 | passkeyFirstByte(rest)
		}
	case 1: // change an assertion byte
		if len(cred) > 1 {
			cred[1+pos%(len(cred)-1)] ^= 1 | passkeyFirstByte(rest)
		}
	case 2: // replace the assertion
		cred = append(cred[:1], rest...)
	case 3: // change the authenticator id
		if len(cred) > 0 {
			cred[0] = passkeyFirstByte(rest)
		}
	case 4: // truncate the credential
		cred = cred[:pos%(len(cred)+1)]
	case 5: // splice bytes into the assertion
		if len(cred) > 1 {
			at := 1 + pos%(len(cred)-1)
			cred = append(cred[:at:at], append(append([]byte(nil), rest...), c.CredBytes[at:]...)...)
		}
	case 6: // replace sign bytes
		signBytes = append([]byte(nil), rest...)
	}
	c.SignBytes, c.CredBytes = signBytes, cred
	return c
}

func passkeyFirstByte(b []byte) byte {
	if len(b) == 0 {
		return 0
	}
	return b[0]
}

func FuzzPasskeyDifferential(f *testing.F) {
	seeds := parity.LoadCorpus(f, "Passkey", "synthetic", "testnet")
	reg := authenticator.NewRegistry(authenticator.Deps{})
	for _, data := range [][]byte{
		{0, 0, 3, 0x40},
		{1, 0, 200, 0x01},
		{2, 0, 0, '{', '}'},
		{3, 0, 0, 7},
		{4, 0, 64},
		{5, 0, 20, ' ', ' '},
		{6, 0, 0},
		append([]byte{2, 0, 0}, bytes.Repeat([]byte{'a'}, 100)...),
	} {
		f.Add(uint16(0), data)
	}
	parity.FuzzDifferential(f, seeds, mutatePasskeyCase, func(ctx sdk.Context, c parity.Case) bool {
		return passkeyNativeVerdict(ctx, c, passkeyCaseLookup(c), reg).Outcome == authenticator.OutcomeAccept
	})
}

func TestMutatePasskeyCaseKeepsTheAccount(t *testing.T) {
	seed := parity.Case{Account: "a", CodeChecksum: "c", SignBytes: []byte("sign"), CredBytes: []byte{0, 'x', 'y', 'z'}}
	for op := byte(0); op < 14; op++ {
		for _, rest := range [][]byte{nil, {0}, {0, 9}, {0, 9, 5, 6}} {
			c := mutatePasskeyCase(seed, append([]byte{op}, rest...))
			if c.Account != seed.Account || c.CodeChecksum != seed.CodeChecksum {
				t.Fatalf("op %d changed the account or code", op)
			}
		}
	}
	if string(seed.CredBytes) != "\x00xyz" || string(seed.SignBytes) != "sign" {
		t.Fatal("mutate changed the seed")
	}
	if c := mutatePasskeyCase(seed, nil); string(c.CredBytes) != "\x00xyz" {
		t.Fatal("empty data must leave the case unchanged")
	}
}
