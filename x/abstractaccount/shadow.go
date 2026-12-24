package abstractaccount

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	wasmvmtypes "github.com/CosmWasm/wasmvm/v3/types"

	"cosmossdk.io/log/v2"

	storetypes "github.com/cosmos/cosmos-sdk/store/v2/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	txsigning "github.com/cosmos/cosmos-sdk/types/tx/signing"
	txsign "github.com/cosmos/cosmos-sdk/x/tx/signing"

	"github.com/burnt-labs/xion/x/abstractaccount/authenticator"
	"github.com/burnt-labs/xion/x/abstractaccount/keeper"
	"github.com/burnt-labs/xion/x/abstractaccount/types"
)

// ShadowMode selects when the node re-verifies smart-account transactions
// natively. Shadow verification never changes a transaction's result, gas,
// events or state; it only exports metrics, logs and a node-local record.
type ShadowMode string

const (
	// ShadowOff disables shadow verification.
	ShadowOff ShadowMode = "off"
	// ShadowCheck re-verifies during mempool checks (CheckTx) only.
	ShadowCheck ShadowMode = "check"
	// ShadowCheckFinalize also re-verifies during block execution. Meant for
	// monitoring nodes that see every transaction, not for validators.
	ShadowCheckFinalize ShadowMode = "check+finalize"
)

// ShadowConfig is the node-local configuration of shadow verification, read
// from the [abstractaccount] section of app.toml.
type ShadowConfig struct {
	Mode           ShadowMode `mapstructure:"shadow-verify" json:"shadow-verify"`
	RecordDir      string     `mapstructure:"shadow-record-dir" json:"shadow-record-dir"` // relative to node home; "" disables
	RecordMaxBytes int64      `mapstructure:"shadow-record-max-bytes" json:"shadow-record-max-bytes"`
}

// DefaultShadowConfig is the configuration a node runs with when app.toml has
// no [abstractaccount] section.
func DefaultShadowConfig() ShadowConfig {
	return ShadowConfig{
		Mode:           ShadowCheck,
		RecordDir:      "data/abstractaccount-shadow",
		RecordMaxBytes: 64 << 20,
	}
}

// Validate rejects an unknown mode or a negative record size.
func (c ShadowConfig) Validate() error {
	switch c.Mode {
	case ShadowOff, ShadowCheck, ShadowCheckFinalize:
	default:
		return types.ErrNativeVerifierConfig.Wrapf("unknown shadow-verify mode %q (want %q, %q or %q)",
			c.Mode, ShadowOff, ShadowCheck, ShadowCheckFinalize)
	}
	if c.RecordMaxBytes < 0 {
		return types.ErrNativeVerifierConfig.Wrapf("shadow-record-max-bytes must not be negative, got %d", c.RecordMaxBytes)
	}
	return nil
}

// Comparison classes: the "class" label of abstractaccount_shadow_verify_total.
const (
	ClassAgreeAccept           = "agree_accept"
	ClassAgreeReject           = "agree_reject"
	ClassDisagreeNativeAccepts = "disagree_native_accepts"
	ClassDisagreeNativeRejects = "disagree_native_rejects"
	ClassDisagreeHardening     = "disagree_hardening"
	ClassSkipped               = "skipped"
)

// Reasons a transaction was not compared (the "reason" label of the skipped
// class), plus the native reason used when the sign bytes cannot be built.
const (
	SkipSimulate          authenticator.Reason = "simulate"
	SkipRecheck           authenticator.Reason = "recheck"
	SkipContractOutOfGas  authenticator.Reason = "contract_out_of_gas"
	SkipObserverError     authenticator.Reason = "observer_error"
	ReasonSignBytesFailed authenticator.Reason = "sign_bytes"
)

// labelUnknown stands in for a kind or code that was never resolved.
const labelUnknown = "unknown"

// contractErrorLogLimit bounds how much of the contract's error is logged.
const contractErrorLogLimit = 200

type verifyFunc func(authenticator.Input, authenticator.Lookup, *authenticator.Registry) authenticator.Verdict

// ShadowVerifier re-verifies every smart-account transaction natively after
// the account contract's before_tx call and compares the two verdicts. It
// implements TxObserver: it runs on a discarded cache of the transaction's
// context with its own gas meter and event manager, and it recovers from its
// own panics, so the contract's verdict stays the only one that counts.
type ShadowVerifier struct {
	aak             keeper.Keeper
	reg             *authenticator.Registry
	signModeHandler *txsign.HandlerMap
	mode            ShadowMode
	logger          log.Logger
	metrics         shadowMetrics
	record          *shadowRecorder
	verify          verifyFunc
}

var _ TxObserver = (*ShadowVerifier)(nil)

