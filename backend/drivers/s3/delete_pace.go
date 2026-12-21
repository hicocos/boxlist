package s3

import (
	"context"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/client"
	"github.com/aws/aws-sdk-go/aws/request"
)

// All deletion workers on a mount share the provider's limit. Once throttled,
// stagger the next requests so the workers don't retry in a burst.
type deletePacer struct {
	mu      sync.Mutex
	next    time.Time
	spacing time.Duration
}

func (p *deletePacer) slowDown(delay time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if resume := time.Now().Add(delay); resume.After(p.next) {
		p.next = resume
	}
	p.spacing = max(p.spacing, min(delay/2, 4*time.Second))
}

func (p *deletePacer) wait(ctx context.Context) error {
	for {
		p.mu.Lock()
		delay := time.Until(p.next)
		if delay <= 0 {
			if delay < -time.Minute {
				p.spacing = 0
			}
			p.next = time.Now().Add(p.spacing)
			p.mu.Unlock()
			return ctx.Err()
		}
		p.mu.Unlock()
		if err := aws.SleepWithContext(ctx, delay); err != nil {
			return err
		}
	}
}

type deleteRetryer struct {
	client.DefaultRetryer
	pace   *deletePacer
	notify func(throttled bool)
}

func (d deleteRetryer) configure(r *request.Request) {
	r.Retryer = d
	// Signing runs on every attempt, including SDK retries.
	r.Handlers.Sign.PushFront(func(r *request.Request) {
		if err := d.pace.wait(r.Context()); err != nil {
			r.Error = err
		}
	})
}

func (d deleteRetryer) RetryRules(r *request.Request) time.Duration {
	// Retain the SDK's exponential backoff, jitter and Retry-After handling.
	delay := d.DefaultRetryer.RetryRules(r)
	throttled := r.IsErrorThrottle()
	if throttled {
		d.pace.slowDown(delay)
	}
	d.notify(throttled)
	return delay
}
