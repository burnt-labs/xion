package fetcher

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/go-metrics"

	"cosmossdk.io/log/v2"

	"github.com/cosmos/cosmos-sdk/telemetry"

	"github.com/burnt-labs/xion/x/jwk/types"
)

// Target is one trusted issuer the fetcher keeps a key set for.
type Target struct {
	IssuerID string
	JWKSURI  string
	// MaxKeys is the chain's max_keys_per_issuer when the target was set.
	MaxKeys uint32
}

// entry is the cached state of one issuer.
type entry struct {
	target Target
	// stable is the last key set confirmed by StableFetches identical
	// consecutive fetches; stableSeenAt is when a fetch last returned it.
	stable       *types.CanonicalJWKS
	stableSeenAt time.Time
	// candidate is a set that differs from stable and has been fetched
	// candidateCount times in a row.
	candidate      *types.CanonicalJWKS
	candidateCount int
}

// Fetcher keeps a node-local cache of each trusted issuer's JWKS in canonical
// form. It fetches in the background and never on the consensus path:
// ExtendVote reads the cache through Observation and SetTargets only.
type Fetcher struct {
	cfg    Config
	logger log.Logger
	client *http.Client
	now    func() time.Time

	// failures counts failed fetches, for tests and debugging.
	failures atomic.Uint64

	mu      sync.RWMutex
	entries map[string]*entry
	order   []string // issuer ids in target order
	// targetsSetAt is when SetTargets last ran. The targets lapse
	// MaxObservationAge later.
	targetsSetAt time.Time

	startOnce sync.Once
	stopOnce  sync.Once
	cancel    context.CancelFunc
	done      chan struct{}
	wake      chan struct{}
}

// New returns a fetcher for cfg. With a nil client one is built from cfg
// (TLS roots, address checks, timeout). A given client keeps its transport,
// but redirects are still limited to maxRedirects https hops.
func New(cfg Config, logger log.Logger, client *http.Client) (*Fetcher, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if client == nil {
		var err error
		if client, err = newHTTPClient(cfg); err != nil {
			return nil, err
		}
	} else {
		c := *client
		c.CheckRedirect = checkRedirect
		if c.Timeout == 0 {
			c.Timeout = cfg.Timeout
		}
		client = &c
	}
	if logger == nil {
		logger = log.NewNopLogger()
	}
	return &Fetcher{
		cfg:     cfg,
		logger:  logger.With("module", "x/jwk/fetcher"),
		client:  client,
		now:     time.Now,
		entries: map[string]*entry{},
		done:    make(chan struct{}),
		wake:    make(chan struct{}, 1),
	}, nil
}

// Start runs the fetch loop until ctx is done or Stop is called. Calling it
// more than once has no effect.
func (f *Fetcher) Start(ctx context.Context) {
	f.startOnce.Do(func() {
		ctx, f.cancel = context.WithCancel(ctx) //nolint:gosec // Stop calls f.cancel
		go f.loop(ctx)
	})
}

// Stop ends the fetch loop and waits for it to exit.
func (f *Fetcher) Stop() {
	f.stopOnce.Do(func() {
		started := false
		f.startOnce.Do(func() {}) // a later Start does nothing
		if f.cancel != nil {
			f.cancel()
			started = true
		}
		if started {
			<-f.done
		}
	})
}

func (f *Fetcher) loop(ctx context.Context) {
	defer close(f.done)
	for {
		f.FetchAll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-f.wake:
		case <-time.After(f.jittered()):
		}
	}
}

// jittered returns the interval with up to ±10% random jitter.
func (f *Fetcher) jittered() time.Duration {
	spread := int64(f.cfg.Interval) / 5
	if spread <= 0 {
		return f.cfg.Interval
	}
	var b [8]byte
	_, _ = rand.Read(b[:])
	offset := int64(binary.LittleEndian.Uint64(b[:])%uint64(spread)) - spread/2
	return f.cfg.Interval + time.Duration(offset)
}

// SetTargets replaces the issuers to fetch. A new issuer, or one whose
// jwks_uri changed, starts with an empty cache and is fetched at once.
// Issuers no longer listed are dropped.
//
// The targets are a lease: FetchAll fetches nothing once MaxObservationAge
// has passed since the last call. ExtendVote calls SetTargets every block, so
// a node that stops extending votes (it left the active set, or vote
// extensions are off) stops making requests.
func (f *Fetcher) SetTargets(targets []Target) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.targetsSetAt = f.now()

	added := false
	next := make(map[string]*entry, len(targets))
	order := make([]string, 0, len(targets))
	for _, t := range targets {
		if _, dup := next[t.IssuerID]; dup {
			continue
		}
		e, ok := f.entries[t.IssuerID]
		if !ok || e.target.JWKSURI != t.JWKSURI {
			e = &entry{}
			added = true
		}
		e.target = t
		next[t.IssuerID] = e
		order = append(order, t.IssuerID)
	}
	f.entries = next
	f.order = order
	if added {
		select {
		case f.wake <- struct{}{}:
		default:
		}
	}
}

