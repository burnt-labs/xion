// Package gaspanic lets code that recovers from panics leave gas meter panics
// alone.
//
// The gas meter stops execution by panicking with storetypes.ErrorOutOfGas or
// storetypes.ErrorGasOverflow, and the SDK turns that panic into an
// out-of-gas result. A recover block that converts every panic into an error
// would hide it: the caller would see an ordinary error, and the transaction
// would only stop at the next gas charge. Call Rethrow first in such a block.
package gaspanic

import (
	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
)

// IsGasPanic returns whether r, a value returned by recover, is a gas meter
// panic: storetypes.ErrorOutOfGas or storetypes.ErrorGasOverflow, as a value
// or a pointer.
func IsGasPanic(r any) bool {
	switch v := r.(type) {
	case storetypes.ErrorOutOfGas, storetypes.ErrorGasOverflow:
		return true
	case *storetypes.ErrorOutOfGas:
		return v != nil
	case *storetypes.ErrorGasOverflow:
		return v != nil
	default:
		return false
	}
}

// Rethrow panics again with r when r is a gas meter panic, and otherwise
// returns, leaving the caller to turn r into an error. Use it as the first
// statement of a recover block:
//
//	defer func() {
//		if r := recover(); r != nil {
//			gaspanic.Rethrow(r)
//			err = ...
//		}
//	}()
func Rethrow(r any) {
	if IsGasPanic(r) {
		panic(r)
	}
}
