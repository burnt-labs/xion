package types

import (
	"math"

	errorsmod "cosmossdk.io/errors"

	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
)

const (
	// DefaultJWKSKeyGracePeriodSeconds is how long a kid that left an
	// issuer's agreed key set keeps verifying.
	DefaultJWKSKeyGracePeriodSeconds uint64 = 3600
	// MaxJWKSKeyGracePeriodSeconds is the longest allowed grace period (7 days).
	MaxJWKSKeyGracePeriodSeconds uint64 = 604800
	// DefaultMaxKeysPerIssuer is the default cap on an issuer's agreed key set.
	DefaultMaxKeysPerIssuer uint32 = 4
	// DefaultObservationRecordInterval is the default number of blocks between
	// recorded validator observations.
	DefaultObservationRecordInterval uint64 = 100
	// MaxObservationRecordInterval is the largest allowed record interval.
	MaxObservationRecordInterval uint64 = 100000
)

// NewParams creates a new Params instance with the given time offset and
// deployment gas and the default trusted-issuer tracking parameters.
func NewParams(timeOffset, deploymentGas uint64) Params {
	return Params{
		TimeOffset:                timeOffset,
		DeploymentGas:             deploymentGas,
		JwksKeyGracePeriodSeconds: DefaultJWKSKeyGracePeriodSeconds,
		MaxKeysPerIssuer:          DefaultMaxKeysPerIssuer,
		ObservationRecordInterval: DefaultObservationRecordInterval,
	}
}

// WithTrackingDefaults returns p with the trusted-issuer tracking parameters
// set to their defaults and every other field unchanged.
func (p Params) WithTrackingDefaults() Params {
	p.JwksKeyGracePeriodSeconds = DefaultJWKSKeyGracePeriodSeconds
	p.MaxKeysPerIssuer = DefaultMaxKeysPerIssuer
	p.ObservationRecordInterval = DefaultObservationRecordInterval
	return p
}

// DefaultParams returns a default set of parameters
func DefaultParams() Params {
	deploymentGas := uint64(10_000)
	timeOffset := uint64(30_000_000_000) // 30 seconds in nanoseconds

	return NewParams(timeOffset, deploymentGas)
}

func validateDeploymentGas(i interface{}) error {
	v, ok := i.(uint64)
	if !ok {
		return errorsmod.Wrapf(sdkerrors.ErrInvalidType, "type: %T, expected uint64", i)
	}

	if v == 0 {
		return errorsmod.Wrapf(sdkerrors.ErrInvalidRequest, "deployment gas must be positive")
	}

	return nil
}

func validateTimeOffset(i interface{}) error {
	v, ok := i.(uint64)
	if !ok {
		return errorsmod.Wrapf(sdkerrors.ErrInvalidType, "type: %T, expected uint64", i)
	}

	if v == 0 {
		return errorsmod.Wrapf(sdkerrors.ErrInvalidRequest, "time offset must be positive")
	}

	// Reject values that would overflow when converted to int64 (used in JWT clock).
	if v > uint64(math.MaxInt64) {
		return errorsmod.Wrapf(sdkerrors.ErrInvalidRequest, "time offset exceeds max int64")
	}

	return nil
}

func (p Params) validateTracking() error {
	if p.JwksKeyGracePeriodSeconds > MaxJWKSKeyGracePeriodSeconds {
		return errorsmod.Wrapf(sdkerrors.ErrInvalidRequest, "jwks key grace period %d exceeds %d seconds", p.JwksKeyGracePeriodSeconds, MaxJWKSKeyGracePeriodSeconds)
	}
	if p.MaxKeysPerIssuer == 0 || p.MaxKeysPerIssuer > MaxTrackedKeysHardCap {
		return errorsmod.Wrapf(sdkerrors.ErrInvalidRequest, "max keys per issuer %d must be between 1 and %d", p.MaxKeysPerIssuer, MaxTrackedKeysHardCap)
	}
	if p.ObservationRecordInterval > MaxObservationRecordInterval {
		return errorsmod.Wrapf(sdkerrors.ErrInvalidRequest, "observation record interval %d exceeds %d blocks", p.ObservationRecordInterval, MaxObservationRecordInterval)
	}
	return nil
}

// Validate validates the set of params
func (p Params) Validate() error {
	if err := validateDeploymentGas(p.DeploymentGas); err != nil {
		return err
	}

	if err := validateTimeOffset(p.TimeOffset); err != nil {
		return err
	}

	return p.validateTracking()
}
