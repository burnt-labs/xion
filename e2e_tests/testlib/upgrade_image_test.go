package testlib

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReleaseContainsUpgrade(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		releaseVersion string
		upgradeName    string
		want           bool
	}{
		"matching release":       {releaseVersion: "30.0.0", upgradeName: "v30", want: true},
		"matching prefixed tag":  {releaseVersion: "v30.0.0", upgradeName: "v30", want: true},
		"new upgrade":            {releaseVersion: "30.0.0", upgradeName: "v31", want: false},
		"older upgrade":          {releaseVersion: "31.0.0", upgradeName: "v30", want: true},
		"v32 upgrade from v31":   {releaseVersion: "v31.0.2", upgradeName: "v32", want: false},
		"v32 already released":   {releaseVersion: "v32.0.0", upgradeName: "v32", want: true},
		"v35 from v34":           {releaseVersion: "34.0.0", upgradeName: "v35", want: false},
		"v35 rc contains v35":    {releaseVersion: "35.0.0-rc2", upgradeName: "v35", want: true},
		"multi-digit major":      {releaseVersion: "100.2.3", upgradeName: "v100", want: true},
		"different upgrade name": {releaseVersion: "30.0.0", upgradeName: "release-30", want: false},
		"invalid release":        {releaseVersion: "latest", upgradeName: "v30", want: false},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := ReleaseContainsUpgrade(tc.releaseVersion, tc.upgradeName); got != tc.want {
				t.Fatalf("ReleaseContainsUpgrade(%q, %q) = %t, want %t", tc.releaseVersion, tc.upgradeName, got, tc.want)
			}
		})
	}
}

func TestSplitImageRef(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		ref     string
		want    []string
		wantErr bool
	}{
		"ghcr release":       {ref: "ghcr.io/burnt-labs/xion/xion:34.0.0", want: []string{"ghcr.io/burnt-labs/xion/xion", "34.0.0"}},
		"local image":        {ref: "local/xion:linux-amd64", want: []string{"local/xion", "linux-amd64"}},
		"registry with port": {ref: "localhost:5000/xion:34.0.0", want: []string{"localhost:5000/xion", "34.0.0"}},
		"surrounding spaces": {ref: " xion:34.0.0 ", want: []string{"xion", "34.0.0"}},
		"no version":         {ref: "ghcr.io/burnt-labs/xion/xion", wantErr: true},
		"port but no tag":    {ref: "localhost:5000/xion", wantErr: true},
		"empty version":      {ref: "xion:", wantErr: true},
		"empty repository":   {ref: ":34.0.0", wantErr: true},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := SplitImageRef(tc.ref)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestGetUpgradeFromImageComponentsPinned(t *testing.T) {
	t.Setenv(XionFromImageEnv, "ghcr.io/burnt-labs/xion/xion:34.0.0")

	parts, pinned, err := GetUpgradeFromImageComponents()
	require.NoError(t, err)
	require.True(t, pinned)
	require.Equal(t, []string{"ghcr.io/burnt-labs/xion/xion", "34.0.0"}, parts)
	// The pinned v34 image must be treated as needing the v35 upgrade.
	require.False(t, ReleaseContainsUpgrade(parts[1], "v35"))
}

func TestGetUpgradeFromImageComponentsRejectsMalformedPin(t *testing.T) {
	t.Setenv(XionFromImageEnv, "ghcr.io/burnt-labs/xion/xion")

	_, pinned, err := GetUpgradeFromImageComponents()
	require.Error(t, err)
	require.True(t, pinned)
	require.Contains(t, err.Error(), XionFromImageEnv)
}
