// Command corpusgen writes the synthetic parity corpus: for every deployed
// account code in testdata/wasm and every authenticator kind the code
// supports, a set of before_tx cases with hand-set expectations.
//
// Output is deterministic (fixed seeds, deterministic signatures):
//
//	go run ./x/abstractaccount/internal/parity/cmd/corpusgen > x/abstractaccount/internal/parity/testdata/corpus/synthetic.jsonl
package main

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/asn1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	secpecdsa "github.com/decred/dcrd/dcrec/secp256k1/v4/ecdsa"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"
	"github.com/go-webauthn/webauthn/webauthn"
	"golang.org/x/crypto/ripemd160" //nolint:staticcheck,gosec // the account contract derives the ADR-036 signer with RIPEMD-160
	"golang.org/x/crypto/sha3"

	"github.com/cosmos/cosmos-sdk/types/bech32"

	"github.com/burnt-labs/xion/x/abstractaccount/internal/parity"
)

// blockTime is the block time of every synthetic case.
var blockTime = time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

const (
	rpOrigin    = "https://xion.test"
	jwtAudience = "parity-audience"
	jwtSubject  = "parity-subject"
)

// strictEthAddress lists the codes whose EthWallet verification requires a
// lowercase "0x" prefix and exactly 42 characters; the other codes drop the
// first two characters of the stored address, whatever they are.
var strictEthAddress = map[string]bool{
	"mainnet-55":   true,
	"testnet-1":    true, // contract: "invalid ethereum address" for a 0X prefix
	"testnet-95":   true, // contract: "invalid ethereum address" for a 0X prefix
	"testnet-1880": true, // contract: "invalid ethereum address" for a 0X prefix
}

// contractVerdicts overrides the by-construction expectation of a case where
// the deployed code decides otherwise. Each entry records what the contract
// returned.
var contractVerdicts = map[string]string{
	// contract: code 1 reads the ValidateJWT answer as JSON with a
	// "privateClaims" field; the chain answers with "private_claims", so the
	// response does not parse and every JWT credential is rejected.
	"mainnet-1:jwt:valid": parity.ExpectReject,
	// contract: panics "passkeys disabled, pending audit" on every passkey
	// credential.
	"mainnet-5:passkey:valid": parity.ExpectReject,
	// contract: "unknown variant `ZKEmail`" when loading the stored
	// authenticator; only testnet-1880 has the ZKEmail authenticator.
	"mainnet-1:zkemail:valid":                parity.ExpectReject,
	"mainnet-1:zkemail:valid-registration":   parity.ExpectReject,
	"mainnet-1:zkemail:valid-add-secp256k1":  parity.ExpectReject,
	"mainnet-1:zkemail:valid-add-ed25519":    parity.ExpectReject,
	"mainnet-5:zkemail:valid":                parity.ExpectReject,
	"mainnet-5:zkemail:valid-registration":   parity.ExpectReject,
	"mainnet-5:zkemail:valid-add-secp256k1":  parity.ExpectReject,
	"mainnet-5:zkemail:valid-add-ed25519":    parity.ExpectReject,
	"mainnet-55:zkemail:valid":               parity.ExpectReject,
	"mainnet-55:zkemail:valid-registration":  parity.ExpectReject,
	"mainnet-55:zkemail:valid-add-secp256k1": parity.ExpectReject,
	"mainnet-55:zkemail:valid-add-ed25519":   parity.ExpectReject,
	"testnet-1:zkemail:valid":                parity.ExpectReject,
	"testnet-1:zkemail:valid-registration":   parity.ExpectReject,
	"testnet-1:zkemail:valid-add-secp256k1":  parity.ExpectReject,
	"testnet-1:zkemail:valid-add-ed25519":    parity.ExpectReject,
	"testnet-21:zkemail:valid":               parity.ExpectReject,
	"testnet-21:zkemail:valid-registration":  parity.ExpectReject,
	"testnet-21:zkemail:valid-add-secp256k1": parity.ExpectReject,
	"testnet-21:zkemail:valid-add-ed25519":   parity.ExpectReject,
	"testnet-95:zkemail:valid":               parity.ExpectReject,
	"testnet-95:zkemail:valid-registration":  parity.ExpectReject,
	"testnet-95:zkemail:valid-add-secp256k1": parity.ExpectReject,
	"testnet-95:zkemail:valid-add-ed25519":   parity.ExpectReject,
}

