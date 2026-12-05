package storage

import (
	"context"
	"database/sql"
	"math"
	"time"

	"agu/internal/domain"
)

func (s *Store) LastMessageRowID(ctx context.Context, threadID string) (int64, error) {
	var id sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT MAX(rowid) FROM messages WHERE thread_id = ?`, threadID).Scan(&id)
	return id.Int64, err
}

// UserMessagesAfter counts user messages that arrived after a turn started.
func (s *Store) UserMessagesAfter(ctx context.Context, threadID string, rowid int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM messages WHERE thread_id = ? AND rowid > ? AND role = 'user'`,
		threadID, rowid).Scan(&n)
	return n, err
}

// UserMessagesAfterList returns the user messages a running turn has not seen.
func (s *Store) UserMessagesAfterList(ctx context.Context, threadID string, rowid int64) ([]domain.Message, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+messageCols+` FROM messages
		 WHERE thread_id = ? AND rowid > ? AND role = 'user' ORDER BY rowid`,
		threadID, rowid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// HasTrailingUserMessage reports whether the newest visible turn belongs to
// the user (no assistant chat/report has answered it yet).
func (s *Store) HasTrailingUserMessage(ctx context.Context, threadID string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `
		SELECT CASE WHEN
			COALESCE((SELECT MAX(rowid) FROM messages WHERE thread_id = ? AND role = 'user'), 0) >
			COALESCE((SELECT MAX(rowid) FROM messages WHERE thread_id = ? AND role = 'assistant' AND kind IN ('chat','report')), 0)
		THEN 1 ELSE 0 END`, threadID, threadID).Scan(&n)
	return n == 1, err
}

// LastTurnStartRowID is the message watermark captured when the newest turn
// began; messages above it arrived while that turn was already running.
func (s *Store) LastTurnStartRowID(ctx context.Context, threadID string) (int64, error) {
	var id sql.NullInt64
	err := s.db.QueryRowContext(ctx,
		`SELECT start_rowid FROM turns WHERE thread_id = ? ORDER BY seq DESC LIMIT 1`, threadID).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return id.Int64, err
}

// RunningTurnStartedAt lets the UI keep a spinner after a reload even when the
// original turn.started event fell out of the event window.
func (s *Store) RunningTurnStartedAt(ctx context.Context, threadID string) (time.Time, bool, error) {
	var started string
	err := s.db.QueryRowContext(ctx,
		`SELECT started_at FROM turns WHERE thread_id = ? AND state = 'running' ORDER BY seq DESC LIMIT 1`,
		threadID).Scan(&started)
	if err == sql.ErrNoRows {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, err
	}
	return ParseTime(started), true, nil
}

// ThreadTiming aggregates executed turn durations for a thread so the UI can display
// how long the latest turn (and cumulative runs) took even after completion.
type ThreadTiming struct {
	LastTurnMs int64 `json:"lastTurnMs"`
	TotalRunMs int64 `json:"totalRunMs"`
	TurnCount  int   `json:"turnCount"`
}

func (s *Store) ThreadTiming(ctx context.Context, threadID string) (ThreadTiming, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT started_at, ended_at FROM turns WHERE thread_id = ? ORDER BY seq ASC`, threadID)
	if err != nil {
		return ThreadTiming{}, err
	}
	defer rows.Close()
	var out ThreadTiming
	for rows.Next() {
		var startedStr string
		var endedStr sql.NullString
		if err := rows.Scan(&startedStr, &endedStr); err != nil {
			return out, err
		}
		out.TurnCount++
		if !endedStr.Valid || endedStr.String == "" {
			continue
		}
		st := ParseTime(startedStr)
		en := ParseTime(endedStr.String)
		if st.IsZero() || en.IsZero() || en.Before(st) {
			continue
		}
		durMs := en.Sub(st).Milliseconds()
		out.LastTurnMs = durMs
		out.TotalRunMs += durMs
	}
	return out, rows.Err()
}

// PopulateMessageDurations attaches each executed turn's duration (in ms) onto
// the assistant reply message(s) emitted by that turn so the UI can display an
// exact per-reply duration right above every message (even across older pages).
func (s *Store) PopulateMessageDurations(ctx context.Context, threadID string, msgs []domain.Message) error {
	if len(msgs) == 0 {
		return nil
	}
	hasAssistant := false
	for _, m := range msgs {
		if m.DurationMs == 0 && m.Role == "assistant" && (m.Kind == "report" || m.Kind == "chat") {
			hasAssistant = true
			break
		}
	}
	if !hasAssistant {
		return nil
	}

	rows, err := s.db.QueryContext(ctx,
		`SELECT seq, state, start_rowid, started_at, ended_at FROM turns WHERE thread_id = ? ORDER BY seq ASC`,
		threadID)
	if err != nil {
		return err
	}
	defer rows.Close()

	type turnSpan struct {
		state      string
		startRowID int64
		endedAt    time.Time
		durMs      int64
	}
	var turns []turnSpan
	for rows.Next() {
		var seq int
		var state, startedStr string
		var startRowID int64
		var endedStr sql.NullString
		if err := rows.Scan(&seq, &state, &startRowID, &startedStr, &endedStr); err != nil {
			return err
		}
		var durMs int64
		var en time.Time
		if endedStr.Valid && endedStr.String != "" {
			st := ParseTime(startedStr)
			en = ParseTime(endedStr.String)
			if !st.IsZero() && !en.IsZero() && !en.Before(st) {
				durMs = en.Sub(st).Milliseconds()
				if durMs == 0 {
					durMs = 1
				}
			}
		}
		turns = append(turns, turnSpan{
			state:      state,
			startRowID: startRowID,
			endedAt:    en,
			durMs:      durMs,
		})
	}
	if err := rows.Err(); err != nil || len(turns) == 0 {
		return err
	}

	for idx := range msgs {
		m := &msgs[idx]
		if m.DurationMs > 0 || m.Role != "assistant" || (m.Kind != "report" && m.Kind != "chat") {
			continue
		}
		var matchedDur int64
		bestDiff := time.Duration(math.MaxInt64)

		// 1. Primary: match by rowid bracket (start_rowid < msg.RowID <= next_start_rowid)
		if m.RowID > 0 {
			for i, tu := range turns {
				if tu.durMs <= 0 || tu.startRowID <= 0 {
					continue
				}
				nextStart := int64(math.MaxInt64)
				for j := i + 1; j < len(turns); j++ {
					if turns[j].startRowID > tu.startRowID {
						nextStart = turns[j].startRowID
						break
					}
				}
				if m.RowID > tu.startRowID && m.RowID <= nextStart {
					diff := m.At.Sub(tu.endedAt)
					if diff < 0 {
						diff = -diff
					}
					if matchedDur == 0 || diff < bestDiff {
						matchedDur = tu.durMs
						bestDiff = diff
					}
				}
			}
		}

		// 2. Fallback for rows without start_rowid: closest ended_at within 30s of msg.At
		if matchedDur == 0 && !m.At.IsZero() {
			fallbackBest := 30 * time.Second
			for _, tu := range turns {
				if tu.durMs <= 0 || tu.endedAt.IsZero() {
					continue
				}
				diff := m.At.Sub(tu.endedAt)
				if diff < 0 {
					diff = -diff
				}
				if diff <= fallbackBest {
					fallbackBest = diff
					matchedDur = tu.durMs
				}
			}
		}

		if matchedDur > 0 {
			m.DurationMs = matchedDur
		}
	}
	return nil
}
