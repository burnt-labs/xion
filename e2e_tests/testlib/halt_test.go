package testlib

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// fakeHeights returns its heights one per call and then repeats the last one.
type fakeHeights struct {
	heights []int64
	err     error
	calls   int
}

func (f *fakeHeights) Height(context.Context) (int64, error) {
	if f.err != nil {
		return 0, f.err
	}
	i := min(f.calls, len(f.heights)-1)
	f.calls++
	return f.heights[i], nil
}

func TestWaitForHalt(t *testing.T) {
	const (
		timeout = 400 * time.Millisecond
		settle  = 50 * time.Millisecond
		poll    = 5 * time.Millisecond
	)

	t.Run("returns once the height has settled, well before the timeout", func(t *testing.T) {
		start := time.Now()
		require.NoError(t, waitForHalt(t.Context(), &fakeHeights{heights: []int64{8, 9, 10}}, 10, timeout, settle, poll))
		require.GreaterOrEqual(t, time.Since(start), settle)
		require.Less(t, time.Since(start), timeout)
	})

	t.Run("fails when the chain moves on during the settle time", func(t *testing.T) {
		err := waitForHalt(t.Context(), &fakeHeights{heights: []int64{9, 10, 10, 11}}, 10, timeout, settle, poll)
		require.ErrorContains(t, err, "it is at height 11")
	})

	t.Run("fails at the timeout when the chain stops short", func(t *testing.T) {
		err := waitForHalt(t.Context(), &fakeHeights{heights: []int64{9}}, 10, timeout, settle, poll)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorContains(t, err, "chain at height 9 has not halted at 10")
	})

	t.Run("returns a height error", func(t *testing.T) {
		rpcErr := errors.New("rpc down")
		require.ErrorIs(t, waitForHalt(t.Context(), &fakeHeights{err: rpcErr}, 10, timeout, settle, poll), rpcErr)
	})
}