type code struct {
	label    string // e.g. "mainnet-55"
	checksum string
	chainID  string
}

func main() {
	if err := run(os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "corpusgen:", err)
		os.Exit(1)
	}
}

func run(w io.Writer) error {
	manifest, err := parity.LoadManifest(filepath.Join(parity.PackageDir(), "testdata", "wasm"))
	if err != nil {
		return err
	}
	var cases []parity.Case
	for _, e := range manifest {
		c := code{
			label:    strings.TrimSuffix(e.File, ".wasm"),
			checksum: e.SHA256,
			chainID:  e.Network,
		}
		g := &gen{code: c}
		for _, kind := range []func() error{g.secp256k1, g.ed25519, g.ethWallet, g.jwt, g.secp256r1, g.passkey, g.zkEmail, g.envelope} {
			if err := kind(); err != nil {
				return fmt.Errorf("%s: %w", c.label, err)
			}
		}
		cases = append(cases, g.cases...)
	}
	return parity.WriteCorpus(w, cases)
}

// gen builds the cases of one code. Each kind gets its own account; one
// account can hold several authenticator ids.
type gen struct {
	code  code
	cases []parity.Case
}

func (g *gen) account(kind string) string {
	sum := sha256.Sum256([]byte("synthetic/" + g.code.label + "/" + kind))
	addr, err := bech32.ConvertAndEncode("xion", sum[:])
	if err != nil {
		panic(err)
	}
	return addr
}

// signBytes returns deterministic stand-in sign bytes for a variant.
func (g *gen) signBytes(kind, variant string) []byte {
	return []byte(fmt.Sprintf("synthetic sign bytes %s %s %s", g.code.chainID, kind, variant))
}

type caseSpec struct {
	kind      string
	variant   string
	auths     map[string]json.RawMessage
	signBytes []byte
	cred      []byte
	audiences map[string]string
	expect    string
}

func (g *gen) add(s caseSpec) {
	id := g.code.label + ":" + strings.ToLower(s.kind) + ":" + s.variant
	if v, ok := contractVerdicts[id]; ok {
		s.expect = v
	}
	g.cases = append(g.cases, parity.Case{
		ID:             id,
		Network:        "synthetic",
		CodeChecksum:   g.code.checksum,
		Account:        g.account(s.kind),
		Authenticators: s.auths,
		ChainID:        g.code.chainID,
		BlockTime:      blockTime,
		SignMode:       "SIGN_MODE_DIRECT",
		SignBytes:      s.signBytes,
		CredBytes:      s.cred,
		JWKAudiences:   s.audiences,
		Expect:         s.expect,
		Kind:           s.kind,
		Source:         "synthetic:corpusgen/" + strings.ToLower(s.kind) + "/" + s.variant,
	})
}

func authJSON(kind string, fields map[string]any) json.RawMessage {
	bz, err := json.Marshal(map[string]any{kind: fields})
	if err != nil {
		panic(err)
	}
	return bz
}

func cred(id byte, sig []byte) []byte {
	return append([]byte{id}, sig...)
}

func flip(b []byte, i int) []byte {
	out := append([]byte{}, b...)
	out[i] ^= 0x01
	return out
}

func seed(label string) []byte {
	sum := sha256.Sum256([]byte("parity corpusgen seed/" + label))
	return sum[:]
}

// ---------------------------------------------------------------- Secp256K1

