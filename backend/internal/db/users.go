package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/JESUSLUG/TowerCrane/backend/internal/secrets"
	"strings"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/auth"
	"github.com/google/uuid"
)

type UserStore struct {
	db *sql.DB
}

func NewUserStore(db *sql.DB) *UserStore {
	return &UserStore{db: db}
}

func (s *UserStore) CreateTables() error {
	createTable := `
	CREATE TABLE IF NOT EXISTS users (
		id UUID PRIMARY KEY,
		github_id INTEGER UNIQUE,
		github_login VARCHAR(255) UNIQUE,
		email VARCHAR(255) UNIQUE,
		name VARCHAR(255),
		avatar_url VARCHAR(512),
		password_hash VARCHAR(255),
		is_local_user BOOLEAN DEFAULT FALSE,
		github_access_token TEXT,
		local_role VARCHAR(20),
		github_teams TEXT,
		created_at TIMESTAMP NOT NULL,
		updated_at TIMESTAMP NOT NULL
	);
	`

	if _, err := s.db.Exec(createTable); err != nil {
		return err
	}

	// Additive migrations for databases created by older versions.
	for _, m := range []string{
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS github_access_token TEXT`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS local_role VARCHAR(20)`,
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS github_teams TEXT`,
		// Set when the user joined through an invitation: they may sign in
		// even if they aren't in a connected GitHub org.
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS invited BOOLEAN NOT NULL DEFAULT FALSE`,
		// Sessions (JWTs) issued before this moment are refused (sign-out).
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS sessions_revoked_at TIMESTAMP`,
		`ALTER TABLE users ALTER COLUMN github_id TYPE BIGINT`,
		// Set when an admin removed the person: they can't sign in, but the
		// row stays (the history says who did what).
		`ALTER TABLE users ADD COLUMN IF NOT EXISTS removed_at TIMESTAMP`,
	} {
		if _, err := s.db.Exec(m); err != nil {
			return err
		}
	}

	if err := s.createPermissions(); err != nil {
		return err
	}

	// Create indexes
	indexCommands := []string{
		`CREATE INDEX IF NOT EXISTS idx_github_id ON users(github_id)`,
		`CREATE INDEX IF NOT EXISTS idx_github_login ON users(github_login)`,
		`CREATE INDEX IF NOT EXISTS idx_email ON users(email)`,
	}

	for _, cmd := range indexCommands {
		if _, err := s.db.Exec(cmd); err != nil {
			// Ignore errors for indexes that already exist
		}
	}

	return nil
}

func (s *UserStore) GetOrCreateUser(user *auth.User) (*auth.User, error) {
	// Try to get existing user
	if user.GitHubID.Valid {
		existingUser, err := s.GetUserByGitHubID(user.GitHubID.Int64)
		if err == nil {
			return existingUser, nil
		}
	}

	// Create new user. Emails are unique: a hidden one, or one that another
	// account has, is not stored.
	user.ID = uuid.New().String()
	user.CreatedAt = time.Now()
	user.UpdatedAt = time.Now()

	query := `
	INSERT INTO users (id, github_id, github_login, email, name, avatar_url, created_at, updated_at)
	VALUES ($1, $2, $3, (SELECT $4 WHERE $4 <> '' AND NOT EXISTS (SELECT 1 FROM users WHERE lower(email) = lower($4))), $5, $6, $7, $8)
	ON CONFLICT (github_id) DO UPDATE
	SET name = $5, avatar_url = $6, updated_at = $8
	RETURNING id, github_id, github_login, COALESCE(email, ''), name, avatar_url, created_at, updated_at
	`

	var githubID *int64
	if user.GitHubID.Valid {
		githubID = &user.GitHubID.Int64
	}

	var githubLogin *string
	if user.GitHubLogin.Valid {
		githubLogin = &user.GitHubLogin.String
	}

	row := s.db.QueryRow(query, user.ID, githubID, githubLogin, user.Email, user.Name, user.AvatarURL, user.CreatedAt, user.UpdatedAt)
	return s.scanUser(row)
}

func (s *UserStore) GetUserByGitHubID(githubID int64) (*auth.User, error) {
	query := `SELECT id, github_id, github_login, COALESCE(email, ''), name, avatar_url, created_at, updated_at FROM users WHERE github_id = $1`
	row := s.db.QueryRow(query, githubID)
	return s.scanUser(row)
}

func (s *UserStore) GetUserByGitHubLogin(login string) (*auth.User, error) {
	query := `SELECT id, github_id, github_login, COALESCE(email, ''), name, avatar_url, created_at, updated_at FROM users WHERE github_login = $1`
	row := s.db.QueryRow(query, login)
	return s.scanUser(row)
}

func (s *UserStore) GetUserByID(id string) (*auth.User, error) {
	query := `SELECT id, github_id, github_login, COALESCE(email, ''), name, avatar_url, created_at, updated_at FROM users WHERE id = $1`
	row := s.db.QueryRow(query, id)
	return s.scanUser(row)
}

func (s *UserStore) scanUser(row *sql.Row) (*auth.User, error) {
	user := &auth.User{}
	err := row.Scan(&user.ID, &user.GitHubID, &user.GitHubLogin, &user.Email, &user.Name, &user.AvatarURL, &user.CreatedAt, &user.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return user, nil
}

func (s *UserStore) CreateLocalUser(email, passwordHash, name string) (*auth.User, error) {
	user := &auth.User{
		ID:        uuid.New().String(),
		Email:     email,
		Name:      name,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	query := `
	INSERT INTO users (id, email, name, password_hash, is_local_user, created_at, updated_at)
	VALUES ($1, $2, $3, $4, TRUE, $5, $6)
	RETURNING id, github_id, github_login, email, name, avatar_url, created_at, updated_at
	`

	row := s.db.QueryRow(query, user.ID, email, name, passwordHash, user.CreatedAt, user.UpdatedAt)
	return s.scanUser(row)
}

func (s *UserStore) GetUserByEmail(email string) (*auth.User, error) {
	query := `SELECT id, github_id, github_login, COALESCE(email, ''), name, avatar_url, created_at, updated_at FROM users WHERE lower(email) = lower($1)`
	row := s.db.QueryRow(query, email)
	return s.scanUser(row)
}

func (s *UserStore) GetUserPasswordHash(userID string) (string, error) {
	query := `SELECT password_hash FROM users WHERE id = $1`
	var hash string
	err := s.db.QueryRow(query, userID).Scan(&hash)
	if err != nil {
		return "", err
	}
	return hash, nil
}

// encryptedTokenPrefix marks a GitHub token encrypted at rest (older
// versions stored them in plaintext).
const encryptedTokenPrefix = "enc:v1:"

// SetGitHubToken persists the user's GitHub OAuth access token, encrypted
// (secrets.Encrypt, TOWERCRANE_ENCRYPTION_KEY), so later requests can call
// the GitHub API without the browser resending it.
func (s *UserStore) SetGitHubToken(userID, token string) error {
	stored := ""
	if token != "" {
		enc, err := secrets.Encrypt(token)
		if err != nil {
			return fmt.Errorf("failed to encrypt the GitHub token: %w", err)
		}
		stored = encryptedTokenPrefix + enc
	}
	_, err := s.db.Exec(`UPDATE users SET github_access_token = NULLIF($1, ''), updated_at = $2 WHERE id = $3`,
		stored, time.Now(), userID)
	return err
}

func (s *UserStore) GetGitHubToken(userID string) (string, error) {
	var token sql.NullString
	if err := s.db.QueryRow(`SELECT github_access_token FROM users WHERE id = $1`, userID).Scan(&token); err != nil {
		return "", err
	}
	if !strings.HasPrefix(token.String, encryptedTokenPrefix) {
		return token.String, nil // legacy plaintext (EncryptGitHubTokens migrates it)
	}
	return secrets.Decrypt(strings.TrimPrefix(token.String, encryptedTokenPrefix))
}

// EncryptGitHubTokens encrypts tokens stored in plaintext by older versions.
func (s *UserStore) EncryptGitHubTokens() (int, error) {
	rows, err := s.db.Query(`SELECT id, github_access_token FROM users
		WHERE github_access_token IS NOT NULL AND github_access_token <> '' AND github_access_token NOT LIKE 'enc:v1:%'`)
	if err != nil {
		return 0, err
	}
	type plain struct{ id, token string }
	var todo []plain
	for rows.Next() {
		var p plain
		if err := rows.Scan(&p.id, &p.token); err != nil {
			rows.Close()
			return 0, err
		}
		todo = append(todo, p)
	}
	rows.Close()
	for _, p := range todo {
		if err := s.SetGitHubToken(p.id, p.token); err != nil {
			return 0, err
		}
	}
	return len(todo), nil
}

// SetGitHubTeams stores the GitHub teams ("org/slug") the user belongs to.
func (s *UserStore) SetGitHubTeams(userID string, teams []string) error {
	if teams == nil {
		teams = []string{}
	}
	data, _ := json.Marshal(teams)
	_, err := s.db.Exec(`UPDATE users SET github_teams = $1, updated_at = $2 WHERE id = $3`, string(data), time.Now(), userID)
	return err
}

// DB exposes the connection so callers can run multi-store transactions.
func (s *UserStore) DB() *sql.DB { return s.db }

// HasUsers reports whether any account exists (false = first run).
func (s *UserStore) HasUsers() (bool, error) {
	var exists bool
	err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM users)`).Scan(&exists)
	return exists, err
}