// NewShadowVerifier builds the shadow observer. home is the node's home
// directory; cfg.RecordDir is resolved against it. The configuration is
// expected to be valid (see ShadowConfig.Validate).
func NewShadowVerifier(aak keeper.Keeper, reg *authenticator.Registry, h *txsign.HandlerMap, cfg ShadowConfig, home string, logger log.Logger) *ShadowVerifier {
	if logger == nil {
		logger = log.NewNopLogger()
	}
	logger = logger.With(log.ModuleKey, "x/"+types.ModuleName, "component", "shadow-verify")
	m := newTelemetryMetrics()
	return &ShadowVerifier{
		aak:             aak,
		reg:             reg,
		signModeHandler: h,
		mode:            cfg.Mode,
		logger:          logger,
		metrics:         m,
		record:          newShadowRecorder(cfg, home, logger, m),
		verify:          authenticator.VerifyBeforeTx,
	}
}

// Mode returns the mode the verifier was built with.
func (s *ShadowVerifier) Mode() ShadowMode {
	return s.mode
}

// ObserveBeforeTx implements TxObserver.
func (s *ShadowVerifier) ObserveBeforeTx(ctx sdk.Context, tx sdk.Tx, signerAcc *types.AbstractAccount,
	sig *txsigning.SignatureV2, simulate bool, contractErr error, contractGas storetypes.Gas,
) {
	if s == nil || s.mode == ShadowOff {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			s.observerError(r)
		}
	}()

	if simulate {
		s.metrics.verified(labelUnknown, labelUnknown, ClassSkipped, SkipSimulate)
		return
	}
	switch ctx.ExecMode() {
	case sdk.ExecModeCheck:
	case sdk.ExecModeReCheck:
		s.metrics.verified(labelUnknown, labelUnknown, ClassSkipped, SkipRecheck)
		return
	case sdk.ExecModeFinalize:
		if s.mode != ShadowCheckFinalize {
			return
		}
	default:
		return
	}
	s.compare(ctx, tx, signerAcc, sig, contractErr, contractGas)
}

// observerError counts and logs a panic inside the observer. It recovers
// from its own failures so that nothing escapes into the ante chain.
func (s *ShadowVerifier) observerError(r any) {
	defer func() { _ = recover() }()
	s.metrics.observerError()
	s.metrics.verified(labelUnknown, labelUnknown, ClassSkipped, SkipObserverError)
	s.logger.Error("shadow verification failed", "panic", fmt.Sprint(r))
}

// compare runs native verification for one transaction and reports the
// comparison with the contract's verdict.
func (s *ShadowVerifier) compare(ctx sdk.Context, tx sdk.Tx, signerAcc *types.AbstractAccount,
	sig *txsigning.SignatureV2, contractErr error, contractGas storetypes.Gas,
) {
	start := time.Now()
	if IsContractOutOfGas(contractErr) {
		s.metrics.verified(labelUnknown, labelUnknown, ClassSkipped, SkipContractOutOfGas)
		return
	}

	// Everything below reads through a cache of ctx that is never written,
	// with its own gas meter and event manager.
	meter := storetypes.NewInfiniteGasMeter()
	sctx, _ := ctx.CacheContext()
	sctx = sctx.WithGasMeter(meter).WithEventManager(sdk.NewEventManager())

	account := signerAcc.GetAddress()
	_, checksum, ok := s.aak.AccountCodeChecksum(sctx, account)
	var profile authenticator.Profile
	if ok {
		profile, ok = authenticator.ProfileForChecksum(checksum)
	}
	if !ok {
		s.metrics.verified(labelUnknown, labelUnknown, ClassSkipped, authenticator.ReasonUnknownCode)
		return
	}

	signMode, signBytes, cred, err := shadowCredentials(sctx, tx, signerAcc, sig, s.signModeHandler)
	var (
		verdict authenticator.Verdict
		used    *authenticator.Authenticator
	)
	if err != nil || signBytes == nil {
		// The contract never saw usable sign bytes either.
		verdict = authenticator.Verdict{Outcome: authenticator.OutcomeReject, Reason: ReasonSignBytesFailed, Kind: types.AuthenticatorUnknown}
	} else {
		lookup := s.aak.NativeLookup(sctx, account)
		capture := func(id uint8) (authenticator.Authenticator, bool, error) {
			a, found, err := lookup(id)
			if found && err == nil {
				used = &a
			}
			return a, found, err
		}
		verdict = s.verify(authenticator.Input{
			Ctx:       sctx,
			Account:   account,
			Profile:   profile,
			SignMode:  signMode,
			SignBytes: signBytes,
			Cred:      cred,
		}, capture, s.reg)
	}

	kind := kindLabel(verdict.Kind)
	if verdict.Outcome == authenticator.OutcomeUnsupported {
		s.metrics.verified(kind, profile.Name, ClassSkipped, authenticator.ReasonUnsupportedKind)
		return
	}

	class := Classify(verdict, contractErr == nil)
	s.metrics.gas(kind, meter.GasConsumed()+verdict.Gas, contractGas)
	if used != nil {
		s.checkIndex(sctx, account, verdict.AuthenticatorID, *used)
	}
	if strings.HasPrefix(class, "disagree_") {
		s.disagreement(sctx, account, profile, checksum, signMode, verdict, class, contractErr)
	}
	s.metrics.verified(kind, profile.Name, class, verdict.Reason)
	s.metrics.duration(kind, time.Since(start))
}