func (g *gen) secp256k1() error {
	const kind = "Secp256K1"
	key := secp256k1.PrivKeyFromBytes(seed("secp256k1"))
	compressed := key.PubKey().SerializeCompressed()
	uncompressed := key.PubKey().SerializeUncompressed()
	badPrefix := append([]byte{0x05}, compressed[1:]...)
	auths := map[string]json.RawMessage{
		"0": authJSON(kind, map[string]any{"pubkey": compressed}),
		"1": authJSON(kind, map[string]any{"pubkey": uncompressed}),
		"2": authJSON(kind, map[string]any{"pubkey": badPrefix}),
	}
	sign := func(msg []byte) []byte {
		h := sha256.Sum256(msg)
		return compact64(secpecdsa.Sign(key, h[:]))
	}

	sb := g.signBytes(kind, "valid-low-s")
	g.add(caseSpec{kind, "valid-low-s", auths, sb, cred(0, sign(sb)), nil, parity.ExpectAccept})

	sb = g.signBytes(kind, "valid-high-s")
	g.add(caseSpec{kind, "valid-high-s", auths, sb, cred(0, highS(sign(sb), secp256k1.S256().N)), nil, parity.ExpectAccept})

	sb = g.signBytes(kind, "adr036")
	signer, err := bech32.ConvertAndEncode("xion", hash160(compressed))
	if err != nil {
		return err
	}
	envelope := fmt.Sprintf(`{"account_number":"0","chain_id":"","fee":{"amount":[],"gas":"0"},"memo":"","msgs":[{"type":"sign/MsgSignData","value":{"data":"%s","signer":"%s"}}],"sequence":"0"}`,
		base64.StdEncoding.EncodeToString(sb), signer)
	g.add(caseSpec{kind, "adr036", auths, sb, cred(0, sign([]byte(envelope))), nil, parity.ExpectAccept})

	sb = g.signBytes(kind, "uncompressed-pubkey")
	g.add(caseSpec{kind, "uncompressed-pubkey", auths, sb, cred(1, sign(sb)), nil, parity.ExpectAccept})

	sb = g.signBytes(kind, "flip-sign-byte")
	g.add(caseSpec{kind, "flip-sign-byte", auths, flip(sb, 0), cred(0, sign(sb)), nil, parity.ExpectReject})

	sb = g.signBytes(kind, "flip-sig-byte")
	g.add(caseSpec{kind, "flip-sig-byte", auths, sb, cred(0, flip(sign(sb), 10)), nil, parity.ExpectReject})

	sb = g.signBytes(kind, "invalid-pubkey-prefix")
	g.add(caseSpec{kind, "invalid-pubkey-prefix", auths, sb, cred(2, sign(sb)), nil, parity.ExpectReject})
	return nil
}

func compact64(sig *secpecdsa.Signature) []byte {
	r, s := sig.R(), sig.S()
	rb, sb := r.Bytes(), s.Bytes()
	return append(rb[:], sb[:]...)
}

func highS(sig []byte, n *big.Int) []byte {
	s := new(big.Int).SetBytes(sig[32:])
	s.Sub(n, s)
	out := append([]byte{}, sig[:32]...)
	return append(out, s.FillBytes(make([]byte, 32))...)
}

func hash160(pubkey []byte) []byte {
	sum := sha256.Sum256(pubkey)
	h := ripemd160.New() //nolint:gosec // see import
	h.Write(sum[:])
	return h.Sum(nil)
}

// ---------------------------------------------------------------- Ed25519

// zip215Vector is a small-order public key and a signature with a
// non-canonical R encoding (y = p + 1) and s = 0. ZIP-215 verification
// accepts it for every message. Source: github.com/hdevalence/ed25519consensus
// v0.2.0, zip215_test.go lines 82-83.
var zip215Vector = struct{ vk, sig string }{
	"0100000000000000000000000000000000000000000000000000000000000000",
	"eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f0000000000000000000000000000000000000000000000000000000000000000",
}

