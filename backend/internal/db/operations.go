package db

import (
	"database/sql"
	"time"

	"github.com/google/uuid"
)

type Operation struct {
	ID           string `json:"id"`
	RepositoryID string `json:"repository_id"`
	UserID       string `json:"user_id"`
	Type         string `json:"type"`                 // plan, apply, destroy
	Status       string `json:"status"`               // pending, running, success, failed
	Environment  string `json:"environment"`          // dev, prod, etc
	Application  string `json:"application"`          // Application name (manifest metadata.name)
	WorkingDir   string `json:"working_dir"`          // path in repo
	CommitSHA    string `json:"commit_sha,omitempty"` // repo commit this operation ran against
	// SourceCommitSHA is the commit of the Application's code: the same as
	// CommitSHA, or the head of its spec.source.repo when the code lives in
	// another repository.
	SourceCommitSHA string `json:"source_commit_sha,omitempty"`
	// SourceRepo ("owner/name") is the repository of SourceCommitSHA, empty
	// in operations older than this field; ConfigRepo is CommitSHA's.
	SourceRepo string `json:"source_repo,omitempty"`
	ConfigRepo string `json:"config_repo,omitempty"`
	Plan       string `json:"plan,omitempty"`  // tofu plan output
	Log        string `json:"log"`             // operation log
	Error      string `json:"error,omitempty"` // error message if failed

	// Emergency marks an admin "break glass" operation that skipped the
	// TowerCrane policy.
	Emergency bool `json:"emergency"`
	// Plans only: whether the plan has changes, whether it is waiting for an
	// approver's "yes", and what the policy decided about applying it.
	HasChanges           bool   `json:"has_changes"`
	AwaitingConfirmation bool   `json:"awaiting_confirmation"`
	PolicyNote           string `json:"policy_note,omitempty"`
	PlanFile             string `json:"-"`
	// PlanSHA256 is the saved plan file's hash when it was made: the file
	// sits where other runs could reach it, so it is checked before applying.
	PlanSHA256 string `json:"-"`
	// Applies created from a confirmed plan point back to it.
	SourcePlanID string `json:"source_plan_id,omitempty"`
	// StateLocation is where the operation's state was, read after init
	// ("s3 bucket=... key=..."; "local" or "code:<backend>" in older
	// versions), so TowerCrane notices when an Application's state moves or
	// two of them share one.
	StateLocation string `json:"state_location,omitempty"`
	// Prune marks the plan (and its destroy) of an Application whose code
	// was deleted: it runs with the current manifest and the code of its
	// last apply, and plans to destroy everything.
	Prune bool `json:"prune"`

	CreatedAt   time.Time  `json:"created_at"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
}

type OperationStore struct {
	db *sql.DB
}

func NewOperationStore(db *sql.DB) *OperationStore {
	return &OperationStore{db: db}
}

func (os *OperationStore) CreateTables() error {
	query := `
	CREATE TABLE IF NOT EXISTS operations (
		id UUID PRIMARY KEY,
		repository_id UUID NOT NULL,
		user_id UUID NOT NULL,
		type VARCHAR(50) NOT NULL,
		status VARCHAR(50) NOT NULL DEFAULT 'pending',
		environment VARCHAR(50) NOT NULL,
		working_dir VARCHAR(255),
		commit_sha VARCHAR(40),
		plan TEXT,
		log TEXT,
		error TEXT,
		created_at TIMESTAMP DEFAULT NOW(),
		started_at TIMESTAMP,
		completed_at TIMESTAMP,
		FOREIGN KEY (repository_id) REFERENCES repositories(id),
		FOREIGN KEY (user_id) REFERENCES users(id)
	);

	CREATE INDEX IF NOT EXISTS idx_operations_repository_id ON operations(repository_id);
	CREATE INDEX IF NOT EXISTS idx_operations_user_id ON operations(user_id);
	CREATE INDEX IF NOT EXISTS idx_operations_status ON operations(status);
	CREATE INDEX IF NOT EXISTS idx_operations_created_at ON operations(created_at);
	`
	if _, err := os.db.Exec(query); err != nil {
		return err
	}

	// Additive migrations for databases created by older versions.
	for _, m := range []string{
		`ALTER TABLE operations ADD COLUMN IF NOT EXISTS commit_sha VARCHAR(40)`,
		`ALTER TABLE operations ADD COLUMN IF NOT EXISTS emergency BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE operations ADD COLUMN IF NOT EXISTS has_changes BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE operations ADD COLUMN IF NOT EXISTS awaiting_confirmation BOOLEAN NOT NULL DEFAULT FALSE`,
		`ALTER TABLE operations ADD COLUMN IF NOT EXISTS policy_note TEXT`,
		`ALTER TABLE operations ADD COLUMN IF NOT EXISTS plan_file TEXT`,
		`ALTER TABLE operations ADD COLUMN IF NOT EXISTS plan_sha256 VARCHAR(64)`,
		`ALTER TABLE operations ADD COLUMN IF NOT EXISTS source_plan_id UUID`,
		`ALTER TABLE operations ADD COLUMN IF NOT EXISTS application VARCHAR(63)`,
		// Instance names (app@group) can be longer than 63 characters.
		`ALTER TABLE operations ALTER COLUMN application TYPE VARCHAR(255)`,
		`ALTER TABLE operations ADD COLUMN IF NOT EXISTS source_commit_sha VARCHAR(40)`,
		`ALTER TABLE operations ADD COLUMN IF NOT EXISTS source_repo VARCHAR(255)`,
		`ALTER TABLE operations ADD COLUMN IF NOT EXISTS state_location TEXT`,
		`CREATE INDEX IF NOT EXISTS idx_operations_application ON operations(repository_id, application)`,
		`ALTER TABLE operations ADD COLUMN IF NOT EXISTS prune BOOLEAN NOT NULL DEFAULT FALSE`,
	} {
		if _, err := os.db.Exec(m); err != nil {
			return err
		}
	}
	return nil
}

const operationColumns = `id, repository_id, user_id, type, status, environment, COALESCE(application, ''), COALESCE(working_dir, ''),
	COALESCE(commit_sha, ''), COALESCE(plan, ''), COALESCE(log, ''), COALESCE(error, ''),
	emergency, has_changes, awaiting_confirmation, COALESCE(policy_note, ''), COALESCE(plan_file, ''),
	COALESCE(source_plan_id::text, ''), created_at, started_at, completed_at,
	COALESCE(source_commit_sha, COALESCE(commit_sha, '')), COALESCE(plan_sha256, ''), COALESCE(state_location, ''), prune,
	COALESCE(source_repo, ''), COALESCE((SELECT full_name FROM repositories WHERE id = repository_id), '')`

func scanOperation(row interface{ Scan(...any) error }) (*Operation, error) {
	op := &Operation{}
	err := row.Scan(&op.ID, &op.RepositoryID, &op.UserID, &op.Type, &op.Status, &op.Environment, &op.Application, &op.WorkingDir,
		&op.CommitSHA, &op.Plan, &op.Log, &op.Error,
		&op.Emergency, &op.HasChanges, &op.AwaitingConfirmation, &op.PolicyNote, &op.PlanFile,
		&op.SourcePlanID, &op.CreatedAt, &op.StartedAt, &op.CompletedAt, &op.SourceCommitSHA, &op.PlanSHA256, &op.StateLocation, &op.Prune,
		&op.SourceRepo, &op.ConfigRepo)
	if err != nil {
		return nil, err
	}
	return op, nil
}

// FailInterrupted marks operations that were still pending or running when
// TowerCrane stopped: their tofu process is gone, so they can never finish.
func (os *OperationStore) FailInterrupted() (int64, error) {
	res, err := os.db.Exec(`UPDATE operations SET status = 'failed', awaiting_confirmation = FALSE,
		error = 'Interrupted: TowerCrane restarted while this operation was running', completed_at = $1
		WHERE status IN ('pending', 'running')`, time.Now())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (os *OperationStore) Create(op *Operation) error {
	op.ID = uuid.New().String()
	op.CreatedAt = time.Now()
	_, err := os.db.Exec(`
	INSERT INTO operations (id, repository_id, user_id, type, status, environment, working_dir, log,
		emergency, source_plan_id, commit_sha, created_at, application, prune)
	VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NULLIF($10, '')::uuid, NULLIF($11, ''), $12, $13, $14)`,
		op.ID, op.RepositoryID, op.UserID, op.Type, op.Status, op.Environment, op.WorkingDir, op.Log,
		op.Emergency, op.SourcePlanID, op.CommitSHA, op.CreatedAt, op.Application, op.Prune)
	return err
}

func (os *OperationStore) GetByID(id string) (*Operation, error) {
	return scanOperation(os.db.QueryRow(`SELECT `+operationColumns+` FROM operations WHERE id = $1`, id))
}

func (os *OperationStore) ListByRepository(repositoryID string, limit int, offset int) ([]*Operation, error) {
	rows, err := os.db.Query(`SELECT `+operationColumns+` FROM operations
		WHERE repository_id = $1 ORDER BY created_at DESC LIMIT $2 OFFSET $3`, repositoryID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	operations := []*Operation{}
	for rows.Next() {
		op, err := scanOperation(rows)
		if err != nil {
			return nil, err
		}
		operations = append(operations, op)
	}
	return operations, rows.Err()
}

// GetLastSuccessfulApply returns the most recent successful apply of an
// Application: the baseline commit its policy is evaluated against.
// Emergency applies don't count: they skipped the policy, so they can't move
// its baseline. Returns sql.ErrNoRows if the Application was never applied.
func (os *OperationStore) GetLastSuccessfulApply(repositoryID, application string) (*Operation, error) {
	return scanOperation(os.db.QueryRow(`SELECT `+operationColumns+` FROM operations
		WHERE repository_id = $1 AND application = $2 AND type = 'apply' AND status = 'success'
			AND commit_sha IS NOT NULL AND NOT emergency
		ORDER BY created_at DESC LIMIT 1`, repositoryID, application))
}

// GetLastApplyOrDestroy returns the Application's latest successful apply
// or destroy: whether its resources currently exist (apply) or not
// (destroy). Emergency operations count: they really changed the cloud.
// Returns sql.ErrNoRows if there is none.
func (os *OperationStore) GetLastApplyOrDestroy(repositoryID, application string) (*Operation, error) {
	return scanOperation(os.db.QueryRow(`SELECT `+operationColumns+` FROM operations
		WHERE repository_id = $1 AND application = $2 AND type IN ('apply', 'destroy') AND status = 'success'
		ORDER BY COALESCE(completed_at, created_at) DESC LIMIT 1`, repositoryID, application))
}

// DestroyedSinceApply reports whether a destroy (even a failed one: it may
// have deleted part) was started after the Application's last apply.
func (os *OperationStore) DestroyedSinceApply(repositoryID, application string) (bool, error) {
	var last string
	err := os.db.QueryRow(`SELECT type FROM operations
		WHERE repository_id = $1 AND application = $2 AND (type = 'destroy' OR (type = 'apply' AND status = 'success'))
		ORDER BY created_at DESC LIMIT 1`, repositoryID, application).Scan(&last)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return last == "destroy", err
}

// ListDeployed returns, for every Application of a repository whose latest
// successful apply or destroy is an apply (its resources exist), that apply.
func (os *OperationStore) ListDeployed(repositoryID string) ([]*Operation, error) {
	rows, err := os.db.Query(`SELECT `+operationColumns+` FROM (
			SELECT DISTINCT ON (application) * FROM operations
			WHERE repository_id = $1 AND COALESCE(application, '') <> '' AND type IN ('apply', 'destroy') AND status = 'success'
			ORDER BY application, COALESCE(completed_at, created_at) DESC
		) last WHERE type = 'apply' AND commit_sha IS NOT NULL ORDER BY application`, repositoryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Operation{}
	for rows.Next() {
		op, err := scanOperation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, op)
	}
	return out, rows.Err()
}

// GetLatestByApplication returns an Application's most recent operation
// (used for the map's sync status badge).
func (os *OperationStore) GetLatestByApplication(repositoryID, application string) (*Operation, error) {
	return scanOperation(os.db.QueryRow(`SELECT `+operationColumns+` FROM operations
		WHERE repository_id = $1 AND application = $2 ORDER BY created_at DESC LIMIT 1`, repositoryID, application))
}

// SetLocation records where an operation runs once its Application was
// resolved at the commit being used.
func (os *OperationStore) SetLocation(id, workingDir, environment string) error {
	_, err := os.db.Exec(`UPDATE operations SET working_dir = $1, environment = $2 WHERE id = $3`, workingDir, environment, id)
	return err
}

func (os *OperationStore) UpdateCommit(id, sha string) error {
	_, err := os.db.Exec(`UPDATE operations SET commit_sha = $1 WHERE id = $2`, sha, id)
	return err
}

// SetStateLocation records where an operation's state is.
func (os *OperationStore) SetStateLocation(id, location string) error {
	_, err := os.db.Exec(`UPDATE operations SET state_location = $1 WHERE id = $2`, location, id)
	return err
}

// ListStateLocations returns, by Application, the state each one's latest
// finished apply or destroy used. A failed one counts (it may have changed
// something); after a successful destroy the state is free.
func (os *OperationStore) ListStateLocations(repositoryID string) (map[string]string, error) {
	rows, err := os.db.Query(`SELECT application, state_location FROM (
			SELECT DISTINCT ON (application) application, state_location, type, status FROM operations
			WHERE repository_id = $1 AND COALESCE(application, '') <> '' AND type IN ('apply', 'destroy')
				AND status IN ('success', 'failed') AND COALESCE(state_location, '') <> ''
			ORDER BY application, COALESCE(completed_at, created_at) DESC
		) last WHERE NOT (type = 'destroy' AND status = 'success')`, repositoryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var app, location string
		if err := rows.Scan(&app, &location); err != nil {
			return nil, err
		}
		out[app] = location
	}
	return out, rows.Err()
}

// UpdateSourceCommit records the commit of the Application's code and the
// repository ("owner/name") it belongs to.
func (os *OperationStore) UpdateSourceCommit(id, repo, sha string) error {
	_, err := os.db.Exec(`UPDATE operations SET source_repo = NULLIF($1, ''), source_commit_sha = $2 WHERE id = $3`, repo, sha, id)
	return err
}

func (os *OperationStore) UpdateStatus(id string, status string) error {
	_, err := os.db.Exec(`UPDATE operations SET status = $1 WHERE id = $2`, status, id)
	return err
}

func (os *OperationStore) UpdateLog(id string, log string) error {
	_, err := os.db.Exec(`UPDATE operations SET log = $1 WHERE id = $2`, log, id)
	return err
}

func (os *OperationStore) UpdatePlan(id string, plan string) error {
	_, err := os.db.Exec(`UPDATE operations SET plan = $1 WHERE id = $2`, plan, id)
	return err
}

// supersededNote is the policy note of a plan another one replaced.
const supersededNote = "Superseded by a newer plan"

// SetPlanResult records what a successful plan found and what the policy
// decided. A plan that awaits confirmation, or that finds nothing to change,
// supersedes any older plan of the same Application that was still waiting,
// except one of the other kind (a destroy or not, see Prune) that a running
// rollout follows: the rollout can't go on with this one instead.
func (os *OperationStore) SetPlanResult(op *Operation) error {
	return os.setPlanResult(op, nil)
}

// setPlanResult runs also, if any, in the same transaction.
func (os *OperationStore) setPlanResult(op *Operation, also func(*sql.Tx) error) error {
	tx, err := os.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if op.AwaitingConfirmation || !op.HasChanges {
		if _, err := tx.Exec(`UPDATE operations o SET awaiting_confirmation = FALSE,
			policy_note = $4
			WHERE repository_id = $1 AND application = $2 AND awaiting_confirmation AND id <> $3
			AND (prune = $5 OR NOT EXISTS (SELECT 1 FROM rollout_items i JOIN rollouts r ON r.id = i.rollout_id
				WHERE i.plan_op_id = o.id AND r.status = 'running'))`,
			op.RepositoryID, op.Application, op.ID, supersededNote, op.Prune); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE operations SET has_changes = $1, awaiting_confirmation = $2,
		policy_note = NULLIF($3, ''), plan_file = NULLIF($4, ''), plan_sha256 = NULLIF($6, '') WHERE id = $5`,
		op.HasChanges, op.AwaitingConfirmation, op.PolicyNote, op.PlanFile, op.ID, op.PlanSHA256); err != nil {
		return err
	}
	if also != nil {
		if err := also(tx); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RetireOutdated takes back the plans of an Application that wait for a "yes"
// when an operation is about to change its infrastructure: OpenTofu would
// refuse them afterwards. The plan a running rollout follows stays, so the
// rollout isn't left waiting for nothing.
func (os *OperationStore) RetireOutdated(op *Operation) error {
	_, err := os.db.Exec(`UPDATE operations o SET awaiting_confirmation = FALSE,
		policy_note = 'Outdated: something else was applied after this plan was made'
		WHERE repository_id = $1 AND application = $2 AND awaiting_confirmation AND id <> $3
		AND NOT EXISTS (SELECT 1 FROM rollout_items i JOIN rollouts r ON r.id = i.rollout_id
			WHERE i.plan_op_id = o.id AND r.status = 'running')`, op.RepositoryID, op.Application, op.ID)
	return err
}

// ClaimConfirmation atomically takes a plan out of the "awaiting
// confirmation" state, so two people clicking "yes" apply it only once.
func (os *OperationStore) ClaimConfirmation(planID, note string) (bool, error) {
	res, err := os.db.Exec(`UPDATE operations SET awaiting_confirmation = FALSE, policy_note = $1
		WHERE id = $2 AND type = 'plan' AND awaiting_confirmation`, note, planID)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (os *OperationStore) Complete(id string, status string, log string, errorMsg string) error {
	_, err := os.db.Exec(`UPDATE operations SET status = $1, log = $2, error = $3, completed_at = $4 WHERE id = $5`,
		status, log, errorMsg, time.Now(), id)
	return err
}

func (os *OperationStore) Start(id string) error {
	_, err := os.db.Exec(`UPDATE operations SET status = 'running', started_at = $1 WHERE id = $2`, time.Now(), id)
	return err
}
