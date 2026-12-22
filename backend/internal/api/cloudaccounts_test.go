package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/JESUSLUG/TowerCrane/backend/internal/db"
	"github.com/JESUSLUG/TowerCrane/backend/internal/secrets"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// Needs a Postgres: TOWERCRANE_TEST_DB=1 with DB_* pointing at a test database.
func TestUpdateCloudAccount(t *testing.T) {
	if os.Getenv("TOWERCRANE_TEST_DB") == "" {
		t.Skip("set TOWERCRANE_TEST_DB=1 and DB_* to run against a test database")
	}
	t.Setenv("TOWERCRANE_ENCRYPTION_KEY", "MDEyMzQ1Njc4OTAxMjM0NTY3ODkwMTIzNDU2Nzg5MDE=")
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
	store := db.NewIntegrationStore(database)
	for _, s := range []interface{ CreateTables() error }{db.NewUserStore(database), db.NewRepositoryStore(database), store} {
		if err := s.CreateTables(); err != nil {
			t.Fatal(err)
		}
	}
	user := uuid.NewString()
	if _, err := database.Exec(`INSERT INTO users (id, email, name, created_at, updated_at) VALUES ($1, $2, 'acct-test', $3, $3)`,
		user, user+"@test.invalid", time.Now()); err != nil {
		t.Fatal(err)
	}
	defer database.Exec(`DELETE FROM users WHERE id = $1`, user)
	defer database.Exec(`DELETE FROM cloud_accounts WHERE created_by = $1`, user)

	sts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/xml")
		fmt.Fprint(w, `<GetCallerIdentityResponse><GetCallerIdentityResult><Arn>arn:aws:iam::000000000000:root</Arn><Account>000000000000</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`)
	}))
	defer sts.Close()

	gin.SetMode(gin.TestMode)
	h := &IntegrationsHandler{integrations: store}
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("user_id", user) })
	router.POST("/a", h.CreateCloudAccount)
	router.PUT("/a/:account_id", h.UpdateCloudAccount)
	call := func(method, path string, body map[string]string) (int, db.CloudAccount, string) {
		t.Helper()
		b, _ := json.Marshal(body)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(string(b))))
		var a db.CloudAccount
		json.Unmarshal(w.Body.Bytes(), &a)
		return w.Code, a, w.Body.String()
	}
	name := "zz-" + uuid.NewString()[:8]
	body := func(change map[string]string) map[string]string {
		b := map[string]string{"name": name, "aws_account_id": "000000000000", "region": "us-east-1", "endpoint_url": "http://127.0.0.1:1"}
		for k, v := range change {
			b[k] = v
		}
		return b
	}

	if code, _, res := call("POST", "/a", body(nil)); code != http.StatusBadRequest {
		t.Fatalf("a new account needs its keys: %d %s", code, res)
	}
	code, created, res := call("POST", "/a", body(map[string]string{"access_key_id": "AKIAOLD", "secret_access_key": "old-secret"}))
	if code != http.StatusCreated || created.VerifyError == "" {
		t.Fatalf("saved, not verified: %d %s", code, res)
	}

	// Only the endpoint changes: same account and keys, verified again.
	code, updated, res := call("PUT", "/a/"+created.ID, body(map[string]string{"endpoint_url": sts.URL}))
	if code != http.StatusOK || updated.ID != created.ID || updated.VerifiedAt == nil || updated.VerifyError != "" {
		t.Fatalf("endpoint fixed: %d %s", code, res)
	}
	if strings.Contains(res, "old-secret") {
		t.Fatalf("the secret must never be returned: %s", res)
	}
	keys := func() string {
		a, err := store.GetCloudAccount(created.ID)
		if err != nil {
			t.Fatal(err)
		}
		secret, err := secrets.Decrypt(a.SecretEnc)
		if err != nil {
			t.Fatal(err)
		}
		return a.AccessKeyID + "/" + secret
	}
	if got := keys(); got != "AKIAOLD/old-secret" {
		t.Fatalf("keys left out must stay: %s", got)
	}

	if code, _, res := call("PUT", "/a/"+created.ID, body(map[string]string{"access_key_id": "AKIANEW"})); code != http.StatusBadRequest || keys() != "AKIAOLD/old-secret" {
		t.Fatalf("one key alone must be refused: %d %s", code, res)
	}
	if code, _, res := call("PUT", "/a/"+created.ID, body(map[string]string{"access_key_id": "AKIANEW", "secret_access_key": "new"})); code != http.StatusOK || keys() != "AKIANEW/new" {
		t.Fatalf("new keys: %d %s", code, res)
	}
	if code, _, _ := call("PUT", "/a/"+uuid.NewString(), body(nil)); code != http.StatusNotFound {
		t.Fatalf("unknown account: %d", code)
	}
}
