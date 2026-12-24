package api

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/JESUSLUG/TowerCrane/backend/internal/auth"
	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/manifest"
	"github.com/gin-gonic/gin"
)

// Emergency locks: an admin stops every apply and destroy of an Application
// or a group. Plans still run (they only read), and so do an admin's
// emergency operations.
//
// Requests are refused early, but what counts is the check right before the
// engine changes the cloud (see lockedNow): a lock set while an operation
// waits or plans stops it too. One that is already applying is left to
// finish: cutting it would leave the resources halfway.

// lockError is why an operation is refused; "" when nothing holds it.
// If the locks can't be read, nothing goes through.
func (oh *OperationHandler) lockError(repoID, application string) string {
	if oh.locks == nil {
		return ""
	}
	locks, err := oh.locks.List(repoID)
	if err != nil {
		return "Refused: failed to check whether it is locked: " + err.Error()
	}
	for _, l := range locks {
		if !l.Holds(application) {
			continue
		}
		what := application
		if l.Scope == db.LockGroup {
			what = "The group " + l.Name
		}
		return fmt.Sprintf("%s is locked by %s: %s. An admin has to unlock it first.", what, l.CreatedBy, l.Reason)
	}
	return ""
}

// lockedNow is the last check before an operation changes the cloud.
func (oh *OperationHandler) lockedNow(op *db.Operation) string {
	if op.Emergency {
		return ""
	}
	return oh.lockError(op.RepositoryID, op.Application)
}

// actorName is how a person is recorded: "@login", or the email.
func actorName(users *db.UserStore, userID string) string {
	if u, err := users.GetUserByID(userID); err == nil {
		switch {
		case u.GitHubLogin.Valid && u.GitHubLogin.String != "":
			return "@" + u.GitHubLogin.String
		case u.Email != "":
			return u.Email
		}
	}
	return userID
}

type LockHandler struct {
	store     *db.LockStore
	repoStore *db.RepositoryStore
	userStore *db.UserStore
	projects  *db.ProjectStore
	snapshots *SnapshotStore
	gh        *GitHubAccess
}

// List returns the locks of what the caller can see: the ones of their
// Applications, and the ones of those Applications' groups.
// GET /projects/:project_id/locks
func (h *LockHandler) List(c *gin.Context) {
	project := c.Param("project_id")
	locks, err := h.store.List(project)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list the locks"})
		return
	}
	who := accessFrom(c)
	c.JSON(http.StatusOK, gin.H{"locks": slices.DeleteFunc(locks, func(l *db.Lock) bool {
		if l.Scope == db.LockGroup {
			return !who.CanInGroup(auth.RoleReadOnly, project, l.Name)
		}
		return !who.Can(auth.RoleReadOnly, project, l.Name)
	})})
}

// Lock stops an Application or a group.
// PUT /projects/:project_id/locks/:scope/:name
func (h *LockHandler) Lock(c *gin.Context) {
	var req struct {
		Reason string `json:"reason"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if len(reason) < 5 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "say why (at least a few words): it is shown while it is locked"})
		return
	}
	l := &db.Lock{Scope: c.Param("scope"), Name: c.Param("name"), Reason: reason}
	if l.Scope != db.LockApplication && l.Scope != db.LockGroup {
		c.JSON(http.StatusBadRequest, gin.H{"error": `lock an "application" or a "group"`})
		return
	}
	repo, err := h.repoStore.GetRepositoryByID(c.Param("project_id"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "project not found"})
		return
	}
	// A lock on a name that doesn't exist would stop nothing.
	snap := h.snapshots.Get(repo.ID)
	if snap == nil {
		if snap, err = h.snapshots.readSnapshot(context.Background(), h.gh, repo, ""); err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
			return
		}
	}
	loaded := manifest.LoadIn(snap.Files, h.projects.Layout(repo.ID))
	exists := loaded.Group(l.Name) != nil
	if l.Scope == db.LockApplication {
		exists = slices.ContainsFunc(loaded.Apps, func(a *manifest.Application) bool { return a.Metadata.Name == l.Name })
	}
	if !exists && len(loaded.Errors) == 0 { // with invalid manifests it may be one of them
		c.JSON(http.StatusNotFound, gin.H{"error": fmt.Sprintf("no %s %s in the project's manifests", l.Scope, l.Name)})
		return
	}
	l.RepositoryID, l.CreatedBy = repo.ID, actorName(h.userStore, c.GetString("user_id"))
	added, err := h.store.Add(l)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save the lock"})
		return
	}
	if !added {
		c.JSON(http.StatusConflict, gin.H{"error": l.Name + " is already locked"})
		return
	}
	log.Printf("locks: %s locked %s %q of %s: %s", l.CreatedBy, l.Scope, l.Name, repo.FullName, reason)
	c.JSON(http.StatusOK, l)
}

// Unlock lets it go on. Nothing is applied by it: what was planned meanwhile
// waits for a "yes".
// DELETE /projects/:project_id/locks/:scope/:name
func (h *LockHandler) Unlock(c *gin.Context) {
	project, scope, name := c.Param("project_id"), c.Param("scope"), c.Param("name")
	removed, err := h.store.Delete(project, scope, name)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to unlock"})
		return
	}
	if !removed {
		c.JSON(http.StatusNotFound, gin.H{"error": name + " is not locked"})
		return
	}
	log.Printf("locks: %s unlocked %s %q of project %s", actorName(h.userStore, c.GetString("user_id")), scope, name, project)
	c.Status(http.StatusNoContent)
}
