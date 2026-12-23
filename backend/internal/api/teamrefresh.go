package api

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"sync"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/models"
	"github.com/gin-gonic/gin"
)

// refreshAtOnce: how many repositories or people are read from GitHub at the
// same time.
const refreshAtOnce = 8

// teamRefreshHandler ("Refresh" on the Team page) reads now what gives GitHub
// teams their permissions: every project.yaml and who is in each team. It
// plans nothing: new commits are still rolled out by the poller, a webhook or
// the project's own Refresh.
func teamRefreshHandler(repos *db.RepositoryStore, projects *ProjectSync, members *TeamSync) gin.HandlerFunc {
	var one sync.Mutex
	return func(c *gin.Context) {
		one.Lock()
		defer one.Unlock()
		// Not the request's context: teams that can't be read are cleared, so
		// closing the page halfway would take permissions away.
		ctx := context.Background()

		list, err := repos.ListRepositories()
		if err != nil {
			log.Printf("teams: %v", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list the repositories"})
			return
		}
		problems := make([]string, len(list))
		inParallel(list, func(i int, repo *models.Repository) {
			if err := projects.Refresh(ctx, repo); err != nil {
				problems[i] = fmt.Sprintf("%s: %v", repo.FullName, err)
			}
		})
		unread, err := members.syncAll(ctx)
		switch {
		case err != nil:
			problems = append(problems, "couldn't read the members of the teams")
		case unread == 1:
			problems = append(problems, "couldn't read the GitHub teams of 1 person: if it goes on, they have to sign in again")
		case unread > 1:
			problems = append(problems, fmt.Sprintf("couldn't read the GitHub teams of %d people: if it goes on, they have to sign in again", unread))
		}

		out := []string{}
		for _, p := range problems {
			if p != "" {
				out = append(out, p)
			}
		}
		c.JSON(http.StatusOK, gin.H{"problems": out})
	}
}

// inParallel runs do for every item, refreshAtOnce at a time.
func inParallel[T any](items []T, do func(i int, item T)) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, refreshAtOnce)
	for i, item := range items {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			do(i, item)
		}()
	}
	wg.Wait()
}
