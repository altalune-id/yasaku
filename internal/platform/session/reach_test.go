package session

import (
	"testing"

	"github.com/google/uuid"
)

func TestPrincipal_Reach(t *testing.T) {
	orgID, own, sibling, otherOrg := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	postA, postB := uuid.New(), uuid.New()

	person := Principal{UserID: uuid.New(), Source: SourceOIDC, ActiveOrgID: orgID, ActiveProjectID: own}
	key := Principal{Source: SourceAPIKey, ActiveOrgID: orgID, ActiveProjectID: own, ProjectIDs: []uuid.UUID{own}}
	narrow := key
	narrow.ResourceIDs = []uuid.UUID{postA}
	projectless := Principal{Source: SourceAPIKey, ActiveOrgID: orgID, ActiveProjectID: own}
	orgWide := Principal{Source: SourceAPIKey, ActiveOrgID: orgID, AllProjects: true}
	selected := Principal{Source: SourceAPIKey, ActiveOrgID: orgID, ProjectIDs: []uuid.UUID{own, sibling}}

	tests := []struct {
		name         string
		p            Principal
		org, project uuid.UUID
		resource     uuid.UUID
		wantProject  bool
		wantWhole    bool
		wantResource bool
	}{
		{"a person reaches their own project", person, orgID, own, postA, true, true, true},
		{"a person reaches a sibling project in their org", person, orgID, sibling, postB, true, true, true},
		{"a person never reaches another org", person, otherOrg, sibling, postB, false, false, false},
		{"a key reaches its own project", key, orgID, own, postA, true, true, true},
		{"a key never reaches a sibling project", key, orgID, sibling, postB, false, false, false},
		{"a key never reaches another org", key, otherOrg, own, postA, false, false, false},
		{"a resource-bound key reaches its resource", narrow, orgID, own, postA, true, false, true},
		{"a resource-bound key never reaches another resource", narrow, orgID, own, postB, true, false, false},
		{"a key granted no project reaches nothing", projectless, orgID, own, postA, false, false, false},
		{"an all-projects key reaches every project of its org", orgWide, orgID, sibling, postB, true, true, true},
		{"an all-projects key never reaches another org", orgWide, otherOrg, sibling, postB, false, false, false},
		{"a selected-projects key reaches each granted project", selected, orgID, sibling, postB, true, true, true},
		{"a selected-projects key never reaches an ungranted project", selected, orgID, uuid.New(), postB, false, false, false},
		{"the zero principal reaches nothing", Principal{}, uuid.Nil, uuid.Nil, uuid.Nil, false, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.p.ReachesProject(tt.org, tt.project); got != tt.wantProject {
				t.Errorf("ReachesProject = %v, want %v", got, tt.wantProject)
			}
			if got := tt.p.ReachesWholeProject(tt.org, tt.project); got != tt.wantWhole {
				t.Errorf("ReachesWholeProject = %v, want %v", got, tt.wantWhole)
			}
			if got := tt.p.ReachesResource(tt.org, tt.project, tt.resource); got != tt.wantResource {
				t.Errorf("ReachesResource = %v, want %v", got, tt.wantResource)
			}
		})
	}
}

func TestPrincipal_PinnedToOrg(t *testing.T) {
	orgID := uuid.New()
	tests := []struct {
		name string
		p    Principal
		want bool
	}{
		{"api key", Principal{Source: SourceAPIKey, ActiveOrgID: orgID}, true},
		{"system", System(orgID, uuid.Nil, nil), true},
		{"oidc", Principal{Source: SourceOIDC, UserID: uuid.New(), ActiveOrgID: orgID}, false},
		{"token", Principal{Source: SourceToken, UserID: uuid.New(), ActiveOrgID: orgID}, false},
		{"local", Principal{Source: SourceLocal, UserID: uuid.New(), ActiveOrgID: orgID}, false},
		{"genesis", Principal{Source: SourceGenesis, UserID: uuid.New(), ActiveOrgID: orgID}, false},
	}
	for _, tt := range tests {
		if got := tt.p.PinnedToOrg(); got != tt.want {
			t.Errorf("%s: PinnedToOrg = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestSystem_IsAnOrgWideMachine(t *testing.T) {
	orgID, projectID := uuid.New(), uuid.New()
	scopes := []string{"a", "b"}
	p := System(orgID, projectID, scopes)
	scopes[0] = "mutated"

	if p.Source != SourceSystem || p.Name != "stdio" {
		t.Fatalf("System = %+v, want source system named stdio", p)
	}
	if p.UserID != uuid.Nil || p.KeyID != uuid.Nil || p.KeyOwnerID != uuid.Nil {
		t.Fatalf("System carries an identity: %+v", p)
	}
	if p.ActiveOrgID != orgID || p.ActiveProjectID != projectID || !p.AllProjects {
		t.Fatalf("System = %+v, want pinned to %s/%s with every project", p, orgID, projectID)
	}
	if p.Scopes[0] != "a" {
		t.Fatal("System must copy its scopes")
	}
	if p.ReachesProject(uuid.New(), projectID) {
		t.Fatal("System reached another org")
	}
}
