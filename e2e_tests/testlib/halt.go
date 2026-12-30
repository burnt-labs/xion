package testlib

import (
	"context"
	"fmt"
	"time"

	"github.com/cosmos/interchaintest/v11/testutil"
)

const (
	haltTimeout      = 45 * time.Second
	haltSettle       = 5 * time.Second // several blocks at the suite's 1-2s commit timeouts
	haltPollInterval = 500 * time.Millisecond
)

// WaitForHalt waits until chain has stopped at haltHeight, the height of a
// software upgrade plan. It returns once the chain has reached haltHeight and
// stayed there for haltSettle, and fails if the chain passes haltHeight or
// hasn't halted within haltTimeout.
//
// testutil.WaitForBlocks can't do this: a halted chain never produces the next
// block, so waiting for one always runs into the timeout.
func WaitForHalt(ctx context.Context, chain testutil.ChainHeighter, haltHeight int64) error {
	return waitForHalt(ctx, chain, haltHeight, haltTimeout, haltSettle, haltPollInterval)
}

func waitForHalt(ctx context.Context, chain testutil.ChainHeighter, haltHeight int64, timeout, settle, poll time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var reached time.Time
	for {
		height, err := chain.Height(ctx)
		if err != nil {
			return fmt.Errorf("fetching height while waiting for the halt at %d: %w", haltHeight, err)
		}
		if height > haltHeight {
			return fmt.Errorf("chain did not halt at %d: it is at height %d", haltHeight, height)
		}
		if height == haltHeight {
			if reached.IsZero() {
				reached = time.Now()
			}
			if time.Since(reached) >= settle {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("chain at height %d has not halted at %d within %s: %w", height, haltHeight, timeout, ctx.Err())
		case <-time.After(poll):
		}
	}
}
