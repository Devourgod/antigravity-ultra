package storage

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"agu/internal/domain"
)

const autopilotCols = `a.id, a.project_id, COALESCE(p.name, ''), a.title, a.goal, a.review_prompt, a.status, a.phase,
	a.duration_minutes, a.deadline_at, a.current_round, a.max_rounds, a.review_every, a.model,
	a.active_thread_id, a.build_thread_id, a.review_thread_id, a.last_review_notes, a.consecutive_errors, a.last_summary,
	a.created_at, a.updated_at, a.finished_at`

func scanAutopilot(sc interface{ Scan(...any) error }) (domain.Autopilot, error) {
	var a domain.Autopilot
	var deadline, created, updated string
	var finished sql.NullString
	err := sc.Scan(
		&a.ID, &a.ProjectID, &a.ProjectName, &a.Title, &a.Goal, &a.ReviewPrompt, &a.Status, &a.Phase,
		&a.DurationMinutes, &deadline, &a.CurrentRound, &a.MaxRounds, &a.ReviewEvery, &a.Model,
		&a.ActiveThreadID, &a.BuildThreadID, &a.ReviewThreadID, &a.LastReviewNotes, &a.ConsecutiveErrors, &a.LastSummary,
		&created, &updated, &finished,
	)
	if err != nil {
		return a, err
	}
	a.DeadlineAt = ParseTime(deadline)
	a.CreatedAt = ParseTime(created)
	a.UpdatedAt = ParseTime(updated)
	if finished.Valid && finished.String != "" {
		ts := ParseTime(finished.String)
		a.FinishedAt = &ts
	}
	return a, nil
}

type AutopilotInput struct {
	ProjectID       string
	Title           string
	Goal            string
	ReviewPrompt    string
	DurationMinutes int
	MaxRounds       int
	ReviewEvery     int
	Model           string
}

func (s *Store) CreateAutopilot(ctx context.Context, in AutopilotInput) (domain.Autopilot, error) {
	if in.DurationMinutes <= 0 {
		in.DurationMinutes = 600 // default 10 hours
	}
	if in.DurationMinutes > 24*60 {
		in.DurationMinutes = 24 * 60
	}
	if in.MaxRounds <= 0 {
		in.MaxRounds = 30
	}
	if in.MaxRounds > 80 {
		in.MaxRounds = 80
	}
	if in.ReviewEvery < 0 {
		in.ReviewEvery = 1
	}
	nowTime := time.Now().UTC()
	ts := nowTime.Format(time.RFC3339Nano)
	deadline := nowTime.Add(time.Duration(in.DurationMinutes) * time.Minute)
	id := newID("ap")
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO autopilots(
			id, project_id, title, goal, review_prompt, status, phase, duration_minutes, deadline_at,
			current_round, max_rounds, review_every, model, created_at, updated_at
		) VALUES(?,?,?,?,?,?,?,?,?,0,?,?,?,?,?)`,
		id, in.ProjectID, strings.TrimSpace(in.Title), strings.TrimSpace(in.Goal), strings.TrimSpace(in.ReviewPrompt),
		domain.AutopilotRunning, domain.AutopilotPhaseBuild, in.DurationMinutes,
		deadline.Format(time.RFC3339Nano), in.MaxRounds, in.ReviewEvery,
		strings.TrimSpace(in.Model), ts, ts,
	)
	if err != nil {
		return domain.Autopilot{}, err
	}
	return s.GetAutopilot(ctx, id)
}

func (s *Store) GetAutopilot(ctx context.Context, id string) (domain.Autopilot, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+autopilotCols+` FROM autopilots a LEFT JOIN projects p ON p.id = a.project_id WHERE a.id = ?`, id)
	a, err := scanAutopilot(row)
	if err == sql.ErrNoRows {
		return a, ErrNotFound
	}
	return a, err
}

func (s *Store) ListAutopilots(ctx context.Context, projectID string) ([]domain.Autopilot, error) {
	var rows *sql.Rows
	var err error
	if projectID == "" || projectID == domain.StudioProjectID {
		rows, err = s.db.QueryContext(ctx,
			`SELECT `+autopilotCols+` FROM autopilots a LEFT JOIN projects p ON p.id = a.project_id
			 ORDER BY CASE WHEN a.status IN ('running','paused') THEN 0 ELSE 1 END, a.updated_at DESC LIMIT 40`)
	} else {
		rows, err = s.db.QueryContext(ctx,
			`SELECT `+autopilotCols+` FROM autopilots a LEFT JOIN projects p ON p.id = a.project_id
			 WHERE a.project_id = ?
			 ORDER BY CASE WHEN a.status IN ('running','paused') THEN 0 ELSE 1 END, a.updated_at DESC LIMIT 20`, projectID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Autopilot{}
	for rows.Next() {
		a, err := scanAutopilot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) ListRunningAutopilots(ctx context.Context) ([]domain.Autopilot, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+autopilotCols+` FROM autopilots a LEFT JOIN projects p ON p.id = a.project_id
		 WHERE a.status = 'running' ORDER BY a.created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Autopilot{}
	for rows.Next() {
		a, err := scanAutopilot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) SaveAutopilot(ctx context.Context, a domain.Autopilot) error {
	var fin any
	if a.FinishedAt != nil && !a.FinishedAt.IsZero() {
		fin = a.FinishedAt.UTC().Format(time.RFC3339Nano)
	}
	_, err := s.db.ExecContext(ctx,
		`UPDATE autopilots SET
			title = ?, goal = ?, review_prompt = ?, status = ?, phase = ?, duration_minutes = ?, deadline_at = ?,
			current_round = ?, max_rounds = ?, review_every = ?, model = ?,
			active_thread_id = ?, build_thread_id = ?, review_thread_id = ?, last_review_notes = ?, consecutive_errors = ?, last_summary = ?,
			updated_at = ?, finished_at = ?
		 WHERE id = ?`,
		a.Title, a.Goal, a.ReviewPrompt, a.Status, a.Phase, a.DurationMinutes, a.DeadlineAt.UTC().Format(time.RFC3339Nano),
		a.CurrentRound, a.MaxRounds, a.ReviewEvery, a.Model,
		a.ActiveThreadID, a.BuildThreadID, a.ReviewThreadID, a.LastReviewNotes, a.ConsecutiveErrors, a.LastSummary,
		now(), fin, a.ID,
	)
	return err
}
