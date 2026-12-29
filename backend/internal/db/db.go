package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"

	_ "github.com/lib/pq"
)

func Connect() (*sql.DB, error) {
	connStr := fmt.Sprintf(
		"host=%s port=%s user=%s password=%s dbname=%s sslmode=%s",
		os.Getenv("DB_HOST"),
		os.Getenv("DB_PORT"),
		os.Getenv("DB_USER"),
		quoteConn(os.Getenv("DB_PASSWORD")),
		os.Getenv("DB_NAME"),
		sslMode(),
	)

	db, err := sql.Open("postgres", connStr)
	if err != nil {
		return nil, err
	}

	if err := db.Ping(); err != nil {
		return nil, err
	}

	return db, nil
}

// quoteConn quotes a connection string value: a password may have spaces,
// quotes or backslashes.
func quoteConn(v string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(v) + "'"
}

// sslMode is DB_SSLMODE (disable, require, verify-ca, verify-full); disable
// by default for a local database. Use verify-full for a remote one.
func sslMode() string {
	if m := os.Getenv("DB_SSLMODE"); m != "" {
		return m
	}
	return "disable"
}

// schemaLockKey identifies TowerCrane's schema lock (any constant shared by
// every TowerCrane process using the database).
const schemaLockKey = 0x746f776572 // "tower"

// LockSchema takes a database-wide advisory lock for creating and migrating
// tables. Concurrent CREATE TABLE IF NOT EXISTS of the same table fail in
// Postgres (duplicate pg_type), e.g. two TowerCrane replicas starting at once
// or test packages sharing a database. The lock lives in its own connection
// until unlock is called.
func LockSchema(database *sql.DB) (unlock func(), err error) {
	ctx := context.Background()
	conn, err := database.Conn(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, schemaLockKey); err != nil {
		conn.Close()
		return nil, fmt.Errorf("failed to lock the schema: %w", err)
	}
	return func() {
		conn.ExecContext(ctx, `SELECT pg_advisory_unlock($1)`, schemaLockKey)
		conn.Close()
	}, nil
}
