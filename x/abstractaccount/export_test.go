package abstractaccount

import (
	cryptotypes "github.com/cosmos/cosmos-sdk/crypto/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	authante "github.com/cosmos/cosmos-sdk/x/auth/ante"

	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
)

// CheckClassicalPolicy exposes checkClassicalPolicy to the external test
// package.
func (d BeforeTxDecorator) CheckClassicalPolicy(ctx sdk.Context, tx sdk.Tx, simulate bool) error {
	return d.checkClassicalPolicy(ctx, tx, simulate, accountKeySigners(ctx, tx, d.aak))
}

// WithAccountKeys exposes withAccountKeys to the external test package.
func WithAccountKeys(ak authante.AccountKeeper, registered map[string]cryptotypes.PubKey) authante.AccountKeeper {
	return withAccountKeys(ak, registered)
}

// TouchedContracts exposes touchedContracts to the external test package.
func TouchedContracts(msgs []sdk.Msg) []sdk.AccAddress {
	return touchedContracts(msgs, 0, map[string]struct{}{}, nil)
}

// SetMetricSink makes s emit its metrics to sink instead of the node's
// telemetry.
func (s *ShadowVerifier) SetMetricSink(sink metricSink) {
	s.metrics = shadowMetrics{sink: sink}
	s.record.metrics = s.metrics
}

// WrapVerdict passes every native verdict through f before it is compared.
func (s *ShadowVerifier) WrapVerdict(f func(authenticator.Verdict) authenticator.Verdict) {
	s.verify = func(in authenticator.Input, lookup authenticator.Lookup, reg *authenticator.Registry) authenticator.Verdict {
		return f(authenticator.VerifyBeforeTx(in, lookup, reg))
	}
}

// RecordPath returns the disagreement record file, or "" when recording is
// disabled.
func (s *ShadowVerifier) RecordPath() string {
	return s.record.Path()
}

// RecordJSON exposes recordJSON to the external test package.
var RecordJSON = recordJSON
