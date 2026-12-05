package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"agu/internal/domain"
)

// ---------- artifacts ----------

func (s *Store) PublishArtifact(ctx context.Context, projectID, threadID, kind, name, blobRef string) (domain.Artifact, int, error) {
	var a domain.Artifact
	var version int
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		var existingID string
		var current int
		err := tx.QueryRowContext(ctx,
			`SELECT id, current_version FROM artifacts WHERE project_id = ? AND name = ?`,
			projectID, name).Scan(&existingID, &current)
		switch {
		case err == sql.ErrNoRows:
			a = domain.Artifact{
				ID: newID("art"), ProjectID: projectID, ThreadID: threadID,
				Kind: kind, Name: name, CurrentVersion: 1,
			}
			version = 1
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO artifacts(id, project_id, thread_id, kind, name, current_version, created_at, updated_at)
				 VALUES(?,?,?,?,?,?,?,?)`,
				a.ID, projectID, threadID, kind, name, 1, now(), now()); err != nil {
				return err
			}
		case err != nil:
			return err
		default:
			version = current + 1
			a.ID = existingID
			a.ProjectID = projectID
			a.ThreadID = threadID
			a.Kind = kind
			a.Name = name
			a.CurrentVersion = version
			if _, err := tx.ExecContext(ctx,
				`UPDATE artifacts SET current_version = ?, thread_id = ?, kind = ?, updated_at = ? WHERE id = ?`,
				version, threadID, kind, now(), existingID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO artifact_versions(artifact_id, version, blob_ref, build_state, created_at)
			 VALUES(?,?,?,?,?)`, a.ID, version, blobRef, "ready", now()); err != nil {
			return err
		}
		_, err = appendEventTx(ctx, tx, projectID, threadID, "", "artifact.published",
			map[string]any{"artifactId": a.ID, "name": name, "version": version, "kind": kind})
		return err
	})
	return a, version, err
}

func (s *Store) GetArtifact(ctx context.Context, id string) (domain.Artifact, error) {
	var a domain.Artifact
	var created, updated string
	err := s.db.QueryRowContext(ctx,
		`SELECT id, project_id, thread_id, kind, name, current_version, created_at, updated_at
		 FROM artifacts WHERE id = ?`, id).
		Scan(&a.ID, &a.ProjectID, &a.ThreadID, &a.Kind, &a.Name, &a.CurrentVersion, &created, &updated)
	if err == sql.ErrNoRows {
		return a, ErrNotFound
	}
	a.CreatedAt = ParseTime(created)
	a.UpdatedAt = ParseTime(updated)
	return a, err
}

