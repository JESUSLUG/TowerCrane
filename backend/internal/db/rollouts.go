package db

import (
	"database/sql"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// A Rollout is what TowerCrane does with one commit of the default branch:
// plan (and apply) every Application in an order that respects
// spec.syncPolicy.dependsOn.
type Rollout struct {
	ID           string `json:"id"`
	RepositoryID string `json:"repository_id"`
	CommitSHA    string `json:"commit_sha"`
	// ConfigRepo ("owner/name") is the repository of CommitSHA: the manifests'.
	ConfigRepo string         `json:"config_repo,omitempty"`
	Status     string         `json:"status"` // running, done, superseded
	CreatedAt  time.Time      `json:"created_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
	Items      []*RolloutItem `json:"items"`
	// Commits are the new commits that started it, for the comments on
	// their pull requests. Empty when a person asked for it (forced Refresh).
	Commits []RolloutCommit `json:"-"`
}

// RolloutCommit is a new commit of one of the project's repositories: its
// configuration repository or one of its code repositories.
type RolloutCommit struct {
	RepositoryID string `json:"repository_id"`
	SHA          string `json:"sha"`
}

// Rollout item statuses.
const (
	ItemWaiting     = "waiting"      // not started (dependencies, order or paused)
	ItemPlanning    = "planning"     // plan running
	ItemAwaitingYes = "awaiting_yes" // plan waits for an approver's "yes"
	ItemApplying    = "applying"     // apply running
	ItemApplied     = "applied"      // done: applied
	ItemNoChanges   = "no_changes"   // done: nothing to apply
	ItemBlocked     = "blocked"      // the policy blocked the apply
	ItemRejected    = "rejected"     // syncPolicy rules rejected the plan
	ItemFailed      = "failed"       // plan or apply failed
	ItemDiscarded   = "discarded"    // someone said "no"
	ItemSkipped     = "skipped"      // a dependency didn't succeed
	ItemSuperseded  = "superseded"   // a newer commit started a new rollout
	ItemUnchanged   = "unchanged"    // not planned: none of its files changed
	// ItemDestroyed: done, an Application whose code was deleted was
	// destroyed. Not where it "ended well" (LastSettled): if its code comes
	// back, it is planned again from scratch.
	ItemDestroyed = "destroyed"
)

// ItemSucceeded: dependents may go ahead.
func ItemSucceeded(status string) bool {
	return status == ItemApplied || status == ItemNoChanges || status == ItemUnchanged || status == ItemDestroyed
}

// ItemFinished: the item won't change any more (unless retried).
func ItemFinished(status string) bool {
	switch status {
	case ItemApplied, ItemNoChanges, ItemBlocked, ItemRejected, ItemFailed, ItemDiscarded, ItemSkipped, ItemSuperseded, ItemUnchanged, ItemDestroyed:
		return true
	}
	return false
}

type RolloutItem struct {
	RolloutID   string    `json:"rollout_id"`
	Application string    `json:"application"`
	Position    int       `json:"position"`
	DependsOn   []string  `json:"depends_on"`
	Status      string    `json:"status"`
	Paused      bool      `json:"paused"`
	PlanOpID    string    `json:"plan_op_id,omitempty"`
	ApplyOpID   string    `json:"apply_op_id,omitempty"`
	Message     string    `json:"message,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
	// SourceSHA: commit of the item's code when the rollout started, and
	// SourceRepo ("owner/name") its repository.
	SourceSHA  string `json:"source_sha,omitempty"`
	SourceRepo string `json:"source_repo,omitempty"`
	// ConfigSHA: the manifests' commit of an item that was planned again on
	// its own with newer commits ("": the rollout's). See Replan.
	ConfigSHA string `json:"-"`
	// Prune: the Application's code was deleted (nothing left in
	// source.path), so this item plans to destroy it with the code of its
	// last apply.
	Prune bool `json:"prune"`
	// Announced is the outcome last commented on the pull request (see
	// AnnounceKey), so it is commented only once.
	Announced string `json:"-"`
}

// AnnounceKey identifies the item's current outcome: its status and the
// operation it comes from.
func (it *RolloutItem) AnnounceKey() string {
	if it.ApplyOpID != "" {
		return it.Status + ":" + it.ApplyOpID
	}
	return it.Status + ":" + it.PlanOpID
}

type RolloutStore struct {
	db *sql.DB
}

func NewRolloutStore(db *sql.DB) *RolloutStore {
	return &RolloutStore{db: db}
}

func (s *RolloutStore) CreateTables() error {
	_, err := s.db.Exec(`
	CREATE TABLE IF NOT EXISTS rollouts (
		id UUID PRIMARY KEY,
		repository_id UUID NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
		commit_sha VARCHAR(40) NOT NULL,
		status VARCHAR(20) NOT NULL,
		created_at TIMESTAMP NOT NULL,
		updated_at TIMESTAMP NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_rollouts_repo ON rollouts(repository_id, created_at DESC);

	CREATE TABLE IF NOT EXISTS rollout_items (
		rollout_id UUID NOT NULL REFERENCES rollouts(id) ON DELETE CASCADE,
		application VARCHAR(63) NOT NULL,
		position INTEGER NOT NULL,
		depends_on TEXT NOT NULL,
		status VARCHAR(20) NOT NULL,
		paused BOOLEAN NOT NULL DEFAULT FALSE,
		plan_op_id UUID,
		apply_op_id UUID,
		message TEXT,
		updated_at TIMESTAMP NOT NULL,
		PRIMARY KEY (rollout_id, application)
	);
	CREATE INDEX IF NOT EXISTS idx_rollout_items_plan ON rollout_items(plan_op_id);
	ALTER TABLE rollout_items ALTER COLUMN application TYPE VARCHAR(255);
	-- Commit of the item's code when the rollout started (code may live in
	-- another repository than the rollout's manifests).
	ALTER TABLE rollout_items ADD COLUMN IF NOT EXISTS source_sha VARCHAR(40);
	ALTER TABLE rollout_items ADD COLUMN IF NOT EXISTS source_repo VARCHAR(255);
	ALTER TABLE rollout_items ADD COLUMN IF NOT EXISTS prune BOOLEAN NOT NULL DEFAULT FALSE;
	ALTER TABLE rollout_items ADD COLUMN IF NOT EXISTS config_sha VARCHAR(40);
	ALTER TABLE rollouts ADD COLUMN IF NOT EXISTS commits TEXT NOT NULL DEFAULT '[]';
	ALTER TABLE rollout_items ADD COLUMN IF NOT EXISTS announced VARCHAR(80) NOT NULL DEFAULT '';
	`)
	return err
}

// FailInterrupted marks rollout items that were planning or applying when
// TowerCrane stopped; an admin can retry them.
func (s *RolloutStore) FailInterrupted() error {
	_, err := s.db.Exec(`UPDATE rollout_items SET status = $1,
		message = 'Interrupted: TowerCrane restarted while this Application was running (retry it)', updated_at = $2
		WHERE status IN ('planning', 'applying')`, ItemFailed, time.Now())
	return err
}

// Create starts a rollout. Any unfinished rollout of the same repository is
// superseded: its items that haven't finished stop where they are.
func (s *RolloutStore) Create(r *Rollout) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	now := time.Now()
	if _, err := tx.Exec(`UPDATE rollout_items SET status = $1, message = 'A newer commit started a new rollout', updated_at = $2
		WHERE rollout_id IN (SELECT id FROM rollouts WHERE repository_id = $3 AND status = 'running')
			AND status IN ('waiting', 'awaiting_yes')`, ItemSuperseded, now, r.RepositoryID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE rollouts SET status = 'superseded', updated_at = $1
		WHERE repository_id = $2 AND status = 'running'`, now, r.RepositoryID); err != nil {
		return err
	}

	r.ID = uuid.New().String()
	r.Status = "running"
	r.CreatedAt, r.UpdatedAt = now, now
	if r.Commits == nil {
		r.Commits = []RolloutCommit{}
	}
	commits, _ := json.Marshal(r.Commits)
	if _, err := tx.Exec(`INSERT INTO rollouts (id, repository_id, commit_sha, status, created_at, updated_at, commits)
		VALUES ($1, $2, $3, $4, $5, $5, $6)`, r.ID, r.RepositoryID, r.CommitSHA, r.Status, now, string(commits)); err != nil {
		return err
	}
	for _, it := range r.Items {
		it.RolloutID, it.UpdatedAt = r.ID, now
		if it.Status == "" {
			it.Status = ItemWaiting
		}
		deps, _ := json.Marshal(nonNilStrings(it.DependsOn))
		if _, err := tx.Exec(`INSERT INTO rollout_items (rollout_id, application, position, depends_on, status, message, updated_at, source_sha, prune, source_repo)
			VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''), $7, NULLIF($8, ''), $9, NULLIF($10, ''))`,
			r.ID, it.Application, it.Position, string(deps), it.Status, it.Message, now, it.SourceSHA, it.Prune, it.SourceRepo); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func (s *RolloutStore) items(rolloutID string) ([]*RolloutItem, error) {
	rows, err := s.db.Query(`SELECT rollout_id, application, position, depends_on, status, paused,
		COALESCE(plan_op_id::text, ''), COALESCE(apply_op_id::text, ''), COALESCE(message, ''), updated_at, prune, announced,
		COALESCE(source_sha, ''), COALESCE(source_repo, ''), COALESCE(config_sha, '')
		FROM rollout_items WHERE rollout_id = $1 ORDER BY position, application`, rolloutID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*RolloutItem{}
	for rows.Next() {
		it := &RolloutItem{}
		var deps string
		if err := rows.Scan(&it.RolloutID, &it.Application, &it.Position, &deps, &it.Status, &it.Paused,
			&it.PlanOpID, &it.ApplyOpID, &it.Message, &it.UpdatedAt, &it.Prune, &it.Announced,
			&it.SourceSHA, &it.SourceRepo, &it.ConfigSHA); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(deps), &it.DependsOn)
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *RolloutStore) Get(id string) (*Rollout, error) {
	r := &Rollout{}
	var commits string
	if err := s.db.QueryRow(`SELECT id, repository_id, commit_sha, status, created_at, updated_at, commits,
		COALESCE((SELECT full_name FROM repositories WHERE id = repository_id), '') FROM rollouts WHERE id = $1`, id).
		Scan(&r.ID, &r.RepositoryID, &r.CommitSHA, &r.Status, &r.CreatedAt, &r.UpdatedAt, &commits, &r.ConfigRepo); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(commits), &r.Commits)
	items, err := s.items(id)
	if err != nil {
		return nil, err
	}
	r.Items = items
	return r, nil
}

// ListByRepository returns the most recent rollouts with their items.
func (s *RolloutStore) ListByRepository(repoID string, limit int) ([]*Rollout, error) {
	rows, err := s.db.Query(`SELECT id FROM rollouts WHERE repository_id = $1 ORDER BY created_at DESC LIMIT $2`, repoID, limit)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	out := []*Rollout{}
	for _, id := range ids {
		r, err := s.Get(id)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// UpdateItem stores an item's status, operations and message.
func (s *RolloutStore) UpdateItem(it *RolloutItem) error {
	_, err := s.db.Exec(`UPDATE rollout_items SET status = $1, paused = $2, plan_op_id = NULLIF($3, '')::uuid,
		apply_op_id = NULLIF($4, '')::uuid, message = NULLIF($5, ''), position = $6, updated_at = $7
		WHERE rollout_id = $8 AND application = $9`,
		it.Status, it.Paused, it.PlanOpID, it.ApplyOpID, it.Message, it.Position, time.Now(), it.RolloutID, it.Application)
	return err
}

// Replan puts items back in the queue of their rollout to be planned with
// newer commits (their ConfigSHA and SourceSHA), as one change. commits are
// the ones its pull request comments are about from now on.
func (s *RolloutStore) Replan(r *Rollout, items []*RolloutItem, commits []RolloutCommit) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now()
	for _, it := range items {
		if _, err := tx.Exec(`UPDATE rollout_items SET status = $1, plan_op_id = NULL, apply_op_id = NULL, message = NULL,
			config_sha = NULLIF($2, ''), source_sha = NULLIF($3, ''), source_repo = NULLIF($4, ''), updated_at = $5
			WHERE rollout_id = $6 AND application = $7`,
			ItemWaiting, it.ConfigSHA, it.SourceSHA, it.SourceRepo, now, r.ID, it.Application); err != nil {
			return err
		}
	}
	data, _ := json.Marshal(commits)
	if _, err := tx.Exec(`UPDATE rollouts SET status = 'running', commits = $1, updated_at = $2 WHERE id = $3`, string(data), now, r.ID); err != nil {
		return err
	}
	return tx.Commit()
}

// SetAnnounced records that an item's outcome was commented (AnnounceKey).
func (s *RolloutStore) SetAnnounced(it *RolloutItem, key string) error {
	_, err := s.db.Exec(`UPDATE rollout_items SET announced = $1 WHERE rollout_id = $2 AND application = $3`,
		key, it.RolloutID, it.Application)
	return err
}

// FindByPlan returns the rollout item a plan operation belongs to.
func (s *RolloutStore) FindByPlan(planOpID string) (rolloutID, application string, err error) {
	err = s.db.QueryRow(`SELECT rollout_id, application FROM rollout_items WHERE plan_op_id = $1`, planOpID).
		Scan(&rolloutID, &application)
	return
}

// AwaitingYes returns the running rollout where an Application waits for a
// "yes" ("": none).
func (s *RolloutStore) AwaitingYes(repoID, application string) (rolloutID string, err error) {
	err = s.db.QueryRow(`SELECT r.id FROM rollouts r JOIN rollout_items i ON i.rollout_id = r.id
		WHERE r.repository_id = $1 AND r.status = 'running' AND i.application = $2 AND i.status = $3
		ORDER BY r.created_at DESC LIMIT 1`, repoID, application, ItemAwaitingYes).Scan(&rolloutID)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return rolloutID, err
}

// ReplacePlan stores a plan's result (see SetPlanResult) and, as one change,
// makes the rollout follow it instead of the plan it supersedes: it waits for
// the new plan's "yes", or is done if there is nothing to change. message is
// the item's while it waits. A wait already commented on the pull request
// isn't commented again. A destroy (Prune) is only replaced by another one.
func (s *RolloutStore) ReplacePlan(ops *OperationStore, rolloutID string, plan *Operation, message string) error {
	return ops.setPlanResult(plan, func(tx *sql.Tx) error {
		status := ItemAwaitingYes
		switch {
		case plan.AwaitingConfirmation:
		case plan.HasChanges:
			return nil // blocked or rejected: the older plan keeps waiting
		case plan.Prune:
			status, message = ItemDestroyed, "Nothing left to destroy"
		default:
			status, message = ItemNoChanges, ""
		}
		// The older plan may have been confirmed or discarded meanwhile: then
		// it wasn't superseded, and the item stays with it.
		_, err := tx.Exec(`UPDATE rollout_items i SET status = $1, message = NULLIF($2, ''), plan_op_id = $3::uuid, updated_at = $4,
			announced = CASE WHEN announced = $5 || ':' || plan_op_id::text THEN $5 || ':' || $3::text ELSE announced END
			FROM operations o WHERE i.rollout_id = $6 AND i.application = $7 AND i.status = $5 AND i.prune = $8
			AND o.id = i.plan_op_id AND NOT o.awaiting_confirmation AND o.policy_note = $9`,
			status, message, plan.ID, time.Now(), ItemAwaitingYes, rolloutID, plan.Application, plan.Prune, supersededNote)
		return err
	})
}

// Running lists the rollouts that haven't ended.
func (s *RolloutStore) Running() ([]string, error) {
	rows, err := s.db.Query(`SELECT id FROM rollouts WHERE status = 'running' ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// SetStatus updates a rollout's own status.
