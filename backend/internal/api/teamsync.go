package api

import (
	"context"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/auth"
	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
)

// teamSyncInterval: someone taken out of a GitHub team loses what it gave
// them within this time, without signing in again.
const teamSyncInterval = 15 * time.Minute

// TeamSync reads everyone's GitHub teams from time to time.
type TeamSync struct {
	users *db.UserStore
	// teams lists a user's teams with their own token.
	teams func(ctx context.Context, token string) ([]string, error)
	wait  time.Duration // before the second try
}

func NewTeamSync(users *db.UserStore) *TeamSync {
	return &TeamSync{users: users, teams: auth.UserTeams, wait: 5 * time.Second}
}

func (t *TeamSync) Run(ctx context.Context) {
	tick := time.NewTicker(teamSyncInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			t.syncAll(ctx)
		}
	}
}

// syncAll returns the GitHub logins of the people whose teams could not be
// read.
func (t *TeamSync) syncAll(ctx context.Context) (unread []string, err error) {
	people, err := t.users.GitHubUsers()
	if err != nil {
		log.Printf("teams: %v", err)
		return nil, err
	}
	var mu sync.Mutex
	inParallel(people, func(_ int, p db.GitHubUser) {
		if ctx.Err() != nil {
			return
		}
		token, err := t.users.GetGitHubToken(p.ID)
		if err != nil {
			log.Printf("teams: %s: %v", p.Login, err)
		}
		if !t.sync(ctx, p.ID, token) {
			mu.Lock()
			unread = append(unread, p.Login)
			mu.Unlock()
		}
	})
	slices.Sort(unread)
	return unread, nil
}

// sync stores the teams a user belongs to. It fails closed: when they can't
// be read (after a second try) the stored ones are cleared rather than left
// stale, until they can be read again. It returns false then.
func (t *TeamSync) sync(ctx context.Context, userID, token string) bool {
	ok := true
	var teams []string
	if token != "" {
		var err error
		for try := 0; try < 2; try++ {
			if try > 0 {
				time.Sleep(t.wait)
			}
			one, cancel := context.WithTimeout(ctx, 20*time.Second)
			teams, err = t.teams(one, token)
			cancel()
			if err == nil {
				break
			}
		}
		if err != nil {
			log.Printf("teams: could not read the GitHub teams of %s, their permissions don't count until they can be read: %v", userID, err)
			teams, ok = nil, false
		}
	}
	if err := t.users.SetGitHubTeams(userID, teams); err != nil {
		log.Printf("teams: failed to store the teams of %s: %v", userID, err)
		ok = false
	}
	return ok
}
