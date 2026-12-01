package ingestion

import (
	"context"

	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/privacy"
)

// Receive filters and stores the events of a decoded envelope and acknowledges
// each identifiable one. Events whose identifier repeats get no row. A failure
// to store, whatever its cause, leaves the event retryable.
func (s Service) Receive(ctx context.Context, collector identity.Collector, envelope Envelope) (Ack, error) {
	ack := Ack{EnvelopeID: envelope.ID, Results: []Row{}}
	count := map[string]int{}
	for _, event := range envelope.Events {
		count[event.ID]++
	}
	var batch []privacy.Validated
	for _, event := range envelope.Events {
		if event.ID != "" && count[event.ID] == 1 && event.Rejection == "" {
			batch = append(batch, privacy.Validated{ID: event.ID, Kind: event.Kind, JSON: event.JSON})
		}
	}
	stored := map[string]Result{}
	if len(batch) > 0 {
		results, err := s.Ingest(ctx, collector, batch)
		if err != nil && len(results) == 0 {
			return ack, err
		}
		for _, result := range results {
			stored[result.EventID] = result
		}
	}
	for _, event := range envelope.Events {
		if event.ID == "" || count[event.ID] != 1 {
			continue
		}
		row := Row{EventID: event.ID, Status: "retryable"}
		switch result := stored[event.ID]; {
		case event.Rejection != "":
			row.Status, row.Code = "rejected_permanent", "invalid_event"
			if event.Rejection == "event_too_large" {
				row.Code = "oversize"
			}
		case result.Status == "accepted" || result.Status == "duplicate":
			row.Status, row.Durable = result.Status, true
		case result.Status == "rejected_permanent":
			row.Status, row.Code = result.Status, result.Reason
		}
		ack.Results = append(ack.Results, row)
	}
	return ack, nil
}
