package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"agu/internal/domain"
)

func (s *Store) CreatePermission(ctx context.Context, projectID, threadID, toolCallID, title, kind, detail string, options []domain.PermissionOption) (domain.Permission, domain.Event, error) {
	raw, err := json.Marshal(options)
	if err != nil {
		return domain.Permission{}, domain.Event{}, err
	}
	ts := now()
	p := domain.Permission{
		ID: newID("prm"), ProjectID: projectID, ThreadID: threadID,
		ToolCallID: toolCallID, Title: title, Kind: kind, Detail: detail,
		Options: string(raw), Status: "pending", CreatedAt: ParseTime(ts),
	}
	var ev domain.Event
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO permissions(id, project_id, thread_id, tool_call_id, title, kind, detail, options, status, created_at)
			 VALUES(?,?,?,?,?,?,?,?,?,?)`,
			p.ID, p.ProjectID, p.ThreadID, p.ToolCallID, p.Title, p.Kind, p.Detail, p.Options, p.Status, ts); err != nil {
			return err
		}
		seq, err := appendEventTx(ctx, tx, projectID, threadID, "", "permission.requested", p)
		if err != nil {
			return err
		}
		ev = domain.Event{
			ProjectID: projectID, Seq: seq, ThreadID: threadID,
			Type: "permission.requested", Payload: payloadJSON(p), At: ParseTime(ts),
		}
		return nil
	})
	return p, ev, err
}

func (s *Store) GetPermission(ctx context.Context, id string) (domain.Permission, error) {
	var p domain.Permission
	var created string
	var decided sql.NullString
	err := s.db.QueryRowContext(ctx,
		`SELECT id, project_id, thread_id, tool_call_id, title, kind, detail, options, chosen_option, status, created_at, decided_at
		 FROM permissions WHERE id = ?`, id).
		Scan(&p.ID, &p.ProjectID, &p.ThreadID, &p.ToolCallID, &p.Title, &p.Kind, &p.Detail, &p.Options,
			&p.ChosenOption, &p.Status, &created, &decided)
	if err == sql.ErrNoRows {
		return p, ErrNotFound
	}
	p.CreatedAt = ParseTime(created)
	if decided.Valid {
		t := ParseTime(decided.String)
		p.DecidedAt = &t
	}
	return p, err
}

func (s *Store) ListPermissions(ctx context.Context, threadID string, limit int) ([]domain.Permission, error) {
	if limit <= 0 {
		limit = 30
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, project_id, thread_id, tool_call_id, title, kind, detail, options, chosen_option, status, created_at, decided_at
		 FROM permissions WHERE thread_id = ? ORDER BY created_at LIMIT ?`, threadID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Permission
	for rows.Next() {
		var p domain.Permission
		var created string
		var decided sql.NullString
		if err := rows.Scan(&p.ID, &p.ProjectID, &p.ThreadID, &p.ToolCallID, &p.Title, &p.Kind, &p.Detail, &p.Options,
			&p.ChosenOption, &p.Status, &created, &decided); err != nil {
			return nil, err
		}
		p.CreatedAt = ParseTime(created)
		if decided.Valid {
			t := ParseTime(decided.String)
			p.DecidedAt = &t
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) DecidePermission(ctx context.Context, id, optionID string) (domain.Permission, domain.Event, error) {
	p, err := s.GetPermission(ctx, id)
	if err != nil {
		return p, domain.Event{}, err
	}
	if p.Status != "pending" {
		return p, domain.Event{}, fmt.Errorf("权限请求已处理")
	}
	ts := now()
	var ev domain.Event
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			`UPDATE permissions SET chosen_option = ?, status = 'decided', decided_at = ? WHERE id = ? AND status = 'pending'`,
			optionID, ts, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("权限请求已处理")
		}
		p.ChosenOption = optionID
		p.Status = "decided"
		dt := ParseTime(ts)
		p.DecidedAt = &dt
		seq, err := appendEventTx(ctx, tx, p.ProjectID, p.ThreadID, "", "permission.decided", p)
		if err != nil {
			return err
		}
		ev = domain.Event{
			ProjectID: p.ProjectID, Seq: seq, ThreadID: p.ThreadID,
			Type: "permission.decided", Payload: payloadJSON(p), At: ParseTime(ts),
		}
		return nil
	})
	return p, ev, err
}

func (s *Store) CancelPendingPermissions(ctx context.Context, threadID string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE permissions SET status = 'cancelled', decided_at = ? WHERE thread_id = ? AND status = 'pending'`,
		now(), threadID)
	return err
}
