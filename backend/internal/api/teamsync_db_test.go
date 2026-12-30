package api

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/google/uuid"
)

// Whose teams can't be read is named, and nobody else.
// Needs a Postgres: TOWERCRANE_TEST_DB=1.
func TestSyncAllNamesTheUnread(t *testing.T) {
	if os.Getenv("TOWERCRANE_TEST_DB") == "" {
		t.Skip("set TOWERCRANE_TEST_DB=1 and DB_* to run against a test database")
	}
	database, err := db.Connect()
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	unlock, err := db.LockSchema(database)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	users := db.NewUserStore(database)
	if err := users.CreateTables(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JWT_SECRET", "a-secret-only-for-this-test-0123456789abcdef")
	person := func(token string) string {
		t.Helper()
		id := uuid.NewString()
		login := "zz-" + id[:8]
		if _, err := database.Exec(`INSERT INTO users (id, email, github_id, github_login, github_access_token, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $6)`,
			id, id+"@test.invalid", time.Now().UnixNano(), login, token, time.Now()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if again, err := db.Connect(); err == nil {
				again.Exec(`DELETE FROM users WHERE id = $1`, id)
				again.Close()
			}
		})
		return login
	}
	good, expired := person("good-"+uuid.NewString()), "expired-"+uuid.NewString()
	bad := person(expired)

	members := &TeamSync{users: users, teams: func(_ context.Context, token string) ([]string, error) {
		if token == expired {
			return nil, errors.New("401 Bad credentials")
		}
		return []string{"acme/devs"}, nil
	}}
	unread, err := members.syncAll(context.Background())
	if err != nil || !slices.Contains(unread, bad) || slices.Contains(unread, good) {
		t.Fatalf("unread %q %v, want %s and not %s", unread, err, bad, good)
	}
}