func (s *Store) ListArtifacts(ctx context.Context, projectID string) ([]domain.Artifact, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, project_id, thread_id, kind, name, current_version, created_at, updated_at
		 FROM artifacts WHERE project_id = ? ORDER BY updated_at DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Artifact
	for rows.Next() {
		var a domain.Artifact
		var created, updated string
		if err := rows.Scan(&a.ID, &a.ProjectID, &a.ThreadID, &a.Kind, &a.Name, &a.CurrentVersion, &created, &updated); err != nil {
			return nil, err
		}
		a.CreatedAt = ParseTime(created)
		a.UpdatedAt = ParseTime(updated)
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) ArtifactVersion(ctx context.Context, artifactID string, version int) (domain.ArtifactVersion, error) {
	var v domain.ArtifactVersion
	var created string
	err := s.db.QueryRowContext(ctx,
		`SELECT artifact_id, version, blob_ref, build_state, created_at
		 FROM artifact_versions WHERE artifact_id = ? AND version = ?`, artifactID, version).
		Scan(&v.ArtifactID, &v.Version, &v.BlobRef, &v.BuildState, &created)
	if err == sql.ErrNoRows {
		return v, ErrNotFound
	}
	v.CreatedAt = ParseTime(created)
	return v, err
}

// ---------- memory ----------

func (s *Store) WriteMemory(ctx context.Context, projectID, path, title, appliesWhen, body, sources, author string, pinned bool, source string) (domain.Memory, error) {
	var m domain.Memory
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		var id string
		var version int
		err := tx.QueryRowContext(ctx,
			`SELECT id, current_version FROM memories WHERE project_id = ? AND path = ?`,
			projectID, path).Scan(&id, &version)
		switch {
		case err == sql.ErrNoRows:
			if source == "" {
				source = "ai"
			}
			pin := 0
			if pinned {
				pin = 1
			}
			m = domain.Memory{
				ID: newID("mem"), ProjectID: projectID, Kind: "topic", Path: path,
				Title: title, AppliesWhen: appliesWhen, Status: "active", CurrentVersion: 1,
				Pinned: pinned, Source: source,
			}
			version = 1
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO memories(id, project_id, kind, path, title, applies_when, status, current_version, pinned, reinforce, source, updated_at)
				 VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
				m.ID, projectID, "topic", path, title, appliesWhen, "active", 1, pin, 0, source, now()); err != nil {
				return err
			}
		case err != nil:
			return err
		default:
			version++
			willPin := pinned || source == "user"
			m = domain.Memory{
				ID: id, ProjectID: projectID, Kind: "topic", Path: path,
				Title: title, AppliesWhen: appliesWhen, Status: "active", CurrentVersion: version,
				Pinned: willPin, Source: source,
			}
			if _, err := tx.ExecContext(ctx,
				`UPDATE memories SET title = ?, applies_when = ?, status = 'active', current_version = ?, updated_at = ?,
				     reinforce = reinforce + 1,
				     pinned = CASE WHEN ? = 'user' OR ? = 1 THEN 1 ELSE pinned END,
				     source = CASE WHEN ? = 'user' THEN 'user' ELSE source END
				 WHERE id = ?`,
				title, appliesWhen, version, now(), source, boolInt(pinned), source, id); err != nil {
				return err
			}
		}
		if sources == "" {
			sources = "[]"
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO memory_versions(memory_id, version, body, source_refs, author, created_at)
			 VALUES(?,?,?,?,?,?)`, m.ID, version, body, sources, author, now()); err != nil {
			return err
		}
		_, err = appendEventTx(ctx, tx, projectID, "", "", "memory.committed",
			map[string]any{"path": path, "version": version, "title": title})
		return err
	})
	m.UpdatedAt = ParseTime(now())
	return m, err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Store) ListMemories(ctx context.Context, projectID string) ([]domain.Memory, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT m.id, m.project_id, m.kind, m.path, m.title, m.applies_when, m.status, m.current_version,
		        m.pinned, m.reinforce, m.source, m.use_count, m.last_used_at, m.updated_at, COALESCE(v.body, '')
		 FROM memories m
		 LEFT JOIN memory_versions v ON v.memory_id = m.id AND v.version = m.current_version
		 WHERE m.project_id = ? AND m.status = 'active'
		 ORDER BY m.pinned DESC, m.use_count DESC, m.updated_at DESC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Memory
	for rows.Next() {
		var m domain.Memory
		var updated, body string
		var pinned int
		var lastUsed sql.NullString
		if err := rows.Scan(&m.ID, &m.ProjectID, &m.Kind, &m.Path, &m.Title, &m.AppliesWhen,
			&m.Status, &m.CurrentVersion, &pinned, &m.Reinforce, &m.Source, &m.UseCount, &lastUsed, &updated, &body); err != nil {
			return nil, err
		}
		m.Pinned = pinned == 1
		if strings.TrimSpace(m.AppliesWhen) != "" {
			m.Summary = strings.TrimSpace(m.AppliesWhen)
		} else {
			m.Summary = memorySummary(body)
		}
		if lastUsed.Valid {
			t := ParseTime(lastUsed.String)
			m.LastUsedAt = &t
		}
		m.UpdatedAt = ParseTime(updated)
		out = append(out, m)
	}
	return out, rows.Err()
}

func memorySummary(body string) string {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	inFence := false
	for _, line := range strings.Split(body, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") {
			inFence = !inFence
			continue
		}
		if inFence || t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		t = strings.TrimLeft(t, "-* ")
		if t == "" {
			continue
		}
		r := []rune(t)
		if len(r) > 90 {
			return string(r[:90]) + "…"
		}
		return t
	}
	return ""
}

func (s *Store) MemoryByPath(ctx context.Context, projectID, path string) (*domain.Memory, *domain.MemoryVersion, error) {
	var m domain.Memory
	var updated string
	var pinned int
	err := s.db.QueryRowContext(ctx,
		`SELECT id, project_id, kind, path, title, applies_when, status, current_version, pinned, source, updated_at
		 FROM memories WHERE project_id = ? AND path = ?`, projectID, path).
		Scan(&m.ID, &m.ProjectID, &m.Kind, &m.Path, &m.Title, &m.AppliesWhen, &m.Status, &m.CurrentVersion, &pinned, &m.Source, &updated)
	if err == sql.ErrNoRows {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	m.Pinned = pinned == 1
	m.UpdatedAt = ParseTime(updated)
	var v domain.MemoryVersion
	var created string
	err = s.db.QueryRowContext(ctx,
		`SELECT memory_id, version, body, source_refs, author, created_at
		 FROM memory_versions WHERE memory_id = ? AND version = ?`, m.ID, m.CurrentVersion).
		Scan(&v.MemoryID, &v.Version, &v.Body, &v.SourceRefs, &v.Author, &created)
	if err != nil {
		return &m, nil, err
	}
	v.CreatedAt = ParseTime(created)
	return &m, &v, nil
}

// ---------- jobs ----------

func (s *Store) EnqueueJob(ctx context.Context, projectID, kind, ref string, payload any, delay time.Duration) error {
	due := time.Now().UTC().Add(delay)
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO jobs(id, project_id, kind, ref, payload, state, due_at, created_at)
		 VALUES(?,?,?,?,?,'pending',?,?)`,
		newID("job"), projectID, kind, ref, payloadJSON(payload), due.Format(time.RFC3339Nano), now())
	return err
}

