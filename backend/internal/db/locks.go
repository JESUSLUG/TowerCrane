package db

import (
	"database/sql"
	"strings"
	"time"
)

// What a lock holds.
const (
	LockApplication = "application" // Name is the instance ("app@group")
	LockGroup       = "group"       // every Application of the group
)

// Lock is an admin's emergency stop: nothing is applied or destroyed in an
// Application, or in a whole group, until an admin unlocks it. Only
// emergency operations go through.
type Lock struct {
	RepositoryID string    `json:"-"`
	Scope        string    `json:"scope"`
	Name         string    `json:"name"`
	Reason       string    `json:"reason"`
	CreatedBy    string    `json:"created_by"`
	CreatedAt    time.Time `json:"created_at"`
}

// Holds reports whether the lock covers an Application instance.
func (l *Lock) Holds(instance string) bool {
	if l.Scope == LockGroup {
		_, group, ok := strings.Cut(instance, "@")
		return ok && group == l.Name
	}
	return l.Name == instance
}

type LockStore struct{ db *sql.DB }

func NewLockStore(db *sql.DB) *LockStore { return &LockStore{db: db} }

func (s *LockStore) CreateTables() error {
	_, err := s.db.Exec(`
	CREATE TABLE IF NOT EXISTS locks (
		repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
		scope VARCHAR(20) NOT NULL,
		name VARCHAR(255) NOT NULL,
		reason TEXT NOT NULL,
		created_by VARCHAR(255) NOT NULL,
		created_at TIMESTAMP NOT NULL,
		PRIMARY KEY (repository_id, scope, name)
	);`)
	return err
}

// List returns a project's locks, groups first.
func (s *LockStore) List(repoID string) ([]*Lock, error) {
	rows, err := s.db.Query(`SELECT repository_id, scope, name, reason, created_by, created_at FROM locks
		WHERE repository_id = $1 ORDER BY scope DESC, name`, repoID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Lock{}
	for rows.Next() {
		l := &Lock{}
		if err := rows.Scan(&l.RepositoryID, &l.Scope, &l.Name, &l.Reason, &l.CreatedBy, &l.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// Add creates a lock. false: it was already locked, and that lock stays as
// it was (who, when and why).
func (s *LockStore) Add(l *Lock) (bool, error) {
	l.CreatedAt = time.Now().UTC()
	res, err := s.db.Exec(`INSERT INTO locks (repository_id, scope, name, reason, created_by, created_at)
		VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT DO NOTHING`, l.RepositoryID, l.Scope, l.Name, l.Reason, l.CreatedBy, l.CreatedAt)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *LockStore) Delete(repoID, scope, name string) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM locks WHERE repository_id = $1 AND scope = $2 AND name = $3`, repoID, scope, name)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}