// CreateInitialAdmin creates the first account, as a local admin. It fails
// with ErrAlreadySetUp if any account already exists; the table lock makes
// two concurrent setup requests impossible to both succeed.
func (s *UserStore) CreateInitialAdmin(email, passwordHash, name string) (*auth.User, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`LOCK TABLE users IN EXCLUSIVE MODE`); err != nil {
		return nil, err
	}
	var exists bool
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM users)`).Scan(&exists); err != nil {
		return nil, err
	}
	if exists {
		return nil, ErrAlreadySetUp
	}

	user, err := insertLocalUser(tx, email, passwordHash, name, false)
	if err != nil {
		return nil, err
	}
	if err := grantUser(tx, user.ID, auth.Grant{Role: auth.RoleAdmin}, user.ID); err != nil {
		return nil, err
	}
	return user, tx.Commit()
}

// ErrAlreadySetUp is returned by CreateInitialAdmin after the first run.
var ErrAlreadySetUp = errors.New("towercrane is already set up")

// CreateInvitedLocalUser creates a local account inside tx (used together
// with consuming the invitation, so both happen or neither does). A local
// account that was removed comes back with the new password.
func (s *UserStore) CreateInvitedLocalUser(tx *sql.Tx, email, passwordHash, name string, grants []auth.Grant, invitedBy string) (*auth.User, error) {
	u := &auth.User{}
	err := tx.QueryRow(`UPDATE users SET password_hash = $2, name = COALESCE(NULLIF($3, ''), name), updated_at = $4
		WHERE lower(email) = lower($1) AND is_local_user AND removed_at IS NOT NULL
		RETURNING id, github_id, github_login, email, name, avatar_url, created_at, updated_at`, email, passwordHash, name, time.Now()).
		Scan(&u.ID, &u.GitHubID, &u.GitHubLogin, &u.Email, &u.Name, &u.AvatarURL, &u.CreatedAt, &u.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		u, err = insertLocalUser(tx, email, passwordHash, name, true)
	}
	if err != nil {
		return nil, err
	}
	return u, s.MarkInvited(tx, u.ID, grants, invitedBy)
}

func insertLocalUser(tx *sql.Tx, email, passwordHash, name string, invited bool) (*auth.User, error) {
	u := &auth.User{}
	err := tx.QueryRow(`
	INSERT INTO users (id, email, name, password_hash, is_local_user, invited, created_at, updated_at)
	VALUES ($1, lower($2), $3, $4, TRUE, $5, $6, $6)
	RETURNING id, github_id, github_login, email, name, avatar_url, created_at, updated_at`,
		uuid.New().String(), email, name, passwordHash, invited, time.Now()).
		Scan(&u.ID, &u.GitHubID, &u.GitHubLogin, &u.Email, &u.Name, &u.AvatarURL, &u.CreatedAt, &u.UpdatedAt)
	return u, err
}

// MarkInvited records, inside tx, that a user joined through an invitation
// (again, if they had been removed) and gives them its permissions, never
// lowering one they already have.
func (s *UserStore) MarkInvited(tx *sql.Tx, userID string, grants []auth.Grant, invitedBy string) error {
	if _, err := tx.Exec(`UPDATE users SET invited = TRUE, removed_at = NULL, updated_at = $1 WHERE id = $2`, time.Now(), userID); err != nil {
		return err
	}
	for _, g := range grants {
		if err := grantUser(tx, userID, g, invitedBy); err != nil {
			return err
		}
	}
	return nil
}

// IsInvited reports whether the user joined through an invitation.
func (s *UserStore) IsInvited(userID string) (bool, error) {
	var invited bool
	err := s.db.QueryRow(`SELECT invited FROM users WHERE id = $1`, userID).Scan(&invited)
	return invited, err
}

// IsLocalUser reports whether the account signs in with email/password.
func (s *UserStore) IsLocalUser(userID string) (bool, error) {
	var local sql.NullBool
	err := s.db.QueryRow(`SELECT is_local_user FROM users WHERE id = $1`, userID).Scan(&local)
	return local.Bool, err
}

// SessionsRevokedAt is when the user last signed out (zero if never): JWTs
// issued before it are no longer accepted.
func (s *UserStore) SessionsRevokedAt(userID string) (time.Time, error) {
	var t sql.NullTime
	if err := s.db.QueryRow(`SELECT sessions_revoked_at FROM users WHERE id = $1`, userID).Scan(&t); err != nil {
		return time.Time{}, err
	}
	return t.Time, nil
}

// RevokeSessions signs the user out everywhere: every JWT issued until now
// stops working. Stored with second precision, like a JWT's iat.
func (s *UserStore) RevokeSessions(userID string) error {
	_, err := s.db.Exec(`UPDATE users SET sessions_revoked_at = $2 WHERE id = $1`, userID, time.Now().UTC().Truncate(time.Second))
	return err
}
