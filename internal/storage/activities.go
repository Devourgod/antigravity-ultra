package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"agu/internal/domain"
)

type ActivityInput struct {
	ProjectID     string
	ThreadID      string
	TurnID        string
	ExternalID    string
	Kind          string
	Title         string
	Status        string // running | done | error
	InputSummary  string
	OutputSummary string
	Locations     []string
}

func (s *Store) UpsertActivity(ctx context.Context, in ActivityInput) (domain.Activity, domain.Event, error) {
	if in.Kind == "" {
		in.Kind = "other"
	}
	if in.Status == "" {
		in.Status = "running"
	}
	if in.ExternalID == "" {
		in.ExternalID = newID("act")
	}
	locJSON := "[]"
	if len(in.Locations) > 0 {
		if b, err := json.Marshal(in.Locations); err == nil {
			locJSON = string(b)
		}
	}
	var act domain.Activity
	var ev domain.Event
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		var existingID, existingKind, existingTitle, existingIn, existingOut, existingLoc, startedAt string
		err := tx.QueryRowContext(ctx,
			`SELECT id, kind, title, input_summary, output_summary, locations, started_at
			 FROM activities WHERE thread_id = ? AND external_id = ?`,
			in.ThreadID, in.ExternalID).Scan(&existingID, &existingKind, &existingTitle, &existingIn, &existingOut, &existingLoc, &startedAt)

		ts := now()
		var ended sql.NullString
		if in.Status == "done" || in.Status == "error" {
			ended = sql.NullString{String: ts, Valid: true}
		}

		if err == sql.ErrNoRows {
			act = domain.Activity{
				ID: newID("act"), ProjectID: in.ProjectID, ThreadID: in.ThreadID, TurnID: in.TurnID,
				ExternalID: in.ExternalID, Kind: in.Kind, Title: in.Title, Status: in.Status,
				InputSummary: in.InputSummary, OutputSummary: in.OutputSummary, Locations: locJSON,
				StartedAt: ParseTime(ts),
			}
			if ended.Valid {
				t := ParseTime(ts)
				act.EndedAt = &t
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO activities(id, project_id, thread_id, turn_id, external_id, kind, title, status, input_summary, output_summary, locations, started_at, ended_at)
				 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				act.ID, act.ProjectID, act.ThreadID, act.TurnID, act.ExternalID, act.Kind, act.Title, act.Status,
				act.InputSummary, act.OutputSummary, act.Locations, ts, ended); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else {
			kind := firstVal(in.Kind, existingKind)
			if in.Kind == "other" && existingKind != "" && existingKind != "other" {
				kind = existingKind
			}
			title := firstVal(in.Title, existingTitle)
			inSum := firstVal(in.InputSummary, existingIn)
			outSum := firstVal(in.OutputSummary, existingOut)
			locs := existingLoc
			if len(in.Locations) > 0 {
				locs = locJSON
			}
			if _, err := tx.ExecContext(ctx,
				`UPDATE activities SET kind = ?, title = ?, status = ?, input_summary = ?, output_summary = ?, locations = ?,
				     ended_at = COALESCE(?, ended_at)
				 WHERE id = ?`,
				kind, title, in.Status, inSum, outSum, locs, ended, existingID); err != nil {
				return err
			}
			act = domain.Activity{
				ID: existingID, ProjectID: in.ProjectID, ThreadID: in.ThreadID, TurnID: in.TurnID,
				ExternalID: in.ExternalID, Kind: kind, Title: title, Status: in.Status,
				InputSummary: inSum, OutputSummary: outSum, Locations: locs,
				StartedAt: ParseTime(startedAt),
			}
			if ended.Valid {
				t := ParseTime(ts)
				act.EndedAt = &t
			}
		}

		seq, err := appendEventTx(ctx, tx, in.ProjectID, in.ThreadID, in.TurnID, "activity.upsert", act)
		if err != nil {
			return err
		}
		ev = domain.Event{
			ProjectID: in.ProjectID, Seq: seq, ThreadID: in.ThreadID, TurnID: in.TurnID,
			Type: "activity.upsert", Payload: payloadJSON(act), At: ParseTime(ts),
		}
		return nil
	})
	return act, ev, err
}

