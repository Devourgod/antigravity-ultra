package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"agu/internal/domain"
)

func payloadJSON(v any) string {
	if v == nil {
		return "{}"
	}
	switch t := v.(type) {
	case string:
		if t == "" {
			return "{}"
		}
		return t
	case []byte:
		return string(t)
	case json.RawMessage:
		return string(t)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func appendEventTx(ctx context.Context, tx *sql.Tx, projectID, threadID, turnID, typ string, payload any) (int64, error) {
	var seq int64
	if err := tx.QueryRowContext(ctx,
		`UPDATE projects SET last_seq = last_seq + 1 WHERE id = ? RETURNING last_seq`,
		projectID).Scan(&seq); err != nil {
		return 0, err
	}
	_, err := tx.ExecContext(ctx,
		`INSERT INTO events(id, project_id, seq, thread_id, turn_id, type, payload, at)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
		newID("evt"), projectID, seq, threadID, turnID, typ, payloadJSON(payload), now())
	if err != nil {
		return 0, err
	}
	return seq, nil
}

// AppendEvent is the only way state changes become visible to clients.
func (s *Store) AppendEvent(ctx context.Context, projectID, threadID, turnID, typ string, payload any) (domain.Event, error) {
	var ev domain.Event
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		seq, err := appendEventTx(ctx, tx, projectID, threadID, turnID, typ, payload)
		if err != nil {
			return err
		}
		ev = domain.Event{
			ProjectID: projectID,
			Seq:       seq,
			ThreadID:  threadID,
			TurnID:    turnID,
			Type:      typ,
			Payload:   payloadJSON(payload),
			At:        ParseTime(now()),
		}
		return nil
	})
	return ev, err
}

func (s *Store) ListEvents(ctx context.Context, projectID string, after int64, limit int) ([]domain.Event, error) {
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, project_id, seq, thread_id, turn_id, type, payload, at
		 FROM events WHERE project_id = ? AND seq > ? ORDER BY seq LIMIT ?`,
		projectID, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]domain.Event, 0, limit)
	for rows.Next() {
		var e domain.Event
		var at string
		if err := rows.Scan(&e.ID, &e.ProjectID, &e.Seq, &e.ThreadID, &e.TurnID, &e.Type, &e.Payload, &at); err != nil {
			return nil, err
		}
		e.At = ParseTime(at)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) LastEventSeq(ctx context.Context, projectID string) (int64, error) {
	var seq int64
	err := s.db.QueryRowContext(ctx, `SELECT last_seq FROM projects WHERE id = ?`, projectID).Scan(&seq)
	if err == sql.ErrNoRows {
		return 0, fmt.Errorf("项目不存在: %s", projectID)
	}
	return seq, err
}
