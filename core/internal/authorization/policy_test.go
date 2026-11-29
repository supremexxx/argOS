package authorization

import (
	"context"
	"errors"
	"github.com/supremexxx/argOS/core/internal/platform"
	"testing"
)

func TestRoleMatrix(t *testing.T) {
	ops := []Operation{ReadTelemetry, Triage, CancelJob, ReplayJob, ImportArtifact, ConfigureProject, ManageProjectMembers, ManageOrganization, ExportData, DeleteData, ManageSystem, RecoverSystem, Collect, ReadSDKConfig, "unknown"}
	expected := map[Role]map[Operation]bool{
		OrganizationOwner: {ReadTelemetry: true, Triage: true, CancelJob: true, ReplayJob: true, ImportArtifact: true, ConfigureProject: true, ManageProjectMembers: true, ExportData: true, DeleteData: true},
		ProjectAdmin:      {ReadTelemetry: true, Triage: true, CancelJob: true, ReplayJob: true, ImportArtifact: true, ConfigureProject: true, ManageProjectMembers: true},
		Developer:         {ReadTelemetry: true, Triage: true, CancelJob: true, ReplayJob: true, ImportArtifact: true, ConfigureProject: true},
		Viewer:            {ReadTelemetry: true}, InstanceAdmin: {ReadTelemetry: true},
	}
	for role, allow := range expected {
		for _, op := range ops {
			r := Request{Authenticated: true, Active: true, Role: role, PrincipalOrganization: "org", ResourceOrganization: "org", PrincipalProject: "project", ResourceProject: "project", Operation: op, Granted: true, Reauthenticated: true}
			_, err := Evaluate(context.Background(), r)
			if (err == nil) != allow[op] {
				t.Errorf("%s %s: %v", role, op, err)
			}
		}
	}
}
func TestPolicyBoundaries(t *testing.T) {
	base := Request{Authenticated: true, Active: true, Role: Developer, PrincipalOrganization: "org", ResourceOrganization: "org", PrincipalProject: "p", ResourceProject: "p", Operation: ReadTelemetry}
	cases := []struct {
		name   string
		mutate func(*Request)
		want   error
	}{
		{"anonymous", func(r *Request) { r.Authenticated = false }, platform.Unauthorized}, {"inactive", func(r *Request) { r.Active = false }, platform.Unauthorized}, {"organization", func(r *Request) { r.ResourceOrganization = "other" }, platform.Forbidden}, {"project", func(r *Request) { r.ResourceProject = "other" }, platform.Forbidden}, {"missing scope", func(r *Request) { r.ResourceProject = "" }, platform.Forbidden}, {"token scope", func(r *Request) { r.Token = true }, platform.Forbidden}, {"mfa", func(r *Request) { r.MFARequired = true }, platform.Forbidden}, {"ungranted import", func(r *Request) { r.Operation = ImportArtifact }, platform.Forbidden}, {"reauth", func(r *Request) { r.Role = OrganizationOwner; r.Operation = ExportData }, platform.Forbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := base
			tc.mutate(&r)
			if _, err := Evaluate(context.Background(), r); !errors.Is(err, tc.want) {
				t.Fatal(err)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Evaluate(ctx, base); !errors.Is(err, platform.Deadline) {
		t.Fatal(err)
	}
	collector := Request{Authenticated: true, Active: true, Collector: true, PrincipalProject: "p", ResourceProject: "p", PrincipalEnvironment: "prod", ResourceEnvironment: "prod", Operation: Collect}
	if _, err := Evaluate(context.Background(), collector); err != nil {
		t.Fatal(err)
	}
	collector.ResourceEnvironment = "dev"
	if _, err := Evaluate(context.Background(), collector); !errors.Is(err, platform.Forbidden) {
		t.Fatal(err)
	}
	owner := base
	owner.Role = OrganizationOwner
	owner.Operation = ExportData
	owner.Reauthenticated = true
	owner.MFARequired = true
	owner.MFAAuthenticated = true
	d, err := Evaluate(context.Background(), owner)
	if err != nil || !d.Audit {
		t.Fatal(d, err)
	}
}

func TestOrganizationSystemAndDelegation(t *testing.T) {
	base := Request{Authenticated: true, Active: true, Role: OrganizationOwner, PrincipalOrganization: "org", ResourceOrganization: "org", Operation: ManageOrganization}
	decision, err := Evaluate(context.Background(), base)
	if err != nil || !decision.Audit {
		t.Fatal("organization", decision, err)
	}
	base.Token = true
	if _, err = Evaluate(context.Background(), base); !errors.Is(err, platform.Forbidden) {
		t.Fatal("token scope", err)
	}
	base.TokenAllows = true
	if _, err = Evaluate(context.Background(), base); err != nil {
		t.Fatal("scoped token", err)
	}
	admin := Request{Authenticated: true, Active: true, Role: InstanceAdmin, Operation: RecoverSystem}
	decision, err = Evaluate(context.Background(), admin)
	if err != nil || !decision.Audit {
		t.Fatal("system", decision, err)
	}
	admin.ResourceOrganization = "org"
	admin.ResourceProject = "p"
	admin.PrincipalOrganization = "org"
	admin.PrincipalProject = "p"
	admin.Operation = ReadTelemetry
	if _, err = Evaluate(context.Background(), admin); !errors.Is(err, platform.Forbidden) {
		t.Fatal("implicit system data access", err)
	}
	admin.Granted = true
	if _, err = Evaluate(context.Background(), admin); err != nil {
		t.Fatal("explicit grant", err)
	}
	projectAdmin := Request{Authenticated: true, Active: true, Role: ProjectAdmin, PrincipalOrganization: "org", ResourceOrganization: "org", PrincipalProject: "p", ResourceProject: "p", Operation: ManageProjectMembers}
	if _, err = Evaluate(context.Background(), projectAdmin); !errors.Is(err, platform.Forbidden) {
		t.Fatal("missing delegation", err)
	}
	projectAdmin.Granted = true
	decision, err = Evaluate(context.Background(), projectAdmin)
	if err != nil || !decision.Audit {
		t.Fatal("delegation", decision, err)
	}
}