// Observation returns the issuer's stable key set if a fetch confirmed it
// within MaxObservationAge of now.
func (f *Fetcher) Observation(issuerID string, now time.Time) (*types.CanonicalJWKS, bool) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	e, ok := f.entries[issuerID]
	if !ok || e.stable == nil {
		return nil, false
	}
	age := now.Sub(e.stableSeenAt)
	telemetry.SetGaugeWithLabels([]string{"jwk_observation_age_seconds"}, float32(age.Seconds()), issuerLabels(issuerID))
	if age > f.cfg.MaxObservationAge {
		return nil, false
	}
	return e.stable, true
}

// FetchAll fetches every target once, one after another. It fetches
// nothing when the targets have lapsed (see SetTargets).
func (f *Fetcher) FetchAll(ctx context.Context) {
	f.mu.RLock()
	targets := make([]Target, 0, len(f.order))
	if f.now().Sub(f.targetsSetAt) <= f.cfg.MaxObservationAge {
		for _, id := range f.order {
			targets = append(targets, f.entries[id].target)
		}
	}
	f.mu.RUnlock()

	for _, t := range targets {
		if ctx.Err() != nil {
			return
		}
		set, err := f.fetch(ctx, t)
		if err != nil {
			f.recordFailure(t, err)
			continue
		}
		f.record(t, set)
	}
}

// fetch downloads and canonicalises one issuer's JWKS.
func (f *Fetcher) fetch(ctx context.Context, t Target) (*types.CanonicalJWKS, error) {
	u, err := url.Parse(t.JWKSURI)
	if err != nil || u.Scheme != "https" {
		return nil, fmt.Errorf("jwks_uri must be an https URL")
	}
	ctx, cancel := context.WithTimeout(ctx, f.cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.JWKSURI, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, f.cfg.MaxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > f.cfg.MaxResponseBytes {
		return nil, fmt.Errorf("response exceeds %d bytes", f.cfg.MaxResponseBytes)
	}
	return types.ParseTrackedJWKS(body, t.MaxKeys)
}

// record updates the cache with a successful fetch. A set equal to the
// stable one refreshes it; a different set replaces it only after
// StableFetches identical consecutive fetches.
func (f *Fetcher) record(t Target, set *types.CanonicalJWKS) {
	telemetry.IncrCounterWithLabels([]string{"jwk_fetch_success_total"}, 1, issuerLabels(t.IssuerID))

	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.entries[t.IssuerID]
	if !ok || e.target.JWKSURI != t.JWKSURI {
		return // the target changed while fetching
	}
	now := f.now()
	switch {
	case e.stable != nil && bytes.Equal(e.stable.Bytes, set.Bytes):
		e.stableSeenAt = now
		e.candidate, e.candidateCount = nil, 0
		return
	case e.candidate != nil && bytes.Equal(e.candidate.Bytes, set.Bytes):
		e.candidateCount++
	default:
		e.candidate, e.candidateCount = set, 1
	}
	if e.candidateCount >= f.cfg.StableFetches {
		e.stable, e.stableSeenAt = e.candidate, now
		e.candidate, e.candidateCount = nil, 0
		f.logger.Info("trusted issuer key set changed", "issuer", t.IssuerID, "set_hash", fmt.Sprintf("%X", e.stable.Hash), "keys", len(e.stable.Keys))
	}
}

// recordFailure counts a failed fetch. A failure breaks a pending
// candidate's run of consecutive fetches, so the candidate starts over; the
// stable set and its timestamp are kept.
func (f *Fetcher) recordFailure(t Target, err error) {
	f.mu.Lock()
	if e, ok := f.entries[t.IssuerID]; ok && e.target.JWKSURI == t.JWKSURI {
		e.candidate, e.candidateCount = nil, 0
	}
	f.mu.Unlock()

	f.failures.Add(1)
	reason := "fetch"
	switch {
	case errors.Is(err, errAddressNotAllowed):
		reason = "address"
	case errors.Is(err, context.DeadlineExceeded):
		reason = "timeout"
	case errors.Is(err, types.ErrInvalidJWK), errors.Is(err, types.ErrEmptyJWKS):
		reason = "invalid"
	}
	labels := append(issuerLabels(t.IssuerID), telemetry.NewLabel("reason", reason))
	telemetry.IncrCounterWithLabels([]string{"jwk_fetch_failure_total"}, 1, labels)
	f.logger.Warn("trusted issuer key set fetch failed", "issuer", t.IssuerID, "reason", reason, "err", err)
}

func issuerLabels(issuerID string) []metrics.Label {
	return []metrics.Label{telemetry.NewLabel("issuer", issuerID)}
}