func (g *gen) ed25519() error {
	const kind = "Ed25519"
	key := ed25519.NewKeyFromSeed(seed("ed25519"))
	vk, err := hexBytes(zip215Vector.vk)
	if err != nil {
		return err
	}
	edgeSig, err := hexBytes(zip215Vector.sig)
	if err != nil {
		return err
	}
	auths := map[string]json.RawMessage{
		"0": authJSON(kind, map[string]any{"pubkey": []byte(key.Public().(ed25519.PublicKey))}),
		"1": authJSON(kind, map[string]any{"pubkey": vk}),
	}
	sign := func(msg []byte) []byte {
		h := sha256.Sum256(msg)
		return ed25519.Sign(key, h[:])
	}

	sb := g.signBytes(kind, "valid")
	g.add(caseSpec{kind, "valid", auths, sb, cred(0, sign(sb)), nil, parity.ExpectAccept})
	sb = g.signBytes(kind, "flip-sign-byte")
	g.add(caseSpec{kind, "flip-sign-byte", auths, flip(sb, 0), cred(0, sign(sb)), nil, parity.ExpectReject})
	sb = g.signBytes(kind, "flip-sig-byte")
	g.add(caseSpec{kind, "flip-sig-byte", auths, sb, cred(0, flip(sign(sb), 40)), nil, parity.ExpectReject})
	sb = g.signBytes(kind, "zip215-noncanonical-r")
	g.add(caseSpec{kind, "zip215-noncanonical-r", auths, sb, cred(1, edgeSig), nil, parity.ExpectAccept})
	return nil
}

func hexBytes(s string) ([]byte, error) {
	out := make([]byte, len(s)/2)
	for i := range out {
		v, err := strconv.ParseUint(s[2*i:2*i+2], 16, 8)
		if err != nil {
			return nil, err
		}
		out[i] = byte(v)
	}
	return out, nil
}

// ---------------------------------------------------------------- EthWallet

func (g *gen) ethWallet() error {
	const kind = "EthWallet"
	key := secp256k1.PrivKeyFromBytes(seed("ethwallet"))
	pub := key.PubKey().SerializeUncompressed()
	addr := keccak(pub[1:])[12:]
	hexAddr := fmt.Sprintf("%x", addr)
	other := keccak([]byte("another address"))[12:]
	auths := map[string]json.RawMessage{
		"0": authJSON(kind, map[string]any{"address": "0x" + hexAddr}),
		"1": authJSON(kind, map[string]any{"address": "0x" + strings.ToUpper(hexAddr)}),
		"2": authJSON(kind, map[string]any{"address": "0X" + hexAddr}),
		"3": authJSON(kind, map[string]any{"address": hexAddr}),
		"4": authJSON(kind, map[string]any{"address": fmt.Sprintf("0x%x", other)}),
	}
	// sign returns a 65-byte r || s || recid signature over the EIP-191
	// personal-message hash of msg.
	sign := func(msg []byte) []byte {
		h := keccak([]byte(fmt.Sprintf("\x19Ethereum Signed Message:\n%d%s", len(msg), msg)))
		c := secpecdsa.SignCompact(key, h, false) // [27+recid] || r || s
		return append(append([]byte{}, c[1:]...), c[0]-27)
	}
	// signWithRecID varies the sign bytes until the signature's recovery id
	// is recid, so that both v parities are covered.
	signWithRecID := func(variant string, recid byte) ([]byte, []byte) {
		for i := 0; ; i++ {
			sb := g.signBytes(kind, fmt.Sprintf("%s/%d", variant, i))
			if sig := sign(sb); sig[64] == recid {
				return sb, sig
			}
		}
	}
	withV := func(sig []byte, v byte) []byte {
		out := append([]byte{}, sig...)
		out[64] = v
		return out
	}

	for _, v := range []byte{27, 28, 0, 1} {
		sb, sig := signWithRecID(fmt.Sprintf("v%d", v), v%27)
		g.add(caseSpec{kind, fmt.Sprintf("valid-v%d", v), auths, sb, cred(0, withV(sig, v)), nil, parity.ExpectAccept})
	}
	sb, sig := signWithRecID("v29", 0)
	g.add(caseSpec{kind, "v29", auths, sb, cred(0, withV(sig, 29)), nil, parity.ExpectReject})

	sb = g.signBytes(kind, "wrong-address")
	g.add(caseSpec{kind, "wrong-address", auths, sb, cred(4, sign(sb)), nil, parity.ExpectReject})

	sb = g.signBytes(kind, "flip-sign-byte")
	g.add(caseSpec{kind, "flip-sign-byte", auths, flip(sb, 0), cred(0, sign(sb)), nil, parity.ExpectReject})

	sb = g.signBytes(kind, "address-uppercase-hex")
	g.add(caseSpec{kind, "address-uppercase-hex", auths, sb, cred(1, sign(sb)), nil, parity.ExpectAccept})

	strict := strictEthAddress[g.code.label]
	sb = g.signBytes(kind, "address-0X-prefix")
	expect := parity.ExpectAccept
	if strict {
		expect = parity.ExpectReject
	}
	g.add(caseSpec{kind, "address-0X-prefix", auths, sb, cred(2, sign(sb)), nil, expect})

	sb = g.signBytes(kind, "address-no-prefix")
	g.add(caseSpec{kind, "address-no-prefix", auths, sb, cred(3, sign(sb)), nil, parity.ExpectReject})
	return nil
}

