package testlib

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// XionFromImageEnv names the environment variable that pins the image an
// upgrade test starts from, as "<repository>:<version>". CI sets it to the
// release the networks run, so the upgrade suites exercise the real upgrade
// path no matter which release is currently marked latest on GitHub.
const XionFromImageEnv = "XION_FROM_IMAGE"

// SplitImageRef splits "<repository>:<version>" into its two parts. The
// version is taken after the last colon that follows the last slash, so a
// registry with a port ("localhost:5000/xion:34.0.0") keeps its port.
func SplitImageRef(ref string) ([]string, error) {
	ref = strings.TrimSpace(ref)
	lastSlash := strings.LastIndex(ref, "/")
	lastColon := strings.LastIndex(ref, ":")
	if lastColon <= lastSlash || lastColon == len(ref)-1 || lastColon == 0 {
		return nil, fmt.Errorf("image %q must be <repository>:<version>", ref)
	}
	return []string{ref[:lastColon], ref[lastColon+1:]}, nil
}

// GetUpgradeFromImageComponents returns [repository, version] for the image
// an upgrade test starts from. XION_FROM_IMAGE wins when set; otherwise it is
// the latest GitHub release. pinned reports whether XION_FROM_IMAGE was used.
func GetUpgradeFromImageComponents() (parts []string, pinned bool, err error) {
	if ref, ok := os.LookupEnv(XionFromImageEnv); ok && strings.TrimSpace(ref) != "" {
		parts, err = SplitImageRef(ref)
		if err != nil {
			return nil, true, fmt.Errorf("%s: %w", XionFromImageEnv, err)
		}
		return parts, true, nil
	}
	parts, err = GetLatestReleaseImageComponents()
	return parts, false, err
}

// RequireUpgradeFromImage returns the [repository, version] an upgrade test
// to upgradeName starts from.
//
// When XION_FROM_IMAGE pins an image that already contains upgradeName the
// test fails: the pin is wrong, and skipping would let the suite pass without
// running the upgrade. Without a pin, a latest release that already contains
// the upgrade still skips, which keeps local runs on old branches usable.
func RequireUpgradeFromImage(t *testing.T, upgradeName string) []string {
	t.Helper()

	parts, pinned, err := GetUpgradeFromImageComponents()
	require.NoError(t, err)
	require.Len(t, parts, 2, "from image should have [repository, version] format")

	if ReleaseContainsUpgrade(parts[1], upgradeName) {
		if pinned {
			t.Fatalf("%s=%s:%s already contains upgrade %s; pin the release the networks run before %s",
				XionFromImageEnv, parts[0], parts[1], upgradeName, upgradeName)
		}
		t.Skipf("latest release %s already contains upgrade %s (set %s to run it)", parts[1], upgradeName, XionFromImageEnv)
	}
	t.Logf("upgrade %s starts from %s:%s (pinned=%t)", upgradeName, parts[0], parts[1], pinned)
	return parts
}

// ReleaseContainsUpgrade reports whether a release version ("34.0.0",
// "v35.0.0-rc2") already ships the named "vN" upgrade, judged by major version.
func ReleaseContainsUpgrade(releaseVersion, upgradeName string) bool {
	releaseMajorString, _, _ := strings.Cut(strings.TrimPrefix(releaseVersion, "v"), ".")
	releaseMajor, releaseErr := strconv.Atoi(releaseMajorString)
	upgradeMajor, upgradeErr := strconv.Atoi(strings.TrimPrefix(upgradeName, "v"))
	return releaseErr == nil && upgradeErr == nil && releaseMajor >= upgradeMajor
}
