package fetcher

import (
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

type mapOptions map[string]interface{}

func (m mapOptions) Get(key string) interface{} { return m[key] }

func TestDefaultConfig(t *testing.T) {
	c := DefaultConfig()
	require.Equal(t, Config{
		Enabled:              true,
		Interval:             60 * time.Second,
		Timeout:              10 * time.Second,
		MaxResponseBytes:     65536,
		MaxObservationAge:    10 * time.Minute,
		StableFetches:        2,
		AllowPrivateNetworks: false,
		ExtraCAFile:          "",
	}, c)
	require.NoError(t, c.Validate())
}

func TestConfigValidate(t *testing.T) {
	for name, mutate := range map[string]func(*Config){
		"interval":            func(c *Config) { c.Interval = 0 },
		"timeout":             func(c *Config) { c.Timeout = -1 },
		"max-response-bytes":  func(c *Config) { c.MaxResponseBytes = 0 },
		"max-observation-age": func(c *Config) { c.MaxObservationAge = 0 },
		"stable-fetches":      func(c *Config) { c.StableFetches = 0 },
	} {
		c := DefaultConfig()
		mutate(&c)
		require.ErrorContains(t, c.Validate(), name, name)
	}
}

func TestNewConfigFromOptions(t *testing.T) {
	// No section at all (an app.toml from before it existed): defaults.
	c, err := NewConfigFromOptions(mapOptions{})
	require.NoError(t, err)
	require.Equal(t, DefaultConfig(), c)

	c, err = NewConfigFromOptions(mapOptions{
		"jwk-fetcher.enabled":                false,
		"jwk-fetcher.interval":               "2s",
		"jwk-fetcher.timeout":                "1s",
		"jwk-fetcher.max-response-bytes":     int64(1000),
		"jwk-fetcher.max-observation-age":    "20s",
		"jwk-fetcher.stable-fetches":         3,
		"jwk-fetcher.allow-private-networks": true,
		"jwk-fetcher.extra-ca-file":          "/tmp/ca.pem",
	})
	require.NoError(t, err)
	require.Equal(t, Config{
		Enabled:              false,
		Interval:             2 * time.Second,
		Timeout:              time.Second,
		MaxResponseBytes:     1000,
		MaxObservationAge:    20 * time.Second,
		StableFetches:        3,
		AllowPrivateNetworks: true,
		ExtraCAFile:          "/tmp/ca.pem",
	}, c)

	for key, value := range map[string]interface{}{
		"jwk-fetcher.enabled":                "maybe",
		"jwk-fetcher.interval":               "soon",
		"jwk-fetcher.max-response-bytes":     "lots",
		"jwk-fetcher.stable-fetches":         "two",
		"jwk-fetcher.allow-private-networks": "perhaps",
		"jwk-fetcher.extra-ca-file":          []int{1},
		"jwk-fetcher.timeout":                "0s",
	} {
		_, err := NewConfigFromOptions(mapOptions{key: value})
		require.Error(t, err, key)
	}
}

// The template must be valid TOML that reads back as the config it was
// written from.
func TestConfigTemplateRoundTrip(t *testing.T) {
	want := DefaultConfig()
	want.Interval = 2 * time.Second
	want.ExtraCAFile = `/var/cosmos-chain/xion/config/jwks-ca.pem`

	tpl := ConfigTemplate(want)
	require.Contains(t, tpl, "\n[jwk-fetcher]\n")
	for _, key := range []string{"enabled", "interval", "timeout", "max-response-bytes", "max-observation-age", "stable-fetches", "allow-private-networks", "extra-ca-file"} {
		require.Contains(t, tpl, "\n"+key+" = ")
	}

	v := viper.New()
	v.SetConfigType("toml")
	require.NoError(t, v.ReadConfig(strings.NewReader(tpl)))
	got, err := NewConfigFromOptions(v)
	require.NoError(t, err)
	require.Equal(t, want, got)

	require.Equal(t, ConfigTemplate(DefaultConfig()), DefaultConfigTemplate())
}