func keccak(b []byte) []byte {
	h := sha3.NewLegacyKeccak256()
	h.Write(b)
	return h.Sum(nil)
}

// ---------------------------------------------------------------- Jwt

func (g *gen) jwt() error {
	const kind = "Jwt"
	key, err := deterministicRSA(seed("jwt-rsa"), 2048)
	if err != nil {
		return err
	}
	jwkJSON := fmt.Sprintf(`{"kty":"RSA","alg":"RS256","use":"sig","n":"%s","e":"AQAB"}`,
		base64.RawURLEncoding.EncodeToString(key.N.Bytes()))
	audiences := map[string]string{jwtAudience: jwkJSON}
	auths := map[string]json.RawMessage{
		"0": authJSON(kind, map[string]any{"aud": jwtAudience, "sub": jwtSubject}),
	}
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	sign := func(headerB64, payloadB64 string) string {
		digest := sha256.Sum256([]byte(headerB64 + "." + payloadB64))
		sig, err := rsa.SignPKCS1v15(nil, key, crypto.SHA256, digest[:])
		if err != nil {
			panic(err)
		}
		return base64.RawURLEncoding.EncodeToString(sig)
	}
	claims := func(txHash string, iat, exp time.Time, extra string) string {
		return fmt.Sprintf(`{"aud":"%s","sub":"%s","iat":%d,"nbf":%d,"exp":%d,"transaction_hash":"%s"%s}`,
			jwtAudience, jwtSubject, iat.Unix(), iat.Unix(), exp.Unix(), txHash, extra)
	}
	txHash := func(sb []byte) string {
		h := sha256.Sum256(sb)
		return base64.StdEncoding.EncodeToString(h[:])
	}
	token := func(payload string) string {
		p := base64.RawURLEncoding.EncodeToString([]byte(payload))
		return header + "." + p + "." + sign(header, p)
	}
	iat, exp := blockTime.Add(-time.Minute), blockTime.Add(time.Hour)
	add := func(variant string, sb []byte, tok string, expect string) {
		g.add(caseSpec{kind, variant, auths, sb, cred(0, []byte(tok)), audiences, expect})
	}

	sb := g.signBytes(kind, "valid")
	add("valid", sb, token(claims(txHash(sb), iat, exp, "")), parity.ExpectAccept)

	sb = g.signBytes(kind, "wrong-hash")
	add("wrong-hash", sb, token(claims(txHash([]byte("other")), iat, exp, "")), parity.ExpectReject)

	sb = g.signBytes(kind, "non-utf8")
	tok := token(claims(txHash(sb), iat, exp, ""))
	add("non-utf8", sb, tok[:10]+"\x80"+tok[10:], parity.ExpectReject)

	sb = g.signBytes(kind, "padded-payload")
	p := base64.URLEncoding.EncodeToString([]byte(claims(txHash(sb), iat, exp, " ")))
	if !strings.HasSuffix(p, "=") {
		return fmt.Errorf("padded-payload: payload encoding %q has no padding", p)
	}
	add("padded-payload", sb, header+"."+p+"."+sign(header, p), parity.ExpectReject)

	sb = g.signBytes(kind, "noncanonical-hash-bits")
	h := txHash(sb) // 44 characters ending in one '='; the last data character carries 2 unused bits
	last := strings.IndexByte(base64Alphabet, h[42])
	h = h[:42] + string(base64Alphabet[last|0x01]) + "="
	if h == txHash(sb) {
		return fmt.Errorf("noncanonical-hash-bits: encoding did not change")
	}
	add("noncanonical-hash-bits", sb, token(claims(h, iat, exp, "")), parity.ExpectReject)

	sb = g.signBytes(kind, "duplicate-hash-claim")
	add("duplicate-hash-claim", sb, token(claims(txHash(sb), iat, exp, `,"transaction_hash":"`+txHash(sb)+`"`)), parity.ExpectReject)

	sb = g.signBytes(kind, "expired")
	add("expired", sb, token(claims(txHash(sb), blockTime.Add(-2*time.Hour), blockTime.Add(-time.Hour), "")), parity.ExpectReject)

	sb = g.signBytes(kind, "jws-json-serialization")
	p = base64.RawURLEncoding.EncodeToString([]byte(claims(txHash(sb), iat, exp, "")))
	jsonJWS := fmt.Sprintf(`{"payload":"%s","protected":"%s","signature":"%s"}`, p, header, sign(header, p))
	add("jws-json-serialization", sb, jsonJWS, parity.ExpectReject)
	return nil
}

