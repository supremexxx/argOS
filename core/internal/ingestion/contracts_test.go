package ingestion_test

import (
	"context"
	"errors"
	"github.com/supremexxx/argOS/core/internal/authorization"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/ingestion"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/privacy"
	"testing"
)

type filter func(context.Context, platform.Project, privacy.Validated) (privacy.Canonical, error)

func (f filter) Filter(c context.Context, p platform.Project, e privacy.Validated) (privacy.Canonical, error) {
	return f(c, p, e)
}

type store func(context.Context, platform.Project, privacy.Canonical) (ingestion.Commit, error)

func (s store) StoreAndEnqueueScoped(c context.Context, principal identity.Collector, e privacy.Canonical) (ingestion.Commit, error) {
	return s(c, principal.Project, e)
}

func TestPartialResultsAfterCommit(t *testing.T) {
	ctx := context.Background()
	collector := identity.Collector{Project: "server", KeyID: "key"}
	ids := []string{"new", "dup", "conflict", "invalid", "lost", "ambiguous", "ambiguous"}
	var batch []privacy.Validated
	for _, id := range ids {
		batch = append(batch, privacy.Validated{ID: id, Kind: "log.entry", JSON: "synthetic-private"})
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan []ingestion.Result, 1)
	service := ingestion.Service{Access: authorization.CollectionAccess{}, Policy: filter(func(ctx context.Context, p platform.Project, e privacy.Validated) (privacy.Canonical, error) {
		if e.ID == "invalid" {
			return privacy.Canonical{}, platform.Validation
		}
		return privacy.Canonical{ID: e.ID, Kind: e.Kind, JSON: "filtered"}, nil
	}), Work: store(func(ctx context.Context, p platform.Project, e privacy.Canonical) (ingestion.Commit, error) {
		if p != "server" || e.JSON != "filtered" {
			t.Error("cross-scope or unfiltered write")
		}
		switch e.ID {
		case "new":
			close(entered)
			<-release
			return ingestion.Created, nil
		case "dup":
			return ingestion.PreviouslyCommitted, nil
		case "conflict":
			return 0, platform.Conflict
		case "lost":
			return ingestion.Created, errors.New("synthetic-private")
		}
		t.Error("unexpected write")
		return 0, platform.Internal
	})}
	go func() {
		r, err := service.Ingest(ctx, collector, batch)
		if err != nil {
			t.Error(err)
		}
		done <- r
	}()
	<-entered
	select {
	case <-done:
		t.Fatal("early ACK")
	default:
	}
	close(release)
	got := <-done
	want := []string{"accepted", "duplicate", "rejected_permanent", "rejected_permanent", "retryable"}
	if len(got) != len(want) {
		t.Fatal(got)
	}
	for i, r := range got {
		if r.Status != want[i] || r.EventID != ids[i] {
			t.Fatal(r)
		}
	}
	if got[2].Reason != "id_conflict" || got[3].Reason != "invalid_event" || got[4].Reason != "" {
		t.Fatal(got)
	}
}
func TestCollectorScopeAndCancellation(t *testing.T) {
	access := authorization.CollectionAccess{}
	ctx := context.Background()
	principal := identity.Collector{Project: "alpha", KeyID: "key"}
	for _, tc := range []struct {
		action authorization.Action
		scope  platform.Project
		kind   string
	}{
		{authorization.Read, "alpha", "events"}, {authorization.Ingest, "beta", "events"}, {authorization.Ingest, "alpha", "users"}, {0, "alpha", "events"},
	} {
		if err := access.Check(ctx, principal, tc.action, authorization.Resource{Project: tc.scope, Kind: tc.kind}); err != platform.Forbidden {
			t.Fatal(err)
		}
	}
	service := ingestion.Service{Access: access}
	if _, err := service.Ingest(ctx, identity.Collector{}, nil); err != platform.Unauthorized {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := service.Ingest(ctx, principal, nil); err != platform.Deadline {
		t.Fatal(err)
	}
}
