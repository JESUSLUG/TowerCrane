package api

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"log"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/auth"
	"github.com/JESUSLUG/TowerCrane/backend/internal/cloud"
	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/githubapp"
	"github.com/JESUSLUG/TowerCrane/backend/internal/iac"
	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
	"github.com/gin-gonic/gin"
)

func SetupRoutes(router *gin.Engine, database *sql.DB, app *githubapp.App) {
	userStore := db.NewUserStore(database)
	repoStore := db.NewRepositoryStore(database)
	operationStore := db.NewOperationStore(database)
	integrationStore := db.NewIntegrationStore(database)

	gh := NewGitHubAccess(app, userStore)

	authHandler := NewAuthHandler(userStore, integrationStore, gh)
	repoHandler := NewRepositoryHandler(repoStore, userStore, integrationStore, gh)
	operationHandler := NewOperationHandler(operationStore, repoStore, userStore, integrationStore, gh)
	operationHandler.runner = mustRunner(database)
	prChecker := NewPRChecker(operationHandler, repoStore, integrationStore, gh)
	rolloutStore := db.NewRolloutStore(database)
	rollouts := NewRolloutEngine(operationHandler, rolloutStore, repoStore)
	rolloutHandler := NewRolloutHandler(rolloutStore, rollouts)
	integrationsHandler := NewIntegrationsHandler(integrationStore, repoStore, gh)
	// What TowerCrane last read of every repository (see snapshots.go).
	snapshots := NewSnapshotStore()
	projectStore := db.NewProjectStore(database, repoStore)
	operationHandler.locks = db.NewLockStore(database)
	lockHandler := &LockHandler{store: operationHandler.locks, repoStore: repoStore, userStore: userStore, projects: projectStore, snapshots: snapshots, gh: gh}
	scopes := &scopeCatalog{projects: projectStore, snapshots: snapshots}
	onboardingHandler := NewOnboardingHandler(userStore, integrationStore, scopes)
	adminHandler := NewAdminHandler(userStore, scopes)
	go NewTeamSync(userStore).Run(context.Background())
	mapHandler := NewMapHandler(repoStore, userStore, operationStore, integrationStore, gh, snapshots, projectStore)
	operationHandler.projects = projectStore
	repoHandler.projects = projectStore
	if PRCommentsEnabled() {
		rollouts.announce = NewPRCommenter(repoStore, projectStore, gh).Announce
	}
	// Projects come from Project manifests (kind: Project).
	projectSync := NewProjectSync(projectStore, repoStore, snapshots, gh, userStore)
	snapshots.onNew = func(repo *models.Repository, files map[string]string) { projectSync.Sync(repo, files) }
	teamsNow := NewTeamSync(userStore)
	teamsNow.wait = time.Second // someone is waiting
	repoHandler.onConnected = projectSync.Connected
	projectHandler := NewProjectHandler(projectStore, repoStore, integrationStore)
	overrideHandler := NewOverrideHandler(repoStore, userStore, integrationStore, projectStore, snapshots, gh)
	webhookHandler := NewWebhookHandler(repoStore, userStore, integrationStore, operationHandler, rollouts, prChecker, gh, snapshots, projectStore)

	rollouts.Resume()
	webhookHandler.RecheckAll()

	// Polling makes webhooks optional; with both, webhooks react instantly
	// and polling catches anything a lost delivery missed.
	poller := NewPoller(PollInterval(), repoStore, integrationStore, gh, webhookHandler, prChecker)
	go poller.Run(context.Background())

	// Jobs: scheduled apply/destroy of ephemeral Applications.
	jobRunner := NewJobRunner(operationHandler, db.NewJobStore(database), repoStore, snapshots, gh)
	jobRunner.Start(context.Background())

	api := router.Group("/api/v1")
	{
		// Health check
		api.GET("/health", func(c *gin.Context) {
			c.JSON(200, gin.H{
				"status":  "ok",
				"version": "0.1.0",
			})
		})

		// Auth routes (public)
		authRoutes := api.Group("/auth")
		{
			authRoutes.GET("/login", authHandler.LoginWithGitHub)
			authRoutes.GET("/callback", authHandler.GitHubCallback)
			authRoutes.POST("/login-local", authHandler.LoginLocal)
		}

		// First-run setup and invitations (public; protected by the one-time
		// setup token / the invitation token)
		api.GET("/setup/status", onboardingHandler.SetupStatus)
		api.POST("/setup", onboardingHandler.Setup)
		api.GET("/invitations/:token", onboardingHandler.GetInvitation)
		api.POST("/invitations/:token/accept", onboardingHandler.AcceptInvitation)

		// GitHub webhooks (public; authenticated via HMAC signature instead
		// of a user session - see internal/api/webhook.go)
		api.POST("/webhooks/github", webhookHandler.HandleGitHubPush)

		// Protected routes. Permissions are who + role + where (see
		// internal/auth/access.go), so most routes need a role on the project or
		// the Application they are about:
		//   somewhere  on any part of the project; the handler only shows it
		//   whole      on the whole project
		//   signedIn   the handler decides (it checks one Application, or
		//              lists only what the caller sees)
		//   admin      global
		// routes_test.go fails for a route missing from its table.
		protected := api.Group("")
		protected.Use(AuthMiddleware(), AccessMiddleware(userStore))
		{
			signedIn := protected
			somewhere := func(min auth.Role) gin.HandlerFunc { return requireSomewhere("repo_id", min) }
			whole := func(min auth.Role) gin.HandlerFunc { return requireProject("repo_id", min) }
			admin := protected.Group("", RequireAdmin)

			// User routes
			signedIn.GET("/user", authHandler.GetCurrentUser)
			signedIn.POST("/auth/logout", authHandler.Logout)

			// Repository routes
			signedIn.GET("/repositories", repoHandler.ListConnectedRepositories)
			signedIn.GET("/repositories/:repo_id/branches", somewhere(auth.RoleReadOnly), repoHandler.GetRepositoryBranches)
			signedIn.GET("/repositories/:repo_id/map", somewhere(auth.RoleReadOnly), mapHandler.GetResourceMap)
			signedIn.GET("/repositories/:repo_id/protection", whole(auth.RoleReadOnly), repoHandler.GetProtection)
			signedIn.POST("/repositories/:repo_id/refresh", somewhere(auth.RoleMember), refreshHandler(repoStore, poller))
			admin.GET("/repositories/available", repoHandler.ListAvailableRepositories)
			admin.POST("/repositories/connect", repoHandler.ConnectRepository)
			admin.POST("/repositories/:repo_id/sync", repoHandler.SyncRepositoryData)

			// Projects: configuration repository + code repositories.
			signedIn.GET("/projects", projectHandler.List)
			signedIn.GET("/projects/:project_id", requireSomewhere("project_id", auth.RoleReadOnly), projectHandler.Get)
			admin.POST("/projects", projectHandler.Create)
			admin.PUT("/projects/:project_id", projectHandler.Update)
			admin.DELETE("/projects/:project_id", projectHandler.Delete)
			// Emergency: a Group runs with another cloud account than its manifest names.
			admin.PUT("/projects/:project_id/groups/:group/cloud-account", overrideHandler.Set)
			admin.DELETE("/projects/:project_id/groups/:group/cloud-account", overrideHandler.Clear)
			// Emergency: nothing is applied or destroyed in an Application or a group.
			signedIn.GET("/projects/:project_id/locks", requireSomewhere("project_id", auth.RoleReadOnly), lockHandler.List)
			admin.PUT("/projects/:project_id/locks/:scope/:name", lockHandler.Lock)
			admin.DELETE("/projects/:project_id/locks/:scope/:name", lockHandler.Unlock)

			// Jobs
			signedIn.GET("/repositories/:repo_id/jobs", somewhere(auth.RoleReadOnly), jobRunner.List)
			signedIn.POST("/repositories/:repo_id/jobs/:job/run", somewhere(auth.RoleApprover), jobRunner.RunNow)

			// Operations: each one checks the role on its Application
			signedIn.POST("/repositories/:repo_id/operations/plan", somewhere(auth.RoleMember), operationHandler.ExecutePlan)
			admin.POST("/repositories/:repo_id/operations/apply", operationHandler.ExecuteApply)
			admin.POST("/repositories/:repo_id/operations/destroy", operationHandler.ExecuteDestroy)
			signedIn.GET("/repositories/:repo_id/operations", somewhere(auth.RoleReadOnly), operationHandler.ListOperations)
			signedIn.GET("/operations/:operation_id", operationHandler.GetOperation)
			signedIn.POST("/operations/:operation_id/confirm", operationHandler.ConfirmPlan)
			signedIn.POST("/operations/:operation_id/discard", operationHandler.DiscardPlan)

			// Rollouts: the Applications of a commit, in dependsOn order
			signedIn.GET("/repositories/:repo_id/rollouts", somewhere(auth.RoleReadOnly), rolloutHandler.List)
			signedIn.POST("/rollouts/:rollout_id/items/:application/retry", rolloutHandler.Retry)
			admin.PUT("/rollouts/:rollout_id/order", rolloutHandler.Reorder)
			admin.POST("/rollouts/:rollout_id/items/:application/pause", rolloutHandler.Pause)
			admin.POST("/rollouts/:rollout_id/items/:application/resume", rolloutHandler.Resume)

			// People and their permissions
			admin.GET("/admin/users", adminHandler.ListUsers)
			admin.DELETE("/admin/users/:user_id", adminHandler.RemoveUser)
			admin.GET("/admin/permissions", adminHandler.ListPermissions)
			admin.PUT("/admin/permissions", adminHandler.SetPermission)
			admin.DELETE("/admin/permissions/:permission_id", adminHandler.DeletePermission)
			admin.POST("/admin/permissions/refresh", teamRefreshHandler(repoStore, projectSync, teamsNow))
			admin.GET("/admin/scopes", adminHandler.ListScopes)
			admin.GET("/admin/invitations", onboardingHandler.ListInvitations)
			admin.POST("/admin/invitations", onboardingHandler.CreateInvitation)
			admin.DELETE("/admin/invitations/:invitation_id", onboardingHandler.RevokeInvitation)

			// Integrations: GitHub App installations and cloud accounts
			admin.GET("/integrations/github", integrationsHandler.GetGitHub)
			admin.POST("/integrations/github/installations", integrationsHandler.AddInstallation)
			admin.DELETE("/integrations/github/installations/:installation_id", integrationsHandler.RemoveInstallation)
			signedIn.GET("/cloud-accounts", integrationsHandler.ListCloudAccounts)
			admin.POST("/cloud-accounts", integrationsHandler.CreateCloudAccount)
			admin.PUT("/cloud-accounts/:account_id", integrationsHandler.UpdateCloudAccount)
			admin.POST("/cloud-accounts/:account_id/verify", integrationsHandler.VerifyCloudAccount)
			admin.DELETE("/cloud-accounts/:account_id", integrationsHandler.DeleteCloudAccount)
			admin.PUT("/repositories/:repo_id/cloud-accounts", integrationsHandler.SetRepositoryCloudAccounts)
		}
	}
}