func (s *Store) LeaseJobs(ctx context.Context, limit int) ([]domain.Job, error) {
	if limit <= 0 {
		limit = 8
	}
	var jobs []domain.Job
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx,
			`SELECT id, project_id, kind, ref, payload, attempts FROM jobs
			 WHERE state = 'pending' AND due_at <= ? ORDER BY due_at LIMIT ?`,
			now(), limit)
		if err != nil {
			return err
		}
		for rows.Next() {
			var j domain.Job
			if err := rows.Scan(&j.ID, &j.ProjectID, &j.Kind, &j.Ref, &j.Payload, &j.Attempts); err != nil {
				rows.Close()
				return err
			}
			jobs = append(jobs, j)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, j := range jobs {
			if _, err := tx.ExecContext(ctx,
				`UPDATE jobs SET state = 'running', lease_until = NULL WHERE id = ?`, j.ID); err != nil {
				return err
			}
		}
		return nil
	})
	return jobs, err
}

func (s *Store) CompleteJob(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM jobs WHERE id = ?`, id)
	return err
}

func (s *Store) HasPendingJob(ctx context.Context, projectID, kind, ref string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM jobs WHERE project_id = ? AND kind = ? AND ref = ? AND state IN ('pending','running')`,
		projectID, kind, ref).Scan(&n)
	return n > 0, err
}

