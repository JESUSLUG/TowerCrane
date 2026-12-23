package api

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/JESUSLUG/TowerCrane/backend/internal/auth"
	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
)

func AuthMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		authHeader := c.GetHeader("Authorization")
		if authHeader == "" {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "missing authorization header"})
			c.Abort()
			return
		}

		parts := strings.SplitN(authHeader, " ", 2)
		if len(parts) != 2 || parts[0] != "Bearer" {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid authorization header"})
			c.Abort()
			return
		}

		claims, err := auth.VerifyJWT(parts[1])
		if err != nil {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid token"})
			c.Abort()
			return
		}

		c.Set("user_id", claims.Subject)
		c.Set("github_login", claims.GitHubLogin)
		c.Set("github_id", claims.GitHubID)
		if claims.IssuedAt != nil {
			c.Set("issued_at", claims.IssuedAt.Time)
		}
		c.Next()
	}
}

// AccessMiddleware reads what the caller may do from the database on every
// request (never from the JWT), so changing a permission or removing a
// person takes effect immediately. Must run after AuthMiddleware.
func AccessMiddleware(userStore *db.UserStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		access, err := userStore.GetAccess(c.GetString("user_id"))
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "user not found"})
			return
		}
		// A session from before the user signed out is over.
		revoked, err := userStore.SessionsRevokedAt(c.GetString("user_id"))
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "user not found"})
			return
		}
		if issued := c.GetTime("issued_at"); !revoked.IsZero() && (issued.IsZero() || issued.Before(revoked)) {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "session ended, sign in again"})
			return
		}
		c.Set("access", access)
		c.Next()
	}
}

// accessFrom is what the caller may do: nothing when it wasn't resolved.
func accessFrom(c *gin.Context) auth.Access {
	a, _ := c.Get("access")
	access, _ := a.(auth.Access)
	return access
}

// RequireAdmin rejects everyone else.
func RequireAdmin(c *gin.Context) {
	if !accessFrom(c).IsAdmin() {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "this action requires the admin role"})
	}
}

// requireSomewhere guards a project's route for whoever has the role on any
// part of it; the handler then only shows or runs that part. What someone
// can't see doesn't exist for them: 404, not 403.
func requireSomewhere(param string, min auth.Role) gin.HandlerFunc {
	return func(c *gin.Context) {
		a, project := accessFrom(c), c.Param(param)
		authorize(c, min, a.CanSomewhere(auth.RoleReadOnly, project), a.CanSomewhere(min, project), "project not found")
	}
}

// requireProject guards a route about the whole project.
func requireProject(param string, min auth.Role) gin.HandlerFunc {
	return func(c *gin.Context) {
		a, project := accessFrom(c), c.Param(param)
		authorize(c, min, a.CanSomewhere(auth.RoleReadOnly, project), a.CanProject(min, project), "project not found")
	}
}

// canUse checks the caller's role on one Application instance and answers
// the request when it isn't enough.
func canUse(c *gin.Context, min auth.Role, project, instance, notFound string) bool {
	a := accessFrom(c)
	return authorize(c, min, a.Can(auth.RoleReadOnly, project, instance), a.Can(min, project, instance), notFound)
}

func authorize(c *gin.Context, min auth.Role, sees, can bool, notFound string) bool {
	switch {
	case !sees:
		c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": notFound})
	case !can:
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "this action requires the " + string(min) + " role here"})
	}
	return sees && can
}