// refreshHandler checks a repository for new commits right away;
// ?force=true ("Plan again") plans the current commit again even if it was
// handled: like a merge, it applies apply: auto changes without a "yes", so
// it needs approver on the whole project. ?application= only deploys that one.
func refreshHandler(repoStore *db.RepositoryStore, poller *Poller) gin.HandlerFunc {
	return func(c *gin.Context) {
		repo, err := repoStore.GetRepositoryByID(c.Param("repo_id"))
		if err != nil {
			c.JSON(404, gin.H{"error": "repository not found"})
			return
		}
		if app := c.Query("application"); app != "" {
			if !canUse(c, auth.RoleMember, repo.ID, app, "Application not found") {
				return
			}
			res, err := poller.hooks.RefreshApp(context.WithoutCancel(c.Request.Context()), repo, app)
			if err != nil {
				c.JSON(502, gin.H{"error": "failed to refresh " + app + ": " + err.Error()})
				return
			}
			c.JSON(200, res)
			return
		}
		access, force := accessFrom(c), c.Query("force") == "true"
		if force && !access.CanProject(auth.RoleApprover, repo.ID) {
			c.JSON(403, gin.H{"error": "Plan again needs the approver role on the whole project"})
			return
		}
		res, err := poller.Refresh(c.Request.Context(), repo, force)
		if err != nil {
			c.JSON(502, gin.H{"error": "failed to check GitHub: " + err.Error()})
			return
		}
		if !access.CanProject(auth.RoleReadOnly, repo.ID) { // names every repository
			res.Message = "Already up to date"
			if res.Processing {
				res.Message = "New commits: planning what they affect"
			}
		}
		c.JSON(200, res)
	}
}

