package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/burnt-labs/xion/x/abstractaccount/internal/parity"
	dkimtypes "github.com/burnt-labs/xion/x/dkim/types"
)

// ZKEmail cases come from the e2e proofs: Groth16 proofs of DKIM-signed email
// replies, made with the email circuit whose verifying key the chain's
// default genesis (and xion-testnet-2) carries. Each proof commits to the
// unpadded URL-safe base64 of the sign bytes it authorizes, so the sign bytes
// of a case are read back from the proof's public inputs.

// zkEmailDKIMKey is the DKIM key of the domain the e2e proofs were made for.
var zkEmailDKIMKey = parity.DKIMPubKey{
	Domain:   "gmail.com",
	Selector: "selector1",
	PubKey:   "MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAntvSKT1hkqhKe0xcaZ0x+QbouDsJuBfby/S82jxsoC/SodmfmVs2D1KAH3mi1AqdMdU12h2VfETeOJkgGYq5ljd996AJ7ud2SyOLQmlhaNHH7Lx+Mdab8/zDN1SdxPARDgcM7AsRECHwQ15R20FaKUABGu4NTbR2fDKnYwiq5jQyBkLWP+LgGOgfUF4T4HZb2PY2bQtEP6QeqOtcW4rrsH24L7XhD+HSZb1hsitrE0VPbhJzxDwI4JF815XMnSVjZgYUXP8CxI1Y0FONlqtQYgsorZ9apoW1KPQe8brSSlRsi9sXB/tu56LmG7tEDNmrZ5XUwQYUUADBOu7t1niwXwIDAQAB",
}

// zkEmailHost is the sender address the e2e proofs reveal.
const zkEmailHost = "kushal@burnt.com"

type zkProof struct {
	PiA      []string   `json:"pi_a"`
	PiB      [][]string `json:"pi_b"`
	PiC      []string   `json:"pi_c"`
	Protocol string     `json:"protocol"`
	Curve    string     `json:"curve"`
}

type zkCredential struct {
	Proof        zkProof  `json:"proof"`
	PublicInputs []string `json:"publicInputs"`
}

func (c zkCredential) clone() zkCredential {
	out := zkCredential{Proof: c.Proof}
	out.Proof.PiA = append([]string{}, c.Proof.PiA...)
	out.Proof.PiC = append([]string{}, c.Proof.PiC...)
	out.Proof.PiB = nil
	for _, row := range c.Proof.PiB {
		out.Proof.PiB = append(out.Proof.PiB, append([]string{}, row...))
	}
	out.PublicInputs = append([]string{}, c.PublicInputs...)
	return out
}

func (c zkCredential) json() []byte {
	bz, err := json.Marshal(c)
	if err != nil {
		panic(err)
	}
	return bz
}

type zkFixture struct {
	label string
	cred  zkCredential
}

// zkEmailFixtures reads the e2e proofs that use the 88-input email circuit.
func zkEmailFixtures() ([]zkFixture, error) {
	dir := filepath.Join(parity.PackageDir(), "..", "..", "..", "..", "e2e_tests", "testdata", "keys")
	var out []zkFixture
	for _, f := range []struct{ label, file string }{
		{"valid", "zk-transaction.json"},
		{"valid-registration", "zk-auth.json"},
	} {
		bz, err := os.ReadFile(filepath.Join(dir, f.file))
		if err != nil {
			return nil, err
		}
		var c zkCredential
		if err := json.Unmarshal(bz, &c); err != nil {
			return nil, fmt.Errorf("%s: %w", f.file, err)
		}
		out = append(out, zkFixture{f.label, c})
	}
	bz, err := os.ReadFile(filepath.Join(dir, "all_auth_proof.json"))
	if err != nil {
		return nil, err
	}
	var all map[string]zkCredential
	if err := json.Unmarshal(bz, &all); err != nil {
		return nil, fmt.Errorf("all_auth_proof.json: %w", err)
	}
	for _, k := range []string{"Secp256K1", "Ed25519"} {
		c, ok := all[k]
		if !ok {
			return nil, fmt.Errorf("all_auth_proof.json: no %s proof", k)
		}
		out = append(out, zkFixture{"valid-add-" + strings.ToLower(k), c})
	}
	return out, nil
}

