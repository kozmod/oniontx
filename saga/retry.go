package saga

import (
	"context"
	"time"

	"github.com/kozmod/oniontx/internal/errors"
)

type (
	// RetryPolicy defines the interface for retry strategy configuration.
	// It allows different retry strategies (simple, backoff, jitter) to be
	// used interchangeably with the WithRetry function.
	//
	// Implementations should provide:
	//   - Number of retry attempts after the initial call
	//   - Delay calculation based on the zero-based retry number (0 for the first retry)
	RetryPolicy interface {
		Attempts() uint32
		Delay(attempt uint32) time.Duration
	}

	// Backoff defines the interface for retry delay calculation.
	Backoff interface {
		Backoff(attempts uint32, delay time.Duration) time.Duration
	}

	// Jitter defines the interface for jitter strategy calculation.
	Jitter interface {
		Jitter(base time.Duration) time.Duration
	}
)

// baseRetryPolicy provides common fields and basic implementation for retry options.
type baseRetryPolicy struct {
	attempts uint32
	delay    time.Duration
	maxDelay time.Duration
}

// Attempts returns the configured number of retry attempts after the initial call.
func (o baseRetryPolicy) Attempts() uint32 {
	return o.attempts
}

// Delay returns a constant delay duration regardless of attempt number.
func (o baseRetryPolicy) Delay(_ uint32) time.Duration {
	return o.delay
}

// BaseRetryPolicy provides fixed-interval retry configuration.
// Each retry attempt waits the same amount of time.
type BaseRetryPolicy struct {
	baseRetryPolicy
}

// NewBaseRetryPolicy creates a new fixed-interval retry policy.
func NewBaseRetryPolicy(attempts uint32, delay time.Duration) BaseRetryPolicy {
	return BaseRetryPolicy{
		baseRetryPolicy: baseRetryPolicy{
			attempts: attempts,
			delay:    delay,
			maxDelay: -1,
		},
	}
}

// AdvancedRetryPolicy provides configurable retry behavior with pluggable
// backoff and jitter strategies. This allows for flexible composition of
// different retry algorithms.
type AdvancedRetryPolicy struct {
	baseRetryPolicy
	backoff Backoff
	jitter  Jitter
}

// NewAdvancedRetryPolicy creates a new advanced retry policy with the specified
// backoff strategy. A nil backoff uses ExponentialBackoff.
func NewAdvancedRetryPolicy(attempts uint32, delay time.Duration, backoff Backoff) AdvancedRetryPolicy {
	if backoff == nil {
		backoff = NewExponentialBackoff()
	}

	return AdvancedRetryPolicy{
		baseRetryPolicy: baseRetryPolicy{
			attempts: attempts,
			delay:    delay,
			maxDelay: -1,
		},
		backoff: backoff,
	}
}

// WithJitter adds jitter to the retry policy.
func (o AdvancedRetryPolicy) WithJitter(jitter Jitter) AdvancedRetryPolicy {
	o.jitter = jitter
	return o
}

// WithMaxDelay sets an upper bound for the delay duration.
func (o AdvancedRetryPolicy) WithMaxDelay(delay time.Duration) AdvancedRetryPolicy {
	o.maxDelay = delay
	return o
}

// Attempts returns the configured number of retry attempts after the initial call.
func (o AdvancedRetryPolicy) Attempts() uint32 {
	return o.attempts
}

// Delay returns the backoff delay for the given retry attempt.
func (o AdvancedRetryPolicy) Delay(i uint32) time.Duration {
	backoffTime := o.limitDelay(o.backoff.Backoff(i, o.delay))
	if o.jitter != nil {
		backoffTime = o.limitDelay(o.jitter.Jitter(backoffTime))
	}
	return backoffTime
}

func (o AdvancedRetryPolicy) limitDelay(delay time.Duration) time.Duration {
	if o.maxDelay > 0 && delay > o.maxDelay {
		return o.maxDelay
	}
	return delay
}

// WithRetry returns a function with retry logic for execution.
// It makes the initial call and then up to policy.Attempts() retry calls until fn succeeds.
// Before every retry, including the first one, it waits for policy.Delay(i), where i is the
// zero-based retry number: Delay(0) before the first retry, Delay(attempts-1) before the last.
// Context cancellation is checked before the initial call, before each retry, and while waiting
// for a retry delay.
//
// Behavior:
//   - If attempts = 0, the function executes fn once unless the context is already done, and returns its result
//   - On first successful execution, returns nil and sets status to ExecutionStatusSuccess
//   - On failure, retries up to policy.Attempts() times, waiting for policy.Delay(i) before each retry
//   - policy.Delay is called policy.Attempts() times when all retries are executed
//   - Context cancellation is respected before each attempt and during retry delays
//   - Errors from failed attempts are recorded when Track supports internal state updates
//   - Each retry attempt is wrapped with a "retry [N]" prefix for error context
//
// Return values:
//   - nil if any attempt succeeds
//   - ErrNilRetryPolicy if policy is nil
//   - ErrNilRetryFunc if fn is nil
//   - ErrRetryContextDone and the context error if context is cancelled before the initial call, before a retry, or during a retry delay
//   - The original operation error if the initial call fails and no retries are configured
//   - ErrRetryFailed joined with the final cause if retries are configured and execution fails
//
// Cancellation before the initial call leaves Track unchanged and does not return
// ErrRetryFailed. Returned errors preserve their causes for errors.Is and errors.As.
func WithRetry(policy RetryPolicy, fn func(ctx context.Context, track Track) error) func(context.Context, Track) error {
	return func(ctx context.Context, track Track) error {
		if policy == nil {
			return ErrNilRetryPolicy
		}
		if fn == nil {
			return ErrNilRetryFunc
		}
		if err := ctx.Err(); err != nil {
			return errors.Join(ErrRetryContextDone, err)
		}

		// first call
		var (
			attempts = policy.Attempts()
		)

		err := fn(ctx, track)
		switch {
		case err == nil:
			applyTrackAct(track, newTrackSucceededAct())
			return nil
		case err != nil:
			applyTrackAct(track, newTrackFailedAct(err))
		}
		if attempts == 0 {
			return err
		}

		// Wait before each retry, including the first one.
	stop:
		for i := range attempts {
			retryTrack := newExecutionRetryTrack(track, i)
			if waitErr := ctx.Err(); waitErr != nil {
				err = errors.Join(ErrRetryContextDone, waitErr)
				retryTrack.apply(newTrackFailedAct(err))
				break stop
			}
			if waitErr := waitRetryDelay(ctx, policy.Delay(i)); waitErr != nil {
				err = errors.Join(ErrRetryContextDone, waitErr)
				retryTrack.apply(newTrackFailedAct(err))
				break stop
			}
			err = fn(ctx, retryTrack)
			if err == nil {
				retryTrack.apply(newTrackSucceededAct())
				break stop
			}
			retryTrack.apply(newTrackFailedAct(err))
		}

		if err != nil {
			return errors.Join(ErrRetryFailed, err)
		}
		return nil
	}
}

func waitRetryDelay(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}

	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}