// mustRunner builds the runner TOWERCRANE_RUNNER selects (see iac/runner.go).
// A misconfigured runner stops the server: running the engines somewhere
// other than intended is not a fallback to take silently.
func mustRunner(database *sql.DB) iac.Runner {
	instance, err := instanceID(database)
	if err != nil {
		log.Fatalf("runner: %v", err)
	}
	r, err := iac.NewRunnerFromEnv(cloud.BaseEnv, instance)
	if err != nil {
		log.Fatalf("runner: %v", err)
	}
	if d, ok := r.(*iac.DockerRunner); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := d.Check(ctx, nil); err != nil {
			// Reported again on every operation until it is fixed.
			log.Printf("WARNING %v", err)
		} else {
			d.Cleanup(ctx)
		}
	}
	engines, err := iac.EnginesFromEnv()
	if err != nil {
		log.Fatalf("runner: %v", err)
	}
	log.Printf("runner: %s (engines: %s)", r.Name(), engines)
	return r
}

// instanceID identifies this TowerCrane: a random ID kept in its database,
// created on first start. Two TowerCranes on the same Docker host (staging
// and production) have different ones, so neither touches the other's
// sandboxes.
func instanceID(database *sql.DB) (string, error) {
	if _, err := database.Exec(`CREATE TABLE IF NOT EXISTS towercrane_instance (id TEXT PRIMARY KEY)`); err != nil {
		return "", err
	}
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	if _, err := database.Exec(`INSERT INTO towercrane_instance (id) SELECT $1 WHERE NOT EXISTS (SELECT 1 FROM towercrane_instance)`, hex.EncodeToString(buf)); err != nil {
		return "", err
	}
	var id string
	err := database.QueryRow(`SELECT id FROM towercrane_instance LIMIT 1`).Scan(&id)
	return id, err
}