const base64Alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"

// drbg is a deterministic byte stream: SHA-256(seed || counter) blocks.
type drbg struct {
	seed []byte
	ctr  uint64
	buf  []byte
}

func (d *drbg) fill(p []byte) {
	for n := 0; n < len(p); {
		if len(d.buf) == 0 {
			var c [8]byte
			binary.BigEndian.PutUint64(c[:], d.ctr)
			d.ctr++
			sum := sha256.Sum256(append(append([]byte{}, d.seed...), c[:]...))
			d.buf = sum[:]
		}
		k := copy(p[n:], d.buf)
		d.buf = d.buf[k:]
		n += k
	}
}

// deterministicRSA derives an RSA key from seed (e = 65537), so the corpus
// is reproducible; rsa.GenerateKey is randomized on purpose.
func deterministicRSA(seed []byte, bits int) (*rsa.PrivateKey, error) {
	r := &drbg{seed: seed}
	e := big.NewInt(65537)
	prime := func() *big.Int {
		buf := make([]byte, bits/16)
		for {
			r.fill(buf)
			buf[0] |= 0xc0
			buf[len(buf)-1] |= 0x01
			p := new(big.Int).SetBytes(buf)
			if p.ProbablyPrime(32) && new(big.Int).GCD(nil, nil, new(big.Int).Sub(p, big.NewInt(1)), e).Cmp(big.NewInt(1)) == 0 {
				return p
			}
		}
	}
	p, q := prime(), prime()
	if p.Cmp(q) == 0 {
		return nil, fmt.Errorf("equal primes")
	}
	n := new(big.Int).Mul(p, q)
	phi := new(big.Int).Mul(new(big.Int).Sub(p, big.NewInt(1)), new(big.Int).Sub(q, big.NewInt(1)))
	d := new(big.Int).ModInverse(e, phi)
	key := &rsa.PrivateKey{
		PublicKey: rsa.PublicKey{N: n, E: 65537},
		D:         d,
		Primes:    []*big.Int{p, q},
	}
	if err := key.Validate(); err != nil {
		return nil, err
	}
	key.Precompute()
	return key, nil
}

// ---------------------------------------------------------------- Secp256R1

