package transport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/supremexxx/argOS/core/internal/events"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
	"github.com/supremexxx/argOS/core/internal/privacy"
)

type listAuth struct{}

func (listAuth) Authenticate(*http.Request) (identity.Principal, error) {
	return identity.Member{UserID: "user"}, nil
}

type revokingAccess struct{ calls int }

func (a *revokingAccess) CanListEvents(context.Context, identity.Principal, platform.Project) error {
	a.calls++
	if a.calls > 1 {
		return platform.Forbidden
	}
	return nil
}

type listRepository struct{}

func (listRepository) Get(context.Context, platform.Project, string) (privacy.Canonical, error) {
	return privacy.Canonical{}, platform.NotFound
}
func (listRepository) List(context.Context, events.Query) (events.Page, error) {
	return events.Page{Events: []privacy.Canonical{{JSON: `{"sensitive":"must-not-be-returned"}`}}}, nil
}
func TestListDoesNotReturnDataWhenAuthorizationRevoked(t *testing.T) {
	a := &revokingAccess{}
	h := EventListHandler{Auth: listAuth{}, Access: a, Events: listRepository{}}
	req := httptest.NewRequest("GET", "/api/v1/projects/00000000-0000-4000-8000-000000000001/events", nil)
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	if res.Code != http.StatusNotFound || strings.Contains(res.Body.String(), "must-not-be-returned") || a.calls != 2 {
		t.Fatal(res.Code, res.Body.String(), a.calls)
	}
}
