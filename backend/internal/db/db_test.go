package db

import (
	"os"
	"testing"

	"github.com/google/uuid"
)

// Needs a Postgres: TOWERCRANE_TEST_DB=1 with DB_* pointing at a test database.
func TestConnectWithAnyPassword(t *testing.T) {
	if os.Getenv("TOWERCRANE_TEST_DB") == "" {
		t.Skip("set TOWERCRANE_TEST_DB=1 and DB_* to run against a test database")
	}
	admin, err := Connect()
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	role, password := "tc_test_"+uuid.NewString()[:8], `a b'c\d=e`
	if _, err := admin.Exec(`CREATE ROLE ` + role + ` LOGIN PASSWORD 'a b''c\d=e'`); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(`DROP ROLE ` + role)
	t.Setenv("DB_USER", role)
	t.Setenv("DB_PASSWORD", password)
	conn, err := Connect()
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	t.Setenv("DB_PASSWORD", "wrong")
	if conn, err := Connect(); err == nil {
		conn.Close()
		t.Error("a wrong password connected: this test proves nothing")
	}
}