func (s *RolloutStore) SetStatus(id, status string) error {
	_, err := s.db.Exec(`UPDATE rollouts SET status = $1, updated_at = $2 WHERE id = $3`, status, time.Now(), id)
	return err
}

// Settled is where an Application last ended well in a rollout (applied, no
// changes, or unchanged): the manifests' commit and its code's commit.
type Settled struct {
	ConfigSHA string
	SourceSHA string
}

// LastSettled returns where an Application last ended well, or a zero
// Settled if it never did, or if it was destroyed after being removed from
// the manifests (back in them, it starts over). The code commit is the one
// its plan really used (falling back to the rollout item's, then the
// manifests' commit).
func (s *RolloutStore) LastSettled(repoID, application string) (Settled, error) {
	var st Settled
	var status string
	err := s.db.QueryRow(`SELECT COALESCE(i.config_sha, r.commit_sha), COALESCE(o.source_commit_sha, i.source_sha, o.commit_sha, r.commit_sha), i.status
		FROM rollout_items i JOIN rollouts r ON r.id = i.rollout_id
		LEFT JOIN operations o ON o.id = i.plan_op_id
		WHERE r.repository_id = $1 AND i.application = $2 AND i.status IN ($3, $4, $5, $6)
		ORDER BY r.created_at DESC LIMIT 1`, repoID, application, ItemApplied, ItemNoChanges, ItemUnchanged, ItemDestroyed).
		Scan(&st.ConfigSHA, &st.SourceSHA, &status)
	if err == sql.ErrNoRows || status == ItemDestroyed {
		return Settled{}, nil
	}
	return st, err
}
