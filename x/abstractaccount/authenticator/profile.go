package authenticator

import (
	"encoding/hex"
)

// Profile captures behaviour that is compiled into a specific deployed code.
type Profile struct {
	Name     string // e.g. "mainnet-5"
	Checksum []byte
	// EthAddressStrict: true = require "0x" prefix and length 42, lowercase before hex decode (code 55 source);
	// false = hex-decode address[2:] as-is, reject if len(address) < 2 (code 5/1 source).
	EthAddressStrict bool
	// PasskeyDisabled: the code refuses every Passkey credential before
	// verifying it (mainnet code 5 panics on every Passkey credential).
	PasskeyDisabled bool
	// JWTQueryBroken: true = the code decodes the x/jwk ValidateJWT response
	// into a type whose field name the chain's response does not use, so the
	// contract rejects every Jwt credential once x/jwk has answered.
	JWTQueryBroken bool
	// ZKEmail: true when the code's authenticator type has a ZKEmail variant.
	// A code without it fails to load a stored ZKEmail authenticator.
	ZKEmail bool
}

// jwtQueryBroken names the codes whose Profile.JWTQueryBroken is set.
var jwtQueryBroken = map[string]bool{"mainnet-1": true}

// profiles lists every deployed account code native verification knows,
// keyed by the hex of its checksum. The EthAddressStrict and ZKEmail values
// follow the deployed bytes; the parity tests pin each one against the
// contract.
var profiles = map[string]Profile{}

func init() {
	for _, p := range []struct {
		name, checksum string
		ethStrict      bool
		zkEmail        bool
	}{
		{"mainnet-1", "5e0f49f9686fad66c132031ec6a43ec63ad84a2b6c8a35c555542ac84fc03708", false, false},
		{"mainnet-5", "fefa4d0c57f6ca47a5d89c6f077a176d26027db4eefa758a929dd4c4aaf17d1b", false, false},
		{"mainnet-55", "6fd7aa76aa9ed8e6f55d16093ee64611ccfb9743ac5a07b71ad4acb342af0ebf", true, false},
		{"testnet-1", "fc06f022c95172f54ad05bc07214f50572cdf684459eadd4f58a765524567db8", true, false},
		{"testnet-21", "d60581309eadf27a366f35eeffe364c40ce49f0bb4165a5ad03c1104983bf82f", false, false},
		{"testnet-95", "2b762f3ac65381f39dff37e08f5a0ccd7ab0e6c72e33cf4636f2261136f329bc", true, false},
		{"testnet-1880", "d27a379ff65eb47a9e538e3a3d46101de2a6c0b86ba3d0bf014c0403849414e6", true, true},
	} {
		checksum, err := hex.DecodeString(p.checksum)
		if err != nil || len(checksum) != 32 {
			panic("authenticator: malformed profile checksum for " + p.name)
		}
		profiles[p.checksum] = Profile{
			Name: p.name, Checksum: checksum, EthAddressStrict: p.ethStrict,
			JWTQueryBroken: jwtQueryBroken[p.name], ZKEmail: p.zkEmail,
		}
	}

	// codes that refuse every Passkey credential
	for _, checksum := range []string{
		"fefa4d0c57f6ca47a5d89c6f077a176d26027db4eefa758a929dd4c4aaf17d1b", // mainnet-5
	} {
		p, ok := profiles[checksum]
		if !ok {
			panic("authenticator: no profile for checksum " + checksum)
		}
		p.PasskeyDisabled = true
		profiles[checksum] = p
	}
}

// ProfileForChecksum returns the profile of a known account code. Unknown checksums return ok=false.
func ProfileForChecksum(checksum []byte) (Profile, bool) {
	p, ok := profiles[hex.EncodeToString(checksum)]
	if !ok {
		return Profile{}, false
	}
	p.Checksum = append([]byte(nil), p.Checksum...)
	return p, true
}
