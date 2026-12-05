package storage

import (
	"context"

	"agu/internal/domain"
)

// ThreadMessages reads a thread's transcript newest-first, optionally filtered
// by keyword. It ignores the compaction point: raw history stays readable.
func (s *Store) ThreadMessages(ctx context.Context, threadID, query string, limit, offset int) ([]domain.Message, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	var rows queryRows
	var err error
	if query != "" {
		rows, err = s.db.QueryContext(ctx,
			`SELECT `+messageCols+` FROM messages WHERE thread_id = ? AND body LIKE ?
			 ORDER BY rowid DESC LIMIT ?`, threadID, "%"+query+"%", limit)
	} else {
		rows, err = s.db.QueryContext(ctx,
			`SELECT `+messageCols+` FROM messages WHERE thread_id = ?
			 ORDER BY rowid DESC LIMIT ? OFFSET ?`, threadID, limit, offset)
	}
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

type queryRows interface {
	Next() bool
	Scan(dest ...any) error
	Close() error
	Err() error
}