func (g *gen) secp256r1() error {
	const kind = "Secp256R1"
	curve := elliptic.P256()
	d := new(big.Int).Mod(new(big.Int).SetBytes(seed("secp256r1")), curve.Params().N)
	x, y := curve.ScalarBaseMult(d.FillBytes(make([]byte, 32)))
	uncompressed := elliptic.Marshal(curve, x, y) //nolint:staticcheck // SEC1 encoding is what the contract parses
	compressed := elliptic.MarshalCompressed(curve, x, y)
	auths := map[string]json.RawMessage{
		"0": authJSON(kind, map[string]any{"pubkey": uncompressed}),
		"1": authJSON(kind, map[string]any{"pubkey": compressed}),
	}
	// the contract passes sha256(sign bytes) to p256's verify, which hashes it again
	doubleHash := func(sb []byte) []byte {
		h1 := sha256.Sum256(sb)
		h2 := sha256.Sum256(h1[:])
		return h2[:]
	}
	singleHash := func(sb []byte) []byte {
		h := sha256.Sum256(sb)
		return h[:]
	}

	sb := g.signBytes(kind, "valid")
	g.add(caseSpec{kind, "valid", auths, sb, cred(0, p256Sign(d, doubleHash(sb))), nil, parity.ExpectAccept})

	sb = g.signBytes(kind, "single-hash")
	g.add(caseSpec{kind, "single-hash", auths, sb, cred(0, p256Sign(d, singleHash(sb))), nil, parity.ExpectReject})

	sb = g.signBytes(kind, "high-s")
	g.add(caseSpec{kind, "high-s", auths, sb, cred(0, highS(p256Sign(d, doubleHash(sb)), curve.Params().N)), nil, parity.ExpectAccept})

	sb = g.signBytes(kind, "compressed-pubkey")
	g.add(caseSpec{kind, "compressed-pubkey", auths, sb, cred(1, p256Sign(d, doubleHash(sb))), nil, parity.ExpectAccept})

	sb = g.signBytes(kind, "r-zero")
	sig := p256Sign(d, doubleHash(sb))
	copy(sig[:32], make([]byte, 32))
	g.add(caseSpec{kind, "r-zero", auths, sb, cred(0, sig), nil, parity.ExpectReject})
	return nil
}

// p256Sign returns a low-S P-256 ECDSA signature r || s over digest with a
// nonce derived from the key and digest (deterministic, not RFC 6979).
func p256Sign(d *big.Int, digest []byte) []byte {
	curve := elliptic.P256()
	n := curve.Params().N
	z := new(big.Int).SetBytes(digest)
	for ctr := byte(0); ; ctr++ {
		mac := hmac.New(sha256.New, d.FillBytes(make([]byte, 32)))
		mac.Write(digest)
		mac.Write([]byte{ctr})
		k := new(big.Int).Mod(new(big.Int).SetBytes(mac.Sum(nil)), n)
		if k.Sign() == 0 {
			continue
		}
		rx, _ := curve.ScalarBaseMult(k.FillBytes(make([]byte, 32)))
		r := new(big.Int).Mod(rx, n)
		if r.Sign() == 0 {
			continue
		}
		s := new(big.Int).Mul(r, d)
		s.Add(s, z)
		s.Mul(s, new(big.Int).ModInverse(k, n))
		s.Mod(s, n)
		if s.Sign() == 0 {
			continue
		}
		if s.Cmp(new(big.Int).Rsh(n, 1)) > 0 {
			s.Sub(n, s)
		}
		return append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...)
	}
}

// ---------------------------------------------------------------- Passkey