// zkSignBytes returns the sign bytes a proof commits to.
func zkSignBytes(c zkCredential) ([]byte, error) {
	r := dkimtypes.DefaultPublicInputIndices().TxBytesRange
	if uint64(len(c.PublicInputs)) < r.End {
		return nil, fmt.Errorf("proof has %d public inputs", len(c.PublicInputs))
	}
	parts, err := dkimtypes.ConvertStringArrayToBigInt(c.PublicInputs[r.Start:r.End])
	if err != nil {
		return nil, err
	}
	command, err := dkimtypes.ConvertBigIntArrayToString(parts)
	if err != nil {
		return nil, err
	}
	return base64.RawURLEncoding.DecodeString(command)
}

func (g *gen) zkEmail() error {
	const kind = "ZKEmail"
	fixtures, err := zkEmailFixtures()
	if err != nil {
		return err
	}
	salt := fixtures[0].cred.PublicInputs[dkimtypes.DefaultEmailHashIndex]
	for _, f := range fixtures {
		if f.cred.PublicInputs[dkimtypes.DefaultEmailHashIndex] != salt {
			return fmt.Errorf("zkemail fixture %s has another email salt", f.label)
		}
	}
	stored := func(salt string, hosts []string) json.RawMessage {
		return authJSON(kind, map[string]any{"email_salt": salt, "allowed_email_hosts": hosts})
	}
	auths := map[string]json.RawMessage{
		"1": stored(salt, []string{zkEmailHost, "zkauth+testnet@zk.burnt.com"}),
		"2": stored("1", []string{zkEmailHost}),
		"3": stored(salt, []string{"zkauth+testnet@zk.burnt.com"}),
		"4": stored(salt, []string{}),
		"5": authJSON(kind, map[string]any{"email_salt": salt}),
	}
	dkim := []parity.DKIMPubKey{zkEmailDKIMKey}
	add := func(variant string, sb, credBytes []byte, expect string) {
		g.add(caseSpec{kind, variant, auths, sb, credBytes, nil, expect})
		g.cases[len(g.cases)-1].DKIMPubKeys = dkim
	}

	var base zkCredential
	var baseSB []byte
	for i, f := range fixtures {
		sb, err := zkSignBytes(f.cred)
		if err != nil {
			return fmt.Errorf("zkemail fixture %s: %w", f.label, err)
		}
		if i == 0 {
			base, baseSB = f.cred, sb
		}
		add(f.label, sb, cred(1, f.cred.json()), parity.ExpectAccept)
	}
	if !g.hasZKEmail() {
		// codes without the ZKEmail variant reject every stored ZKEmail
		// authenticator; the valid proofs above are recorded in
		// contractVerdicts
		return nil
	}

	valid := base.json()
	mutate := func(f func(c *zkCredential)) []byte {
		c := base.clone()
		f(&c)
		return c.json()
	}
	replaceOnce := func(old, repl string) []byte {
		s := string(valid)
		if !strings.Contains(s, old) {
			panic("zkemail mutation: " + old + " not found")
		}
		return []byte(strings.Replace(s, old, repl, 1))
	}

	// rejected by the deployed code
	add("flipped-sign-bytes", flip(baseSB, 10), cred(1, valid), parity.ExpectReject)
	add("wrong-email-salt", baseSB, cred(2, valid), parity.ExpectReject)
	add("host-not-allowed", baseSB, cred(3, valid), parity.ExpectReject)
	add("no-allowed-hosts", baseSB, cred(4, valid), parity.ExpectReject)
	add("stored-without-hosts", baseSB, cred(5, valid), parity.ExpectReject)
	add("tampered-proof", baseSB, cred(1, mutate(func(c *zkCredential) { c.Proof.PiA[0] = c.Proof.PiA[1] })), parity.ExpectReject)
	add("tampered-public-input", baseSB, cred(1, mutate(func(c *zkCredential) { c.PublicInputs[10] = "1" })), parity.ExpectReject)
	add("extra-public-input", baseSB, cred(1, mutate(func(c *zkCredential) { c.PublicInputs = append(c.PublicInputs, "0") })), parity.ExpectReject)
	add("email-hash-leading-zero", baseSB, cred(1, mutate(func(c *zkCredential) {
		c.PublicInputs[dkimtypes.DefaultEmailHashIndex] = "0" + c.PublicInputs[dkimtypes.DefaultEmailHashIndex]
	})), parity.ExpectReject)
	add("trailing-garbage", baseSB, cred(1, append(append([]byte{}, valid...), 'x')), parity.ExpectReject)
	add("duplicate-field", baseSB, cred(1, replaceOnce(`"pi_a"`, `"protocol":"groth16","pi_a"`)), parity.ExpectReject)
	add("missing-protocol", baseSB, cred(1, replaceOnce(`,"protocol":"groth16"`, ``)), parity.ExpectReject)
	add("invalid-utf8", baseSB, cred(1, replaceOnce(`"pi_a"`, "\"note\":\"\xff\",\"pi_a\"")), parity.ExpectReject)
	add("lone-surrogate", baseSB, cred(1, replaceOnce(`"pi_a"`, `"note":"\ud800","pi_a"`)), parity.ExpectReject)
	add("truncated", baseSB, cred(1, valid[:len(valid)-1]), parity.ExpectReject)
	add("short-pi-a", baseSB, cred(1, mutate(func(c *zkCredential) { c.Proof.PiA = c.Proof.PiA[:2] })), parity.ExpectReject)

	// accepted by the deployed code and in canonical form
	add("pretty-printed", baseSB, cred(1, pretty(valid)), parity.ExpectAccept)
	add("sorted-keys", baseSB, cred(1, sortedKeys(valid)), parity.ExpectAccept)

	// accepted by the deployed code but not in canonical form: native
	// verification rejects these
	add("noncanonical-trailing-newline", baseSB, cred(1, append(append([]byte{}, valid...), '\n')), parity.ExpectAccept)
	add("noncanonical-leading-space", baseSB, cred(1, append([]byte(" "), valid...)), parity.ExpectAccept)
	add("noncanonical-extra-proof-field", baseSB, cred(1, replaceOnce(`"pi_a"`, `"note":"x","pi_a"`)), parity.ExpectAccept)
	add("noncanonical-extra-field", baseSB, cred(1, replaceOnce(`{"proof"`, `{"note":1,"proof"`)), parity.ExpectAccept)
	add("noncanonical-escaped-string", baseSB, cred(1, replaceOnce(`"groth16"`, `"gr\u006fth16"`)), parity.ExpectAccept)
	add("noncanonical-protocol", baseSB, cred(1, mutate(func(c *zkCredential) { c.Proof.Protocol = "plonk" })), parity.ExpectAccept)
	// contract: curve is optional
	add("noncanonical-missing-curve", baseSB, cred(1, replaceOnce(`,"curve":"bn128"`, ``)), parity.ExpectAccept)
	add("noncanonical-curve", baseSB, cred(1, mutate(func(c *zkCredential) { c.Proof.Curve = "bls12381" })), parity.ExpectAccept)
	add("noncanonical-projective-z", baseSB, cred(1, mutate(func(c *zkCredential) { c.Proof.PiA[2] = "2" })), parity.ExpectAccept)
	add("noncanonical-coordinate-leading-zero", baseSB, cred(1, mutate(func(c *zkCredential) { c.Proof.PiA[0] = "0" + c.Proof.PiA[0] })), parity.ExpectAccept)
	add("noncanonical-input-leading-zero", baseSB, cred(1, mutate(func(c *zkCredential) { c.PublicInputs[12] = "0" + c.PublicInputs[12] })), parity.ExpectAccept)
	add("noncanonical-input-plus-sign", baseSB, cred(1, mutate(func(c *zkCredential) { c.PublicInputs[12] = "+" + c.PublicInputs[12] })), parity.ExpectAccept)
	add("noncanonical-input-hex", baseSB, cred(1, mutate(func(c *zkCredential) { c.PublicInputs[69] = "0x" + c.PublicInputs[69] })), parity.ExpectAccept)
	return nil
}

func (g *gen) hasZKEmail() bool { return g.code.label == "testnet-1880" }

// pretty re-indents JSON with tabs and CRLF line ends.
func pretty(bz []byte) []byte {
	out, err := json.MarshalIndent(orderedCredential(bz), "", "\t")
	if err != nil {
		panic(err)
	}
	return []byte(strings.ReplaceAll(string(out), "\n", "\r\n"))
}

// orderedCredential decodes a credential into its struct, so that it
// re-encodes with the fields in declaration order.
func orderedCredential(bz []byte) zkCredential {
	var c zkCredential
	if err := json.Unmarshal(bz, &c); err != nil {
		panic(err)
	}
	return c
}

// sortedKeys re-encodes JSON with every object's keys in lexical order.
func sortedKeys(bz []byte) []byte {
	var v any
	if err := json.Unmarshal(bz, &v); err != nil {
		panic(err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return out
}
