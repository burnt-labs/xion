package authenticator

import (
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestProfileForChecksum(t *testing.T) {
	cases := []struct {
		checksum  string
		name      string
		ethStrict bool
		zkEmail   bool
	}{
		{"5e0f49f9686fad66c132031ec6a43ec63ad84a2b6c8a35c555542ac84fc03708", "mainnet-1", false, false},
		{"fefa4d0c57f6ca47a5d89c6f077a176d26027db4eefa758a929dd4c4aaf17d1b", "mainnet-5", false, false},
		{"6fd7aa76aa9ed8e6f55d16093ee64611ccfb9743ac5a07b71ad4acb342af0ebf", "mainnet-55", true, false},
		{"fc06f022c95172f54ad05bc07214f50572cdf684459eadd4f58a765524567db8", "testnet-1", true, false},
		{"d60581309eadf27a366f35eeffe364c40ce49f0bb4165a5ad03c1104983bf82f", "testnet-21", false, false},
		{"2b762f3ac65381f39dff37e08f5a0ccd7ab0e6c72e33cf4636f2261136f329bc", "testnet-95", true, false},
		{"d27a379ff65eb47a9e538e3a3d46101de2a6c0b86ba3d0bf014c0403849414e6", "testnet-1880", true, true},
	}
	require.Len(t, profiles, len(cases))
	for _, tc := range cases {
		checksum, err := hex.DecodeString(tc.checksum)
		require.NoError(t, err)
		p, ok := ProfileForChecksum(checksum)
		require.True(t, ok, tc.name)
		require.Equal(t, tc.name, p.Name)
		require.Equal(t, checksum, p.Checksum, tc.name)
		require.Equal(t, tc.ethStrict, p.EthAddressStrict, tc.name)
		require.Equal(t, tc.zkEmail, p.ZKEmail, tc.name)
	}
}

func TestProfileForChecksumUnknown(t *testing.T) {
	_, ok := ProfileForChecksum(make([]byte, 32))
	require.False(t, ok)
	_, ok = ProfileForChecksum(nil)
	require.False(t, ok)
}

func TestProfileForChecksumReturnsACopy(t *testing.T) {
	checksum, err := hex.DecodeString("6fd7aa76aa9ed8e6f55d16093ee64611ccfb9743ac5a07b71ad4acb342af0ebf")
	require.NoError(t, err)
	p, ok := ProfileForChecksum(checksum)
	require.True(t, ok)
	p.Checksum[0] ^= 0xff
	again, ok := ProfileForChecksum(checksum)
	require.True(t, ok)
	require.Equal(t, checksum, again.Checksum)
}

// Only mainnet code 5 refuses Passkey credentials (the parity corpus's
// mainnet-5 passkey cases are rejected by the deployed code).
func TestProfilePasskeyDisabled(t *testing.T) {
	for key, p := range profiles {
		require.Equal(t, p.Name == "mainnet-5", p.PasskeyDisabled, key)
	}
}