func (g *gen) passkey() error {
	const kind = "Passkey"
	curve := elliptic.P256()
	d := new(big.Int).Mod(new(big.Int).SetBytes(seed("passkey")), curve.Params().N)
	x, y := curve.ScalarBaseMult(d.FillBytes(make([]byte, 32)))
	coseKey, err := webauthncbor.Marshal(webauthncose.EC2PublicKeyData{
		PublicKeyData: webauthncose.PublicKeyData{
			KeyType:   int64(webauthncose.EllipticKey),
			Algorithm: int64(webauthncose.AlgES256),
		},
		Curve:  int64(webauthncose.P256),
		XCoord: x.FillBytes(make([]byte, 32)),
		YCoord: y.FillBytes(make([]byte, 32)),
	})
	if err != nil {
		return err
	}
	credID := seed("passkey-credential-id")[:16]
	credential, err := json.Marshal(webauthn.Credential{
		ID:              credID,
		PublicKey:       coseKey,
		AttestationType: "none",
		Transport:       []protocol.AuthenticatorTransport{protocol.Internal},
		Authenticator:   webauthn.Authenticator{AAGUID: make([]byte, 16)},
	})
	if err != nil {
		return err
	}
	auths := map[string]json.RawMessage{
		"0": authJSON(kind, map[string]any{"url": rpOrigin, "passkey": credential}),
	}
	challenge := func(sb []byte) string {
		h := sha256.Sum256(sb)
		return base64.RawURLEncoding.EncodeToString([]byte(base64.StdEncoding.EncodeToString(h[:])))
	}
	assertion := func(challenge, origin string) ([]byte, error) {
		clientData, err := json.Marshal(map[string]any{"type": "webauthn.get", "challenge": challenge, "origin": origin})
		if err != nil {
			return nil, err
		}
		rpIDHash := sha256.Sum256([]byte("xion.test"))
		authData := append(append([]byte{}, rpIDHash[:]...), 0x05, 0, 0, 0, 1) // UP | UV, counter 1
		cdHash := sha256.Sum256(clientData)
		digest := sha256.Sum256(append(append([]byte{}, authData...), cdHash[:]...))
		raw := p256Sign(d, digest[:])
		der, err := asn1.Marshal(struct{ R, S *big.Int }{new(big.Int).SetBytes(raw[:32]), new(big.Int).SetBytes(raw[32:])})
		if err != nil {
			return nil, err
		}
		b64 := base64.RawURLEncoding.EncodeToString
		return json.Marshal(map[string]any{
			"id":    b64(credID),
			"rawId": b64(credID),
			"type":  "public-key",
			"response": map[string]any{
				"clientDataJSON":    b64(clientData),
				"authenticatorData": b64(authData),
				"signature":         b64(der),
			},
		})
	}
	add := func(variant string, sb, data []byte, expect string) {
		g.add(caseSpec{kind, variant, auths, sb, cred(0, data), nil, expect})
	}

	sb := g.signBytes(kind, "valid")
	data, err := assertion(challenge(sb), rpOrigin)
	if err != nil {
		return err
	}
	add("valid", sb, data, parity.ExpectAccept)

	sb = g.signBytes(kind, "other-challenge")
	if data, err = assertion(challenge([]byte("other sign bytes")), rpOrigin); err != nil {
		return err
	}
	add("other-challenge", sb, data, parity.ExpectReject)

	sb = g.signBytes(kind, "other-origin")
	if data, err = assertion(challenge(sb), "https://other.test"); err != nil {
		return err
	}
	add("other-origin", sb, data, parity.ExpectReject)

	sb = g.signBytes(kind, "corrupt-signature")
	if data, err = assertion(challenge(sb), rpOrigin); err != nil {
		return err
	}
	var parsed map[string]any
	if err := json.Unmarshal(data, &parsed); err != nil {
		return err
	}
	resp := parsed["response"].(map[string]any)
	sig, err := base64.RawURLEncoding.DecodeString(resp["signature"].(string))
	if err != nil {
		return err
	}
	resp["signature"] = base64.RawURLEncoding.EncodeToString(flip(sig, len(sig)-1))
	if data, err = json.Marshal(parsed); err != nil {
		return err
	}
	add("corrupt-signature", sb, data, parity.ExpectReject)

	sb = g.signBytes(kind, "empty-assertion")
	add("empty-assertion", sb, bytes.Repeat([]byte(" "), 64), parity.ExpectReject)
	return nil
}

// ---------------------------------------------------------------- envelope

// envelope covers the checks before_tx makes ahead of any authenticator: the
// credential length and the authenticator id.
func (g *gen) envelope() error {
	const kind = "Envelope"
	key := secp256k1.PrivKeyFromBytes(seed("envelope"))
	auths := map[string]json.RawMessage{
		"0": authJSON("Secp256K1", map[string]any{"pubkey": key.PubKey().SerializeCompressed()}),
	}
	sign := func(msg []byte) []byte {
		h := sha256.Sum256(msg)
		return compact64(secpecdsa.Sign(key, h[:]))
	}
	sb := g.signBytes(kind, "short-credential")
	g.add(caseSpec{kind, "short-credential", auths, sb, cred(0, sign(sb))[:64], nil, parity.ExpectReject})
	sb = g.signBytes(kind, "missing-id")
	g.add(caseSpec{kind, "missing-id", auths, sb, cred(9, sign(sb)), nil, parity.ExpectReject})
	return nil
}