func (s *Store) ListActivities(ctx context.Context, threadID string, limit int) ([]domain.Activity, error) {
	if limit <= 0 || limit > 400 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, project_id, thread_id, turn_id, external_id, kind, title, status, input_summary, output_summary, locations, started_at, ended_at
		 FROM activities WHERE thread_id = ? ORDER BY rowid DESC LIMIT ?`, threadID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Activity
	for rows.Next() {
		var a domain.Activity
		var started string
		var ended sql.NullString
		if err := rows.Scan(&a.ID, &a.ProjectID, &a.ThreadID, &a.TurnID, &a.ExternalID, &a.Kind, &a.Title,
			&a.Status, &a.InputSummary, &a.OutputSummary, &a.Locations, &started, &ended); err != nil {
			return nil, err
		}
		a.StartedAt = ParseTime(started)
		if ended.Valid {
			t := ParseTime(ended.String)
			a.EndedAt = &t
		}
		out = append(out, a)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, rows.Err()
}

func (s *Store) ListActivitiesPage(ctx context.Context, threadID string, offset, limit int) ([]domain.Activity, int, error) {
	if limit <= 0 || limit > 200 {
		limit = 60
	}
	if offset < 0 {
		offset = 0
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM activities WHERE thread_id = ?`, threadID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, project_id, thread_id, turn_id, external_id, kind, title, status, input_summary, output_summary, locations, started_at, ended_at
		 FROM activities WHERE thread_id = ? ORDER BY rowid ASC LIMIT ? OFFSET ?`, threadID, limit, offset)
	if err != nil {
		return nil, total, err
	}
	defer rows.Close()
	out := []domain.Activity{}
	for rows.Next() {
		var a domain.Activity
		var started string
		var ended sql.NullString
		if err := rows.Scan(&a.ID, &a.ProjectID, &a.ThreadID, &a.TurnID, &a.ExternalID, &a.Kind, &a.Title,
			&a.Status, &a.InputSummary, &a.OutputSummary, &a.Locations, &started, &ended); err != nil {
			return nil, total, err
		}
		a.StartedAt = ParseTime(started)
		if ended.Valid {
			t := ParseTime(ended.String)
			a.EndedAt = &t
		}
		out = append(out, a)
	}
	return out, total, rows.Err()
}

func (s *Store) ListRunningActivities(ctx context.Context, threadID string) ([]domain.Activity, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, project_id, thread_id, turn_id, external_id, kind, title, status, input_summary, output_summary, locations, started_at, ended_at
		 FROM activities WHERE thread_id = ? AND status = 'running' ORDER BY rowid ASC LIMIT 20`, threadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Activity{}
	for rows.Next() {
		var a domain.Activity
		var started string
		var ended sql.NullString
		if err := rows.Scan(&a.ID, &a.ProjectID, &a.ThreadID, &a.TurnID, &a.ExternalID, &a.Kind, &a.Title,
			&a.Status, &a.InputSummary, &a.OutputSummary, &a.Locations, &started, &ended); err != nil {
			return nil, err
		}
		a.StartedAt = ParseTime(started)
		if ended.Valid {
			t := ParseTime(ended.String)
			a.EndedAt = &t
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) SummarizeActivities(ctx context.Context, threadID string) (domain.ActivitySummary, error) {
	var sum domain.ActivitySummary
	rows, err := s.db.QueryContext(ctx,
		`SELECT kind, status, COUNT(*) FROM activities WHERE thread_id = ? GROUP BY kind, status`, threadID)
	if err != nil {
		return sum, err
	}
	for rows.Next() {
		var kind, status string
		var n int
		if err := rows.Scan(&kind, &status, &n); err != nil {
			rows.Close()
			return sum, err
		}
		sum.Total += n
		switch status {
		case "running":
			sum.Running += n
		case "error":
			sum.Error += n
		default:
			sum.Done += n
		}
		switch kind {
		case "read":
			sum.Read += n
		case "edit":
			sum.Edit += n
		case "command":
			sum.Command += n
		case "search":
			sum.Search += n
		case "mcp":
			sum.MCP += n
		}
	}
	rows.Close()
	if sum.Total > 0 {
		_ = s.db.QueryRowContext(ctx,
			`SELECT title, kind FROM activities WHERE thread_id = ? ORDER BY rowid DESC LIMIT 1`,
			threadID).Scan(&sum.LatestTitle, &sum.LatestKind)
	}
	return sum, nil
}

func (s *Store) FinishRunningActivities(ctx context.Context, threadID, finalStatus string) error {
	if finalStatus == "" {
		finalStatus = "done"
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE activities SET status = ?, ended_at = COALESCE(ended_at, ?)
		 WHERE thread_id = ? AND status = 'running'`, finalStatus, now(), threadID)
	return err
}

func firstVal(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}
