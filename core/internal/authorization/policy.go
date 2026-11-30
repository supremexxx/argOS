package authorization

import (
	"context"

	"github.com/supremexxx/argOS/core/internal/platform"
)

type Role string

const (
	InstanceAdmin     Role = "instance_admin"
	OrganizationOwner Role = "organization_owner"
	ProjectAdmin      Role = "project_admin"
	Developer         Role = "developer"
	Viewer            Role = "viewer"
)

type Operation string

const (
	Collect              Operation = "collect"
	ReadSDKConfig        Operation = "read_sdk_config"
	ReadTelemetry        Operation = "read_telemetry"
	Triage               Operation = "triage"
	CancelJob            Operation = "cancel_job"
	ReplayJob            Operation = "replay_job"
	ImportArtifact       Operation = "import_artifact"
	ConfigureProject     Operation = "configure_project"
	ManageProjectMembers Operation = "manage_project_members"
	ManageOrganization   Operation = "manage_organization"
	ExportData           Operation = "export_data"
	DeleteData           Operation = "delete_data"
	ManageSystem         Operation = "manage_system"
	RecoverSystem        Operation = "recover_system"
)

// Request must be constructed from authenticated server-side identity,
// membership, credentials and the resolved resource, not telemetry fields.
type Request struct {
	Authenticated, Active                       bool
	Collector                                   bool
	Role                                        Role
	PrincipalOrganization, ResourceOrganization string
	PrincipalProject, ResourceProject           platform.Project
	PrincipalEnvironment, ResourceEnvironment   string
	Operation                                   Operation
	Granted                                     bool
	Token                                       bool
	TokenAllows                                 bool
	MFARequired, MFAAuthenticated               bool
	Reauthenticated                             bool
}
type Decision struct{ Audit bool }

// Evaluate implements a deny-by-default role and scope contract. The caller
// enforces audit atomically with any sensitive operation and rechecks deferred work.
func Evaluate(ctx context.Context, r Request) (Decision, error) {
	if ctx.Err() != nil {
		return Decision{}, platform.Deadline
	}
	if !r.Authenticated || !r.Active {
		return Decision{}, platform.Unauthorized
	}
	if r.Token && !r.TokenAllows {
		return Decision{}, platform.Forbidden
	}
	if r.MFARequired && !r.MFAAuthenticated {
		return Decision{}, platform.Forbidden
	}
	if r.Collector {
		if r.Token || (r.Operation != Collect && r.Operation != ReadSDKConfig) || r.PrincipalProject == "" || r.PrincipalProject != r.ResourceProject || (r.PrincipalEnvironment != "" && r.PrincipalEnvironment != r.ResourceEnvironment) {
			return Decision{}, platform.Forbidden
		}
		return Decision{}, nil
	}
	if r.Operation == Collect || r.Operation == ReadSDKConfig {
		return Decision{}, platform.Forbidden
	}
	if r.Operation == ManageSystem || r.Operation == RecoverSystem {
		if r.Role != InstanceAdmin || r.ResourceOrganization != "" || r.ResourceProject != "" {
			return Decision{}, platform.Forbidden
		}
		return Decision{Audit: true}, nil
	}
	if r.ResourceOrganization == "" || r.PrincipalOrganization != r.ResourceOrganization {
		return Decision{}, platform.Forbidden
	}
	if r.ResourceProject != "" && (r.PrincipalProject == "" || r.PrincipalProject != r.ResourceProject) {
		return Decision{}, platform.Forbidden
	}
	if r.Operation == ManageOrganization && r.ResourceProject != "" {
		return Decision{}, platform.Forbidden
	}
	if r.ResourceProject == "" && r.Operation != ManageOrganization {
		return Decision{}, platform.Forbidden
	}
	jobOperation := r.Operation == CancelJob || r.Operation == ReplayJob
	sensitive := r.Operation == ExportData || r.Operation == DeleteData
	if sensitive && !r.Reauthenticated {
		return Decision{}, platform.Forbidden
	}
	allowed := false
	switch r.Role {
	case OrganizationOwner:
		allowed = r.Operation == ManageOrganization || (r.ResourceProject != "" && (r.Operation == ReadTelemetry || r.Operation == Triage || r.Operation == ImportArtifact || r.Operation == ConfigureProject || r.Operation == ManageProjectMembers || sensitive || (jobOperation && r.Granted)))
	case ProjectAdmin:
		allowed = r.ResourceProject != "" && (r.Operation == ReadTelemetry || r.Operation == Triage || r.Operation == ImportArtifact || r.Operation == ConfigureProject || (r.Operation == ManageProjectMembers && r.Granted) || (jobOperation && r.Granted))
	case Developer:
		allowed = r.ResourceProject != "" && (r.Operation == ReadTelemetry || r.Operation == Triage || (r.Granted && (r.Operation == ImportArtifact || r.Operation == ConfigureProject || jobOperation)))
	case Viewer:
		allowed = r.ResourceProject != "" && r.Operation == ReadTelemetry
	case InstanceAdmin:
		allowed = r.ResourceProject != "" && r.Granted && r.Operation == ReadTelemetry
	}
	if !allowed {
		return Decision{}, platform.Forbidden
	}
	return Decision{Audit: sensitive || r.Operation == ManageOrganization || r.Operation == ManageProjectMembers || r.Operation == ConfigureProject || r.Operation == ImportArtifact || jobOperation || r.Operation == Triage}, nil
}
