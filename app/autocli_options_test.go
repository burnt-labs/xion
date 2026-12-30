package app

import (
	"testing"

	"github.com/stretchr/testify/require"

	runtimeservices "github.com/cosmos/cosmos-sdk/runtime/services"
)

// TestModulesHaveAutoCLIOptions checks that every module that sets its own
// AutoCLI options returns a value.
func TestModulesHaveAutoCLIOptions(t *testing.T) {
	app := Setup(t)
	for name, options := range runtimeservices.ExtractAutoCLIOptions(app.ModuleManager.Modules) {
		require.NotNil(t, options, "module %s", name)
	}
}
