package postgres

import (
	"fmt"
	"time"

	pg "github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/postgres"
)

const (
	// DefaultScheduleRequestsRetention is how long the idempotency key of a
	// SetSchedule call is remembered (ADR-0016): far longer than any client
	// retries a request.
	DefaultScheduleRequestsRetention = 30 * 24 * time.Hour
	// MinScheduleRequestsRetention keeps the key at least a day, so a
	// misconfigured value can never turn a retry into a second change.
	MinScheduleRequestsRetention = 24 * time.Hour
)

// ScheduleRequestsRetention returns the retention rule for schedule_requests.
// It deletes only keys older than keep. A schedule itself is not in this table
// (it is in boxes), so it is never deleted, however old its key is.
func ScheduleRequestsRetention(keep time.Duration) (pg.RetentionRule, error) {
	if keep < MinScheduleRequestsRetention {
		return pg.RetentionRule{}, fmt.Errorf("SCHEDULE_REQUESTS_RETENTION=%s is too short: use at least %s", keep, MinScheduleRequestsRetention)
	}
	return pg.RetentionRule{Name: "schedule_requests", Table: "schedule_requests", Where: "created_at < $1", Keep: keep}, nil
}
