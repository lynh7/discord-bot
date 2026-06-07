package report

import (
	"context"
	"log"

	"github.com/robfig/cron/v3"
)

// Reporter is anything that can send a report to a channel.
type Reporter interface {
	SendReport(channelID string)
}

// Scheduler runs the daily report on a cron expression.
type Scheduler struct {
	cron      *cron.Cron
	schedule  string
	reporter  Reporter
	channelID string
}

func NewScheduler(schedule string, r Reporter, channelID string) *Scheduler {
	return &Scheduler{
		cron:      cron.New(),
		schedule:  schedule,
		reporter:  r,
		channelID: channelID,
	}
}

func (s *Scheduler) Start(ctx context.Context) {
	_, err := s.cron.AddFunc(s.schedule, func() {
		log.Println("running scheduled cluster report")
		s.reporter.SendReport(s.channelID)
	})
	if err != nil {
		log.Printf("failed to add cron job: %v", err)
		return
	}
	s.cron.Start()

	go func() {
		<-ctx.Done()
		s.cron.Stop()
	}()

	log.Printf("scheduled report: %s", s.schedule)
}