// HasQueuedPendingJob returns true only when an unstarted ('pending') job is already waiting,
// allowing one coalesced follow-up job to be queued while an active ('running') job executes.
func (s *Store) HasQueuedPendingJob(ctx context.Context, projectID, kind, ref string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM jobs WHERE project_id = ? AND kind = ? AND ref = ? AND state = 'pending'`,
		projectID, kind, ref).Scan(&n)
	return n > 0, err
}

// DeletePendingSessionJobs clears queued session jobs for a cancelled or discarded thread.
func (s *Store) DeletePendingSessionJobs(ctx context.Context, threadID string) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM jobs WHERE kind = 'session' AND ref = ? AND state = 'pending'`, threadID)
	return err
}

func (s *Store) FailJob(ctx context.Context, id string, cause string) error {
	var attempts int
	if err := s.db.QueryRowContext(ctx, `SELECT attempts FROM jobs WHERE id = ?`, id).Scan(&attempts); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	}
	attempts++
	if attempts >= 4 {
		_, err := s.db.ExecContext(ctx,
			`UPDATE jobs SET state = 'failed', attempts = ?, lease_until = NULL WHERE id = ?`, attempts, id)
		if err != nil {
			return err
		}
		var projectID string
		_ = s.db.QueryRowContext(ctx, `SELECT project_id FROM jobs WHERE id = ?`, id).Scan(&projectID)
		_, _ = s.AppendEvent(ctx, projectID, "", "", "job.failed", map[string]string{"jobId": id, "cause": cause})
		return nil
	}
	backoff := time.Duration(attempts*attempts) * 5 * time.Second
	due := time.Now().UTC().Add(backoff).Format(time.RFC3339Nano)
	_, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET state = 'pending', attempts = ?, due_at = ?, lease_until = NULL WHERE id = ?`,
		attempts, due, id)
	return err
}

func (s *Store) RequeueExpiredLeases(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET state = 'pending', lease_until = NULL, attempts = attempts + 1
		 WHERE state = 'running' AND lease_until IS NOT NULL AND lease_until < ?`, now())
	return err
}

// RecoverStaleRunningJobs resets any jobs left in 'running' state after a process
// crash or restart (called once on startup so live long-running jobs are never re-leased).
func (s *Store) RecoverStaleRunningJobs(ctx context.Context) error {
	// Mark interrupted session jobs done so RecoverInterrupted enqueues exactly one
	// clean {"recovered":true} resume job per interrupted thread without duplicates.
	if _, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET state = 'done', lease_until = NULL
		 WHERE state = 'running' AND kind = 'session'`); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE jobs SET state = 'pending', lease_until = NULL
		 WHERE state = 'running'`)
	return err
}

func (s *Store) UsageByThread(ctx context.Context, threadID string) (int, error) {
	var total sql.NullInt64
	err := s.db.QueryRowContext(ctx,
		`SELECT SUM(prompt_tokens + completion_tokens) FROM turns WHERE thread_id = ?`, threadID).Scan(&total)
	if err != nil {
		return 0, fmt.Errorf("usage: %w", err)
	}
	return int(total.Int64), nil
}

// ---------- uploads ----------

func (s *Store) CreateUpload(ctx context.Context, projectID, path, mime, name string, size int64) (domain.Upload, error) {
	u := domain.Upload{
		ID: newID("upl"), ProjectID: projectID, Path: path, Mime: mime, Name: name, Size: size,
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO uploads(id, project_id, path, mime, name, size, created_at) VALUES(?,?,?,?,?,?,?)`,
		u.ID, u.ProjectID, u.Path, u.Mime, u.Name, u.Size, now())
	u.CreatedAt = ParseTime(now())
	return u, err
}

func (s *Store) GetUpload(ctx context.Context, id string) (domain.Upload, error) {
	var u domain.Upload
	var created string
	err := s.db.QueryRowContext(ctx,
		`SELECT id, project_id, path, mime, name, size, created_at FROM uploads WHERE id = ?`, id).
		Scan(&u.ID, &u.ProjectID, &u.Path, &u.Mime, &u.Name, &u.Size, &created)
	if err == sql.ErrNoRows {
		return u, ErrNotFound
	}
	u.CreatedAt = ParseTime(created)
	return u, err
}

// ---------- decisions ----------

func (s *Store) CreateDecision(ctx context.Context, projectID, threadID, question string, options []domain.DecisionOption) (domain.Decision, error) {
	raw, err := json.Marshal(options)
	if err != nil {
		return domain.Decision{}, err
	}
	d := domain.Decision{
		ID: newID("dec"), ProjectID: projectID, ThreadID: threadID,
		Question: question, Options: string(raw), Status: "pending",
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO decisions(id, project_id, thread_id, question, options, status, created_at) VALUES(?,?,?,?,?,?,?)`,
		d.ID, d.ProjectID, d.ThreadID, d.Question, d.Options, d.Status, now())
	d.CreatedAt = ParseTime(now())
	return d, err
}

