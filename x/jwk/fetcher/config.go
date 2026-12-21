package fetcher

import (
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cast"

	servertypes "github.com/cosmos/cosmos-sdk/server/types"
)

// ConfigSection is the app.toml section that holds the fetcher settings.
const ConfigSection = "jwk-fetcher"

// Config is the node-local configuration of the JWKS fetcher. It never
// affects consensus: it decides only what this validator observes.
type Config struct {
	// Enabled turns the fetcher on. A node with it off reports no
	// observations, which counts as abstaining.
	Enabled bool `mapstructure:"enabled"`
	// Interval is the time between fetch rounds (±10% jitter).
	Interval time.Duration `mapstructure:"interval"`
	// Timeout bounds each request, redirects included.
	Timeout time.Duration `mapstructure:"timeout"`
	// MaxResponseBytes caps a JWKS response body.
	MaxResponseBytes int64 `mapstructure:"max-response-bytes"`
	// MaxObservationAge is how long a stable set may go unconfirmed by a
	// fetch before the validator abstains for that issuer.
	MaxObservationAge time.Duration `mapstructure:"max-observation-age"`
	// StableFetches is the number of identical consecutive fetches a new set
	// needs before it is reported.
	StableFetches int `mapstructure:"stable-fetches"`
	// AllowPrivateNetworks lets the fetcher connect to loopback, private,
	// link-local and other non-public addresses (local networks, egress
	// proxies). It also turns on proxies from the environment (HTTPS_PROXY),
	// which are ignored otherwise: the address check cannot see past a proxy.
	AllowPrivateNetworks bool `mapstructure:"allow-private-networks"`
	// ExtraCAFile is an optional PEM file of CA certificates trusted in
	// addition to the system roots.
	ExtraCAFile string `mapstructure:"extra-ca-file"`
}

// DefaultConfig returns the default fetcher configuration.
func DefaultConfig() Config {
	return Config{
		Enabled:              true,
		Interval:             60 * time.Second,
		Timeout:              10 * time.Second,
		MaxResponseBytes:     64 * 1024,
		MaxObservationAge:    10 * time.Minute,
		StableFetches:        2,
		AllowPrivateNetworks: false,
		ExtraCAFile:          "",
	}
}

// Validate checks that every setting is usable.
func (c Config) Validate() error {
	var errs []error
	if c.Interval <= 0 {
		errs = append(errs, errors.New("interval must be positive"))
	}
	if c.Timeout <= 0 {
		errs = append(errs, errors.New("timeout must be positive"))
	}
	if c.MaxResponseBytes <= 0 {
		errs = append(errs, errors.New("max-response-bytes must be positive"))
	}
	if c.MaxObservationAge <= 0 {
		errs = append(errs, errors.New("max-observation-age must be positive"))
	}
	if c.StableFetches < 1 {
		errs = append(errs, errors.New("stable-fetches must be at least 1"))
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("invalid [%s] config: %w", ConfigSection, err)
	}
	return nil
}

// DefaultConfigTemplate returns the app.toml snippet with the defaults.
func DefaultConfigTemplate() string {
	return ConfigTemplate(DefaultConfig())
}

// ConfigTemplate returns the app.toml snippet for c.
func ConfigTemplate(c Config) string {
	return fmt.Sprintf(`
###############################################################################
###                           JWKS Fetcher                                  ###
###############################################################################

# Validators fetch the JWKS of every x/jwk trusted issuer in the background and
# report what they see in their vote extensions. Nothing is fetched unless this
# node is asked to extend a vote, so full nodes make no requests.
[%s]

# Turn the fetcher on. With it off, this validator abstains for every issuer.
enabled = %t

# Time between fetch rounds (with up to 10%% jitter).
interval = "%s"

# Timeout of one request, redirects included.
timeout = "%s"

# Largest accepted response body, in bytes.
max-response-bytes = %d

# Abstain for an issuer whose key set has not been confirmed for this long.
max-observation-age = "%s"

# Identical consecutive fetches a new key set needs before it is reported.
stable-fetches = %d

# Allow loopback, private and link-local addresses (local networks and
# egress proxies only). HTTPS_PROXY / HTTP_PROXY are honoured only when this
# is true, since the address check cannot see where a proxy connects.
allow-private-networks = %t

# PEM file of extra CA certificates trusted besides the system roots.
extra-ca-file = %q
`, ConfigSection, c.Enabled, c.Interval, c.Timeout, c.MaxResponseBytes, c.MaxObservationAge, c.StableFetches, c.AllowPrivateNetworks, c.ExtraCAFile)
}

// NewConfigFromOptions reads the [jwk-fetcher] section. A setting that is
// missing (for example in an app.toml written before the section existed)
// keeps its default.
func NewConfigFromOptions(opts servertypes.AppOptions) (Config, error) {
	c := DefaultConfig()
	get := func(name string) interface{} { return opts.Get(ConfigSection + "." + name) }

	var errs []error
	if v := get("enabled"); v != nil {
		b, err := cast.ToBoolE(v)
		errs = append(errs, err)
		c.Enabled = b
	}
	for name, dst := range map[string]*time.Duration{
		"interval":            &c.Interval,
		"timeout":             &c.Timeout,
		"max-observation-age": &c.MaxObservationAge,
	} {
		if v := get(name); v != nil {
			d, err := cast.ToDurationE(v)
			if err != nil {
				err = fmt.Errorf("%s: %w", name, err)
			}
			errs = append(errs, err)
			*dst = d
		}
	}
	if v := get("max-response-bytes"); v != nil {
		n, err := cast.ToInt64E(v)
		errs = append(errs, err)
		c.MaxResponseBytes = n
	}
	if v := get("stable-fetches"); v != nil {
		n, err := cast.ToIntE(v)
		errs = append(errs, err)
		c.StableFetches = n
	}
	if v := get("allow-private-networks"); v != nil {
		b, err := cast.ToBoolE(v)
		errs = append(errs, err)
		c.AllowPrivateNetworks = b
	}
	if v := get("extra-ca-file"); v != nil {
		s, err := cast.ToStringE(v)
		errs = append(errs, err)
		c.ExtraCAFile = s
	}
	if err := errors.Join(errs...); err != nil {
		return c, fmt.Errorf("invalid [%s] config: %w", ConfigSection, err)
	}
	return c, c.Validate()
}
