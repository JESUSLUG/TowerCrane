package api

import (
	"context"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
	"github.com/gin-gonic/gin"
)

// OverrideHandler: admins' emergency change of the cloud account a Group runs
// with (see cloudaccess.go). The Group's manifest stays the truth: the
// override is dropped as soon as the manifest names another account.
type OverrideHandler struct {
	repoStore    *db.RepositoryStore
	userStore    *db.UserStore
	integrations *db.IntegrationStore
	projects     *db.ProjectStore
	snapshots    *SnapshotStore
	gh           *GitHubAccess
}

func NewOverrideHandler(repoStore *db.RepositoryStore, userStore *db.UserStore, integrations *db.IntegrationStore,
	projects *db.ProjectStore, snapshots *SnapshotStore, gh *GitHubAccess) *OverrideHandler {
	return &OverrideHandler{repoStore: repoStore, userStore: userStore, integrations: integrations, projects: projects, snapshots: snapshots, gh: gh}
}

type overrideRequest struct {
	CloudAccountID string `json:"cloud_account_id" binding:"required"`
	Reason         string `json:"reason"`
}

// Set points a Group at another existing cloud account.
// PUT /projects/:project_id/groups/:group/cloud-account
func (h *OverrideHandler) Set(c *gin.Context) {
	var req overrideRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "cloud_account_id is required"})
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if len(reason) < 5 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "say why (at least a few words): it is recorded with the override"})
		return
	}
	repo, err := h.repoStore.GetRepositoryByID(c.Param("project_id"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "project not found"})
		return
	}
	// The Group as TowerCrane last read it (what operations run with).
	snap := h.snapshots.Get(repo.ID)
	if snap == nil {
		if snap, err = h.snapshots.readSnapshot(context.Background(), h.gh, repo, ""); err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
			return
		}
	}
	group := manifest.LoadIn(snap.Files, h.projects.Layout(repo.ID)).Group(c.Param("group"))
	if group == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no group " + c.Param("group") + " in the project's manifests"})
		return
	}
	acct, err := h.integrations.GetCloudAccount(req.CloudAccountID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "cloud account not found"})
		return
	}
	if acct.Name == group.Spec.CloudAccount {
		c.JSON(http.StatusBadRequest, gin.H{"error": "that is already the account the group's manifest names; remove the override instead"})
		return
	}

	who := c.GetString("user_id")
	if u, err := h.userStore.GetUserByID(who); err == nil {
		switch {
		case u.GitHubLogin.Valid && u.GitHubLogin.String != "":
			who = "@" + u.GitHubLogin.String
		case u.Email != "":
			who = u.Email
		}
	}
	o := &db.CloudAccountOverride{
		RepositoryID: repo.ID, Group: group.Metadata.Name, CloudAccountID: acct.ID, CloudAccount: acct.Name,
		DeclaredAccount: group.Spec.CloudAccount, Reason: reason, CreatedBy: who, CreatedAt: time.Now().UTC(),
	}
	if err := h.integrations.SetCloudAccountOverride(o); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save the override"})
		return
	}
	log.Printf("cloud access: %s set an emergency override on %s group %q: %s instead of %s (%s)",
		who, repo.FullName, o.Group, o.CloudAccount, o.DeclaredAccount, reason)
	c.JSON(http.StatusOK, o)
}

// Clear sends a Group back to the account its manifest names.
// DELETE /projects/:project_id/groups/:group/cloud-account
func (h *OverrideHandler) Clear(c *gin.Context) {
	repoID, group := c.Param("project_id"), c.Param("group")
	if err := h.integrations.DeleteCloudAccountOverride(repoID, group); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to remove the override"})
		return
	}
	log.Printf("cloud access: %s removed the override of group %q in repository %s", c.GetString("user_id"), group, repoID)
	c.Status(http.StatusNoContent)
}
