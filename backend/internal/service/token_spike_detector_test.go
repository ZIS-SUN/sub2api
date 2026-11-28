//go:build unit

package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func newTestSpikeDetector(spikeThreshold float64, blockSecs int) (*TokenSpikeDetector, *func() time.Time) {
	now := time.Unix(1_800_000_000, 0)
	nowFn := func() time.Time { return now }
	d := NewTokenSpikeDetector(TokenSpikeConfig{
		WindowMinutes:        5,
		SpikeThreshold:       spikeThreshold,
		BlockDurationSeconds: blockSecs,
	})
	d.now = nowFn
	return d, &nowFn
}

// TestTokenSpikeDetector_FirstCallNoSpike verifies the first Record never triggers.
func TestTokenSpikeDetector_FirstCallNoSpike(t *testing.T) {
	d, _ := newTestSpikeDetector(5.0, 300)
	spiked := d.Record(1, 10000)
	require.False(t, spiked, "first call must not spike")
	require.False(t, d.IsBlocked(1), "first call must not block")
}

// TestTokenSpikeDetector_SpikeAboveThreshold verifies that after EMA stabilises,
// a sudden large value exceeding SpikeThreshold triggers the spike.
func TestTokenSpikeDetector_SpikeAboveThreshold(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	d := NewTokenSpikeDetector(TokenSpikeConfig{
		WindowMinutes:        5,
		SpikeThreshold:       3.0,
		BlockDurationSeconds: 300,
	})
	d.now = func() time.Time { return now }

	// Warm the EMA with stable values.
	for i := 0; i < 20; i++ {
		spiked := d.Record(1, 100)
		require.False(t, spiked, "stable calls should not spike")
	}

	// Now send a value more than 3× the EMA baseline (~100).
	spiked := d.Record(1, 500)
	require.True(t, spiked, "500 tokens vs ~100 EMA with threshold 3.0 should spike")
	require.True(t, d.IsBlocked(1), "token should be blocked after spike")
}

// TestTokenSpikeDetector_BlockExpiresAfterDuration verifies IsBlocked goes false
// after BlockDurationSeconds elapses.
func TestTokenSpikeDetector_BlockExpiresAfterDuration(t *testing.T) {
	current := time.Unix(1_800_000_000, 0)
	d := NewTokenSpikeDetector(TokenSpikeConfig{
		WindowMinutes:        5,
		SpikeThreshold:       3.0,
		BlockDurationSeconds: 60,
	})
	d.now = func() time.Time { return current }

	// Warm then spike.
	for i := 0; i < 20; i++ {
		d.Record(1, 100)
	}
	spiked := d.Record(1, 500)
	require.True(t, spiked)
	require.True(t, d.IsBlocked(1))

	// Advance time to just before expiry.
	current = current.Add(59 * time.Second)
	require.True(t, d.IsBlocked(1), "should still be blocked 59s in")

	// Advance past expiry.
	current = current.Add(2 * time.Second)
	require.False(t, d.IsBlocked(1), "should be unblocked after block duration")
}

// TestTokenSpikeDetector_NilSafe verifies that a nil detector is a no-op.
func TestTokenSpikeDetector_NilSafe(t *testing.T) {
	var d *TokenSpikeDetector
	require.False(t, d.Record(1, 9999))
	require.False(t, d.IsBlocked(1))
}