func (s *Store) GetDecision(ctx context.Context, id string) (domain.Decision, error) {
	var d domain.Decision
	var created string
	var decided sql.NullString
	err := s.db.QueryRowContext(ctx,
		`SELECT id, project_id, thread_id, question, options, chosen, status, created_at, decided_at
		 FROM decisions WHERE id = ?`, id).
		Scan(&d.ID, &d.ProjectID, &d.ThreadID, &d.Question, &d.Options, &d.Chosen, &d.Status, &created, &decided)
	if err == sql.ErrNoRows {
		return d, ErrNotFound
	}
	d.CreatedAt = ParseTime(created)
	if decided.Valid {
		t := ParseTime(decided.String)
		d.DecidedAt = &t
	}
	return d, err
}

func (s *Store) ListDecisions(ctx context.Context, threadID string, limit int) ([]domain.Decision, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, project_id, thread_id, question, options, chosen, status, created_at, decided_at
		 FROM decisions WHERE thread_id = ? ORDER BY created_at LIMIT ?`, threadID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Decision
	for rows.Next() {
		var d domain.Decision
		var created string
		var decided sql.NullString
		if err := rows.Scan(&d.ID, &d.ProjectID, &d.ThreadID, &d.Question, &d.Options, &d.Chosen, &d.Status, &created, &decided); err != nil {
			return nil, err
		}
		d.CreatedAt = ParseTime(created)
		if decided.Valid {
			t := ParseTime(decided.String)
			d.DecidedAt = &t
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) Decide(ctx context.Context, threadID, decisionID, optionID string) (domain.Decision, error) {
	d, err := s.GetDecision(ctx, decisionID)
	if err != nil {
		return d, err
	}
	if d.ThreadID != threadID {
		return d, ErrNotFound
	}
	if d.Status != "pending" {
		return d, fmt.Errorf("这个决定已经处理过了")
	}
	var options []domain.DecisionOption
	if err := json.Unmarshal([]byte(d.Options), &options); err != nil {
		return d, err
	}
	found := false
	for _, o := range options {
		if o.ID == optionID {
			found = true
			break
		}
	}
	if !found {
		return d, fmt.Errorf("选项不存在: %s", optionID)
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE decisions SET chosen = ?, status = 'decided', decided_at = ? WHERE id = ? AND status = 'pending'`,
		optionID, now(), decisionID)
	if err != nil {
		return d, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return d, fmt.Errorf("这个决定已经处理过了")
	}
	return s.GetDecision(ctx, decisionID)
}

func (s *Store) SupersedePendingDecisions(ctx context.Context, threadID string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE decisions SET status = 'superseded', decided_at = ? WHERE thread_id = ? AND status = 'pending'`,
		now(), threadID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return nil
	}
	var projectID string
	_ = s.db.QueryRowContext(ctx, `SELECT project_id FROM threads WHERE id = ?`, threadID).Scan(&projectID)
	if projectID != "" {
		_, _ = s.AppendEvent(ctx, projectID, threadID, "", "decision.superseded", map[string]any{
			"threadId": threadID, "count": n,
		})
	}
	return nil
}
