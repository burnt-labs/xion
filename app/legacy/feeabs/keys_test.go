package feeabs

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestConstants(t *testing.T) {
	require.Equal(t, "feeabs", ModuleName)
	require.Equal(t, ModuleName, RouterKey)
	require.Equal(t, "feeabs", IBCPortID)
}
