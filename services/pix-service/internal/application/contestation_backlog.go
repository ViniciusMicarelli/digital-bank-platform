package application

import (
	"context"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	manualReviewGauge = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "pix_contestations_manual_review",
		Help: "Contestations parked for a person (money step refused for good); should be 0.",
	})
	nearDeadlineGauge = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "pix_contestations_blocked_near_deadline",
		Help: "BLOCKED contestations no analyst has decided whose analysis deadline is close; should be 0.",
	})
)

// NearDeadline is how close to its analysis deadline an undecided BLOCKED
// contestation counts as a backlog that needs a person today.
const NearDeadline = 24 * time.Hour

// UpdateBacklogGauges reads the two backlog numbers an operator must act on.
func (s *Service) UpdateBacklogGauges(ctx context.Context) {
	manual, near, err := s.store.ContestationBacklog(ctx, s.now(), NearDeadline)
	if err != nil {
		s.log.ErrorContext(ctx, "contestation backlog gauges", "error", err)
		return
	}
	manualReviewGauge.Set(float64(manual))
	nearDeadlineGauge.Set(float64(near))
}

// RunBacklogGauges keeps the gauges fresh until ctx ends.
func (s *Service) RunBacklogGauges(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		s.UpdateBacklogGauges(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
