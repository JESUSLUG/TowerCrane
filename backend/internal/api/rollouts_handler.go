package api

import (
	"net/http"
	"slices"
	"strings"

	"github.com/JESUSLUG/TowerCrane/backend/internal/auth"
	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/gin-gonic/gin"
)

// RolloutHandler exposes rollouts: people see the Applications they have a
// permission on and approvers retry them; admins reorder and pause/resume.
type RolloutHandler struct {
	store  *db.RolloutStore
	engine *RolloutEngine
}

func NewRolloutHandler(store *db.RolloutStore, engine *RolloutEngine) *RolloutHandler {
	return &RolloutHandler{store: store, engine: engine}
}

func (h *RolloutHandler) List(c *gin.Context) {
	rollouts, err := h.store.ListByRepository(c.Param("repo_id"), 10)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list rollouts"})
		return
	}
	out := make([]rolloutView, 0, len(rollouts))
	for _, r := range rollouts {
		if v := viewRollout(accessFrom(c), r); len(v.Items) > 0 || v.Hidden == 0 {
			out = append(out, v)
		}
	}
	c.JSON(http.StatusOK, gin.H{"rollouts": out})
}

// rolloutView is a rollout as someone may see it: the Applications they
// have no permission on are only counted.
type rolloutView struct {
	*db.Rollout
	Items  []*db.RolloutItem `json:"items"`
	Hidden int               `json:"hidden_items,omitempty"`
}

func viewRollout(access auth.Access, r *db.Rollout) rolloutView {
	v := rolloutView{Rollout: r, Items: []*db.RolloutItem{}}
	sees := func(app string) bool { return access.Can(auth.RoleReadOnly, r.RepositoryID, app) }
	var hidden []string
	for _, it := range r.Items {
		if !sees(it.Application) {
			hidden = append(hidden, it.Application)
		}
	}
	if len(hidden) == 0 {
		v.Items = r.Items
		return v
	}
	v.Hidden = len(hidden)
	for _, it := range r.Items {
		if !sees(it.Application) {
			continue
		}
		cp := *it
		cp.DependsOn = visibleNames(it.DependsOn, sees)
		// A reason may name another Application (a dependency that failed).
		for _, w := range strings.Fields(it.Message) {
			if name := strings.Trim(w, `"'.,:;()`); slices.Contains(hidden, name) {
				cp.Message = strings.ReplaceAll(cp.Message, w, strings.Replace(w, name, "another Application", 1))
			}
		}
		v.Items = append(v.Items, &cp)
	}
	return v
}

func visibleNames(names []string, sees func(string) bool) []string {
	out := []string{}
	for _, n := range names {
		if sees(n) {
			out = append(out, n)
		}
	}
	return out
}

type reorderRequest struct {
	// Order lists every Application of the rollout; each must come after
	// the Applications in its dependsOn.
	Order []string `json:"order" binding:"required"`
}

func (h *RolloutHandler) Reorder(c *gin.Context) {
	var req reorderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.engine.Reorder(c.Param("rollout_id"), req.Order); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	h.respond(c)
}

func (h *RolloutHandler) Pause(c *gin.Context)  { h.setPaused(c, true) }
func (h *RolloutHandler) Resume(c *gin.Context) { h.setPaused(c, false) }

func (h *RolloutHandler) setPaused(c *gin.Context, paused bool) {
	if err := h.engine.SetPaused(c.Param("rollout_id"), c.Param("application"), paused); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	h.respond(c)
}

// Retry plans an Application again; its approvers may do it.
func (h *RolloutHandler) Retry(c *gin.Context) {
	r, err := h.store.Get(c.Param("rollout_id"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "rollout not found"})
		return
	}
	if !canUse(c, auth.RoleApprover, r.RepositoryID, c.Param("application"), "rollout not found") {
		return
	}
	if err := h.engine.Retry(c.Param("rollout_id"), c.Param("application")); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	h.respond(c)
}

func (h *RolloutHandler) respond(c *gin.Context) {
	r, err := h.store.Get(c.Param("rollout_id"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "rollout not found"})
		return
	}
	c.JSON(http.StatusOK, viewRollout(accessFrom(c), r))
}