// Classify compares a native verdict with the contract's. It returns
// ClassSkipped for a verdict that was not compared.
func Classify(v authenticator.Verdict, contractAccepted bool) string {
	switch {
	case v.Outcome == authenticator.OutcomeAccept && contractAccepted:
		return ClassAgreeAccept
	case v.Outcome == authenticator.OutcomeReject && !contractAccepted:
		return ClassAgreeReject
	case v.Outcome == authenticator.OutcomeAccept:
		return ClassDisagreeNativeAccepts
	case v.Outcome == authenticator.OutcomeReject && v.Reason.IsHardening():
		return ClassDisagreeHardening
	case v.Outcome == authenticator.OutcomeReject:
		return ClassDisagreeNativeRejects
	default:
		return ClassSkipped
	}
}

// IsContractOutOfGas reports whether the contract's before_tx failed for
// lack of gas rather than with a verdict. Running out of the sudo call's own
// budget panics out of the ante handler and never reaches the observer; what
// arrives here is a query inside the contract (a JWT or WebAuthn check) that
// ran out of its budget, which the contract reports as an error carrying the
// querier's out-of-gas text.
func IsContractOutOfGas(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, sdkerrors.ErrOutOfGas) {
		return true
	}
	var vmErr wasmvmtypes.OutOfGasError
	if errors.As(err, &vmErr) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "out of gas")
}

// shadowCredentials recomputes the sign bytes and credential exactly as the
// ante handler did for the contract call.
func shadowCredentials(ctx sdk.Context, tx sdk.Tx, signerAcc sdk.AccountI, sig *txsigning.SignatureV2,
	handler *txsign.HandlerMap,
) (txsigning.SignMode, []byte, []byte, error) {
	if sig == nil {
		return txsigning.SignMode_SIGN_MODE_UNSPECIFIED, nil, nil, types.ErrNotSingleSignature
	}
	data, ok := sig.Data.(*txsigning.SingleSignatureData)
	if !ok {
		return txsigning.SignMode_SIGN_MODE_UNSPECIFIED, nil, nil, types.ErrNotSingleSignature
	}
	signBytes, cred, err := prepareCredentials(ctx, tx, signerAcc, sig, handler)
	return data.SignMode, signBytes, cred, err
}

// checkIndex counts an index entry that should exist and does not: the
// authenticator the transaction used, on an account the index sweep has
// already passed.
func (s *ShadowVerifier) checkIndex(ctx sdk.Context, account sdk.AccAddress, id uint8, a authenticator.Authenticator) {
	state := s.aak.GetAuthenticatorIndexState(ctx)
	swept := state.Status == types.AuthenticatorIndexState_STATUS_COMPLETE ||
		(state.Status == types.AuthenticatorIndexState_STATUS_RUNNING && len(state.Cursor) > 0 && bytes.Compare(account, state.Cursor) <= 0)
	if !swept {
		return
	}
	if !s.aak.HasAuthenticatorIndexEntry(ctx, authenticator.RefKey(a), account, id) {
		s.metrics.indexDrift(kindLabel(a.Kind))
		s.logger.Error("authenticator index has no entry for an authenticator in use",
			"account", account.String(), "authenticator_id", id, "kind", string(a.Kind))
	}
}

// disagreement logs and records a transaction on which native verification
// and the contract reached different verdicts. Credential contents are
// never logged; the record file keeps the transaction for replay.
func (s *ShadowVerifier) disagreement(ctx sdk.Context, account sdk.AccAddress, profile authenticator.Profile,
	checksum []byte, signMode txsigning.SignMode, v authenticator.Verdict, class string, contractErr error,
) {
	txBytes := ctx.TxBytes()
	txHash := sha256.Sum256(txBytes)
	contractError := ""
	if contractErr != nil {
		contractError = contractErr.Error()
	}
	s.logger.Error("native verification disagrees with the account contract",
		"tx_hash", fmt.Sprintf("%X", txHash),
		"account", account.String(),
		"authenticator_id", v.AuthenticatorID,
		"kind", kindLabel(v.Kind),
		"code", profile.Name,
		"class", class,
		"reason", string(v.Reason),
		"contract_error", truncate(contractError, contractErrorLogLimit),
	)

	var raw []byte
	if v.Kind != types.AuthenticatorUnknown {
		_, raw, _ = s.aak.ContractAuthenticator(ctx, account, v.AuthenticatorID)
	}
	s.record.write(shadowRecord{
		Height:          ctx.BlockHeight(),
		TxHash:          fmt.Sprintf("%X", txHash),
		TxBytes:         txBytes,
		Account:         account.String(),
		Code:            profile.Name,
		Checksum:        fmt.Sprintf("%x", checksum),
		Authenticator:   recordJSON(raw),
		AuthenticatorID: v.AuthenticatorID,
		SignMode:        signMode.String(),
		Class:           class,
		Reason:          string(v.Reason),
		ContractError:   contractError,
	})
}

func kindLabel(kind types.AuthenticatorKind) string {
	if kind == types.AuthenticatorUnknown {
		return labelUnknown
	}
	return string(kind)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
