package storage

import (
	"context"
	"database/sql"

	"agu/internal/domain"
)

func (s *Store) DeprecateMemory(ctx context.Context, projectID, path, reason string) error {
	var id string
	err := s.db.QueryRowContext(ctx,
		`SELECT id FROM memories WHERE project_id = ? AND path = ?`, projectID, path).Scan(&id)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE memories SET status = 'deprecated', updated_at = ? WHERE id = ?`, now(), id); err != nil {
		return err
	}
	_, err = s.AppendEvent(ctx, projectID, "", "", "memory.deprecated", map[string]string{
		"path": path, "reason": reason,
	})
	return err
}

// SetMemoryPinned explicitly toggles whether a memory entry is pinned (always injected as a core rule).
func (s *Store) SetMemoryPinned(ctx context.Context, projectID, path string, pinned bool) (domain.Memory, error) {
	var id string
	err := s.db.QueryRowContext(ctx,
		`SELECT id FROM memories WHERE project_id = ? AND path = ? AND status = 'active'`, projectID, path).Scan(&id)
	if err == sql.ErrNoRows {
		return domain.Memory{}, ErrNotFound
	}
	if err != nil {
		return domain.Memory{}, err
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE memories SET pinned = ?, updated_at = ? WHERE id = ?`, boolInt(pinned), now(), id); err != nil {
		return domain.Memory{}, err
	}
	_, _ = s.AppendEvent(ctx, projectID, "", "", "memory.committed", map[string]any{
		"path": path, "pinned": pinned,
	})
	m, _, err := s.MemoryByPath(ctx, projectID, path)
	if err != nil || m == nil {
		return domain.Memory{}, ErrNotFound
	}
	return *m, nil
}

func (s *Store) CreateMemoryChange(ctx context.Context, projectID, summary, ops string) (domain.MemoryChange, error) {
	c := domain.MemoryChange{ID: newID("mch"), ProjectID: projectID, Summary: summary, Ops: ops, Applied: true}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO memory_changes(id, project_id, summary, ops, applied, created_at) VALUES(?,?,?,?,?,?)`,
		c.ID, c.ProjectID, c.Summary, c.Ops, 1, now())
	c.CreatedAt = ParseTime(now())
	return c, err
}

func (s *Store) ListMemoryChanges(ctx context.Context, projectID string, limit int) ([]domain.MemoryChange, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, project_id, summary, ops, applied, created_at FROM memory_changes
		 WHERE project_id = ? ORDER BY created_at DESC LIMIT ?`, projectID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.MemoryChange
	for rows.Next() {
		var c domain.MemoryChange
		var created string
		var applied int
		if err := rows.Scan(&c.ID, &c.ProjectID, &c.Summary, &c.Ops, &applied, &created); err != nil {
			return nil, err
		}
		c.Applied = applied == 1
		c.CreatedAt = ParseTime(created)
		out = append(out, c)
	}
	return out, rows.Err()
}

// MemoryBodies returns path -> current body for active memories.
func (s *Store) MemoryBodies(ctx context.Context, projectID string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT m.path, v.body FROM memories m
		 JOIN memory_versions v ON v.memory_id = m.id AND v.version = m.current_version
		 WHERE m.project_id = ? AND m.status = 'active'`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var path, body string
		if err := rows.Scan(&path, &body); err != nil {
			return nil, err
		}
		out[path] = body
	}
	return out, rows.Err()
}
