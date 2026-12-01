package api

import (
	"fmt"
	"log"
	"slices"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
)

// Which cloud account a Group (or an Application without group) runs with.
//
// GitOps: for a project defined by a Project manifest, the manifests are the
// truth. The accounts project.yaml declares (spec.cloudAccounts) are usable as
// soon as they are merged, provided they exist in TowerCrane (manifests never
// carry credentials). Who may change the manifests is GitHub's business
// (branch protection, CODEOWNERS); TowerCrane only warns when that isn't in
// place (see protection.go).
//
// Projects created by hand have no project.yaml: their accounts are the ones
// an admin picks in the project's settings.
//
// Running a Group with an account its manifest doesn't name is always an
// EMERGENCY: an admin's override, recorded with who, when and why, shown on
// the project and in every operation log that uses it, and dropped as soon as
// the Group's manifest names a different account than when it was made.

// Cloud account states, as the resource map reports them.
const (
	accountUsable        = "attached"       // usable as declared
	accountOverride      = "override"       // an admin's emergency override is used instead
	accountNotRequested  = "not_requested"  // not in the Project manifest's spec.cloudAccounts
	accountNotAuthorized = "not_authorized" // project created by hand: not picked in its settings
	accountUnknown       = "unknown"        // no such account in TowerCrane
)

// accountState is the outcome for one declared account.
type accountState struct {
	// Account is the account to run with (nil when none is usable).
	Account *db.CloudAccount
	Status  string
	// Problem explains why the declared account can't be used.
	Problem  string
	Override *db.CloudAccountOverride
}

// cloudAccess resolves the accounts of one repository. Build one per request
// or operation (it reads the database once).
type cloudAccess struct {
	repo         *models.Repository
	integrations *db.IntegrationStore

	project   *db.Project // nil: no project for this repository
	picked    map[string]*db.CloudAccount
	overrides map[string]*db.CloudAccountOverride
}

func newCloudAccess(repo *models.Repository, integrations *db.IntegrationStore, projects *db.ProjectStore) (*cloudAccess, error) {
	ca := &cloudAccess{repo: repo, integrations: integrations, picked: map[string]*db.CloudAccount{}}
	accts, err := integrations.RepositoryCloudAccounts(repo.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to read the project's cloud accounts: %w", err)
	}
	for _, a := range accts {
		ca.picked[a.Name] = a
	}
	if ca.overrides, err = integrations.CloudAccountOverrides(repo.ID); err != nil {
		return nil, fmt.Errorf("failed to read the cloud account overrides: %w", err)
	}
	if projects != nil {
		if p, err := projects.Get(repo.ID); err == nil {
			ca.project = p
		}
	}
	return ca, nil
}

// fromManifest: the project is defined by a Project manifest (GitOps).
func (ca *cloudAccess) fromManifest() bool {
	return ca.project != nil && ca.project.ManifestFile != ""
}

// resolve decides the account for a Group (group may be "" for an
// Application without group) that declares `declared`. where names the
// declaration for messages.
func (ca *cloudAccess) resolve(group, declared, where string) accountState {
	if o := ca.overrides[group]; group != "" && o != nil {
		if o.DeclaredAccount == declared {
			if acct, err := ca.integrations.GetCloudAccount(o.CloudAccountID); err == nil {
				return accountState{Account: acct, Status: accountOverride, Override: o}
			}
		} else {
			// The manifest moved on: the override has done its job.
			if err := ca.integrations.DeleteCloudAccountOverride(ca.repo.ID, group); err == nil {
				log.Printf("cloud access: %s group %q now declares %q; dropped the override to %q",
					ca.repo.FullName, group, declared, o.CloudAccount)
			}
			delete(ca.overrides, group)
		}
	}
	if declared == "" {
		return accountState{}
	}
	if ca.fromManifest() {
		if !slices.Contains(ca.project.RequestedCloudAccounts, declared) {
			return accountState{Status: accountNotRequested, Problem: fmt.Sprintf(
				"cloud account %q (%s) is not declared by the project: add it to spec.cloudAccounts in %s",
				declared, where, ca.project.ManifestFile)}
		}
		acct, err := ca.integrations.GetCloudAccountByName(declared)
		if err != nil {
			return accountState{Status: accountUnknown, Problem: fmt.Sprintf(
				"cloud account %q (%s) not found in TowerCrane: an admin must create it in Integrations", declared, where)}
		}
		return accountState{Account: acct, Status: accountUsable}
	}
	// Project created by hand (or no project): the accounts an admin picked.
	if a := ca.picked[declared]; a != nil {
		return accountState{Account: a, Status: accountUsable}
	}
	if _, err := ca.integrations.GetCloudAccountByName(declared); err != nil {
		return accountState{Status: accountUnknown, Problem: fmt.Sprintf("cloud account %q (%s) not found in TowerCrane", declared, where)}
	}
	return accountState{Status: accountNotAuthorized, Problem: fmt.Sprintf(
		"cloud account %q (%s) is not one of the project's accounts: an admin can add it in the project's settings", declared, where)}
}

// fallback is the account an instance that names none runs with: the
// project's only account, if it has exactly one.
func (ca *cloudAccess) fallback() *db.CloudAccount {
	usable := map[string]*db.CloudAccount{}
	if ca.fromManifest() {
		for _, name := range ca.project.RequestedCloudAccounts {
			if a, err := ca.integrations.GetCloudAccountByName(name); err == nil {
				usable[name] = a
			}
		}
	} else {
		usable = ca.picked
	}
	if len(usable) != 1 {
		return nil
	}
	for _, a := range usable {
		return a
	}
	return nil
}

// overrideNote is the line an operation's log starts with when it runs
// with an override, so the history shows it.
func overrideNote(o *db.CloudAccountOverride) string {
	return fmt.Sprintf("⚠ EMERGENCY cloud account override on group %s: using %s instead of %s (by %s on %s: %s)",
		o.Group, o.CloudAccount, o.DeclaredAccount, o.CreatedBy, o.CreatedAt.Format("2006-01-02 15:04 MST"), o.Reason)
}
