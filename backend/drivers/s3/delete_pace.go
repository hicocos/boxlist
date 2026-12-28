package s3

import (
	"context"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/client"
	"github.com/aws/aws-sdk-go/aws/request"
)

// Pace all jobs on the mount, including retries and single-object fallback.
// Charge the previous request before starting the next one, so a small job
// after an idle period can still start immediately.
const (
	deleteBatchSize   = 250
	deletePerObject   = 2 * time.Millisecond
	deleteMinInterval = 50 * time.Millisecond
)

type deletePacer struct {
	mu        sync.Mutex
	next      time.Time
	spacing   time.Duration
	recoverAt time.Time
}

func (p *deletePacer) slowDown(delay time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	if resume := now.Add(delay); resume.After(p.next) {
		p.next = resume
	}
	p.spacing = min(max(2*p.spacing, time.Second, delay/2), 4*time.Second)
	p.recoverAt = p.next.Add(time.Minute)
}

func (p *deletePacer) wait(ctx context.Context, keys int) error {
	interval := max(deleteMinInterval, time.Duration(keys)*deletePerObject)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		p.mu.Lock()
		now := time.Now()
		delay := p.next.Sub(now)
		if delay <= 0 {
			// Gradually recover during long jobs as well as after idle time.
			for p.spacing > 0 && !now.Before(p.recoverAt) {
				p.spacing /= 2
				if p.spacing <= deleteMinInterval {
					p.spacing = 0
				}
				p.recoverAt = p.recoverAt.Add(time.Minute)
			}
			p.next = now.Add(max(interval, p.spacing))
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
	keys   int
	notify func(throttled bool)
}

func (d deleteRetryer) configure(r *request.Request) {
	r.Retryer = d
	// Signing runs on every attempt, including SDK retries.
	r.Handlers.Sign.PushFront(func(r *request.Request) {
		if err := d.pace.wait(r.Context(), d.keys); err != nil {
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
