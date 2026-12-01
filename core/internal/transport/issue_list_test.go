package transport

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/supremexxx/argOS/core/internal/grouping"
	"github.com/supremexxx/argOS/core/internal/identity"
	"github.com/supremexxx/argOS/core/internal/platform"
)

type listFake struct {
	events []error
	asked  grouping.IssueQuery
}

func (f *listFake) Authenticate(*http.Request) (identity.Principal, error) {
	return identity.Member{}, nil
}
func (f *listFake) CanListIssues(context.Context, identity.Principal, platform.Project) error {
	return nil
}
func (f *listFake) CanListEvents(context.Context, identity.Principal, platform.Project) error {
	err := f.events[0]
	f.events = f.events[1:]
	return err
}
func (f *listFake) ListIssues(_ context.Context, q grouping.IssueQuery) (grouping.IssuePage, error) {
	f.asked = q
	return grouping.IssuePage{Issues: []grouping.IssueSummary{{ID: "i", Type: "error.exception", Title: "PrivateError"}}}, nil
}

func TestIssueDescriptionsNeedEventAccess(t *testing.T) {
	for name, test := range map[string]struct {
		events    []error
		status    int
		described bool
	}{
		"allowed":     {[]error{nil, nil}, http.StatusOK, true},
		"refused":     {[]error{platform.NotFound}, http.StatusOK, false},
		"revoked":     {[]error{nil, platform.NotFound}, http.StatusOK, false},
		"unavailable": {[]error{platform.Unavailable}, http.StatusServiceUnavailable, false},
	} {
		fake := &listFake{events: test.events}
		response := httptest.NewRecorder()
		IssueListHandler{Auth: fake, Access: fake, Issues: fake}.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "https://localhost/api/v1/projects/00000000-0000-4000-8000-000000000001/issues", nil))
		if response.Code != test.status || strings.Contains(response.Body.String(), "PrivateError") != test.described {
			t.Fatal(name, response.Code, response.Body.String())
		}
	}
}
