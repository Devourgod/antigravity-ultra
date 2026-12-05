package storage

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"agu/internal/domain"
)

const DefaultMemoryIndexBudgetBytes = 16 * 1024

type MemoryIndexStats struct {
	Bytes        int  `json:"bytes"`
	BudgetBytes  int  `json:"budgetBytes"`
	TotalCount   int  `json:"totalCount"`
	PinnedCount  int  `json:"pinnedCount"`
	TopicCount   int  `json:"topicCount"`
	OmittedCount int  `json:"omittedCount"`
	NeedsCurator bool `json:"needsCurator"`
}

// MemoryIndex renders the always-injected entry list, never the bodies, capped by budget.
// Pinned entries are project principles and always come first.
func (s *Store) MemoryIndex(ctx context.Context, projectID string, limit int) (string, error) {
	text, _, err := s.MemoryIndexWithStats(ctx, projectID, limit, DefaultMemoryIndexBudgetBytes)
	return text, err
}

// MemoryIndexWithStats builds the compact MEMORY.md pointer index within `budgetBytes`
// and reports usage metrics so the UI and auto-curator can keep memory lean.
func (s *Store) MemoryIndexWithStats(ctx context.Context, projectID string, limit int, budgetBytes int) (string, MemoryIndexStats, error) {
	if budgetBytes <= 0 {
		budgetBytes = DefaultMemoryIndexBudgetBytes
	}
	stats := MemoryIndexStats{BudgetBytes: budgetBytes}
	mems, err := s.ListMemories(ctx, projectID)
	if err != nil {
		return "", stats, err
	}
	if limit <= 0 {
		limit = 200
	}
	if len(mems) == 0 {
		return "（暂无项目记忆）", stats, nil
	}
	var pinned, others []domain.Memory
	for _, m := range mems {
		if m.Pinned {
			pinned = append(pinned, m)
		} else {
			others = append(others, m)
		}
	}
	stats.TotalCount = len(mems)
	stats.PinnedCount = len(pinned)
	stats.TopicCount = len(others)

	compactOneLine := func(raw string, maxRunes int) string {
		s := strings.Join(strings.Fields(strings.ReplaceAll(raw, "\r\n", "\n")), " ")
		if utf8.RuneCountInString(s) <= maxRunes {
			return s
		}
		r := []rune(s)
		return string(r[:maxRunes]) + "…"
	}

	formatEntry := func(m domain.Memory) string {
		line := "- " + m.Path
		title := compactOneLine(m.Title, 44)
		detail := strings.TrimSpace(m.AppliesWhen)
		if detail == "" {
			detail = strings.TrimSpace(m.Summary)
		}
		if title != "" && title != m.Path {
			line += "（" + title + "）"
		}
		if detail != "" {
			line += " — " + compactOneLine(detail, 120)
		}
		return line + "\n"
	}

	var b []byte
	if len(pinned) > 0 {
		b = append(b, "项目基准（常驻，所有会话必读）：\n"...)
		for _, m := range pinned {
			line := formatEntry(m)
			if len(b)+len(line) > budgetBytes && len(b) > 0 {
				stats.OmittedCount++
				continue
			}
			b = append(b, line...)
		}
		b = append(b, "\n"...)
	}
	if len(others) > 0 {
		header := "项目主题记忆索引（按需用 read_memory 读取正文）：\n"
		if len(b)+len(header) <= budgetBytes {
			b = append(b, header...)
		}
		shown := 0
		for _, m := range others {
			if shown >= limit {
				stats.OmittedCount += len(others) - shown
				break
			}
			line := formatEntry(m)
			if len(b)+len(line) > budgetBytes {
				stats.OmittedCount += len(others) - shown
				break
			}
			b = append(b, line...)
			shown++
		}
		if stats.OmittedCount > 0 {
			b = append(b, "…（其余条目超出索引预算已省略，可用 search_memory 检索）\n"...)
		}
	}
	stats.Bytes = len(b)
	stats.NeedsCurator = stats.Bytes >= (budgetBytes*80)/100 || stats.OmittedCount > 0
	return string(b), stats, nil
}

// PinnedMemoryBlock returns the full bodies of all pinned (always-on) project
// memories within budgetBytes so Coordinator and Session Lead can follow core
// project rules immediately on round 0 without burning extra read_memory rounds.
func (s *Store) PinnedMemoryBlock(ctx context.Context, projectID string, budgetBytes int) (string, error) {
	if budgetBytes <= 0 {
		budgetBytes = 6000
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT m.path, m.title, COALESCE(v.body, '')
		 FROM memories m
		 LEFT JOIN memory_versions v ON v.memory_id = m.id AND v.version = m.current_version
		 WHERE m.project_id = ? AND m.status = 'active' AND m.pinned = 1
		 ORDER BY m.updated_at DESC`, projectID)
	if err != nil {
		return "", err
	}
	defer rows.Close()

	var b strings.Builder
	count := 0
	for rows.Next() {
		var path, title, body string
		if err := rows.Scan(&path, &title, &body); err != nil {
			return "", err
		}
		body = strings.TrimSpace(body)
		if body == "" {
			continue
		}
		if len(body) > 2200 {
			body = clipUTF8Bytes(body, 2200) + "…"
		}
		header := "### " + path
		if strings.TrimSpace(title) != "" && title != path {
			header += "（" + strings.TrimSpace(title) + "）"
		}
		entry := header + "\n" + body + "\n\n"
		if count > 0 && b.Len()+len(entry) > budgetBytes {
			break
		}
		if count == 0 {
			b.WriteString("项目置顶核心规范正文（已直接注入本轮上下文，请直接遵守，无需再调用 read_memory 重复读取）：\n\n")
		}
		b.WriteString(entry)
		count++
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return strings.TrimSpace(b.String()), nil
}

func clipUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := 0
	for i := range s {
		if i > maxBytes {
			return s[:n]
		}
		n = i
	}
	return s[:n]
}

func (s *Store) TouchMemory(ctx context.Context, projectID, path string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE memories SET use_count = use_count + 1, last_used_at = ? WHERE project_id = ? AND path = ?`,
		now(), projectID, path)
	return err
}

type MemoryHit struct {
	Path        string `json:"path"`
	Title       string `json:"title"`
	AppliesWhen string `json:"appliesWhen"`
	Body        string `json:"body"`
	Pinned      bool   `json:"pinned"`
}

func (s *Store) SearchMemory(ctx context.Context, projectID, query string, limit int) ([]MemoryHit, error) {
	return s.SearchMemoryWithGlobal(ctx, projectID, false, query, limit)
}

func (s *Store) SearchMemoryWithGlobal(ctx context.Context, projectID string, includeGlobal bool, query string, limit int) ([]MemoryHit, error) {
	if limit <= 0 || limit > 50 {
		limit = 12
	}
	like := "%" + query + "%"
	queryOne := func(pid, prefix string, lim int) ([]MemoryHit, error) {
		rows, err := s.db.QueryContext(ctx,
			`SELECT m.path, m.title, m.applies_when, v.body, m.pinned
			 FROM memories m JOIN memory_versions v ON v.memory_id = m.id AND v.version = m.current_version
			 WHERE m.project_id = ? AND m.status = 'active'
			   AND (m.title LIKE ? OR m.path LIKE ? OR m.applies_when LIKE ? OR v.body LIKE ?)
			 ORDER BY m.pinned DESC, m.use_count DESC, m.updated_at DESC LIMIT ?`,
			pid, like, like, like, like, lim)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []MemoryHit
		for rows.Next() {
			var h MemoryHit
			var pinned int
			if err := rows.Scan(&h.Path, &h.Title, &h.AppliesWhen, &h.Body, &pinned); err != nil {
				return nil, err
			}
			h.Path = prefix + h.Path
			h.Pinned = pinned == 1
			out = append(out, h)
		}
		return out, rows.Err()
	}

	out, err := queryOne(projectID, "", limit)
	if err != nil {
		return nil, err
	}
	if includeGlobal && projectID != domain.StudioProjectID && len(out) < limit {
		gHits, err := queryOne(domain.StudioProjectID, "global:", limit-len(out))
		if err == nil {
			out = append(out, gHits...)
		}
	}
	return out, nil
}

// GlobalMemoryIndex renders the compact studio-wide shared memory index (paths prefixed with `global:`)
// so inheriting projects can discover cross-project lessons (e.g. TapTap pitfalls) without prompt bloat.
func (s *Store) GlobalMemoryIndex(ctx context.Context, budgetBytes int) (string, MemoryIndexStats, error) {
	if budgetBytes <= 0 {
		budgetBytes = 4096
	}
	stats := MemoryIndexStats{BudgetBytes: budgetBytes}
	mems, err := s.ListMemories(ctx, domain.StudioProjectID)
	if err != nil || len(mems) == 0 {
		return "", stats, err
	}
	var pinned, others []domain.Memory
	for _, m := range mems {
		if m.Pinned {
			pinned = append(pinned, m)
		} else {
			others = append(others, m)
		}
	}
	stats.TotalCount = len(mems)
	stats.PinnedCount = len(pinned)
	stats.TopicCount = len(others)

	compactOneLine := func(raw string, maxRunes int) string {
		s := strings.Join(strings.Fields(strings.ReplaceAll(raw, "\r\n", "\n")), " ")
		if utf8.RuneCountInString(s) <= maxRunes {
			return s
		}
		r := []rune(s)
		return string(r[:maxRunes]) + "…"
	}
	formatEntry := func(m domain.Memory) string {
		line := "- global:" + m.Path
		title := compactOneLine(m.Title, 44)
		detail := strings.TrimSpace(m.AppliesWhen)
		if detail == "" {
			detail = strings.TrimSpace(m.Summary)
		}
		if title != "" && title != m.Path {
			line += "（" + title + "）"
		}
		if detail != "" {
			line += " — " + compactOneLine(detail, 110)
		}
		return line + "\n"
	}

	var b []byte
	header := "工作室全局公共记忆索引（跨项目通用经验，按需用 read_memory / agu_read_memory 传 global:<path> 查阅正文）：\n"
	b = append(b, header...)
	for _, list := range [][]domain.Memory{pinned, others} {
		for _, m := range list {
			line := formatEntry(m)
			if len(b)+len(line) > budgetBytes {
				stats.OmittedCount++
				continue
			}
			b = append(b, line...)
		}
	}
	stats.Bytes = len(b)
	return strings.TrimSpace(string(b)), stats, nil
}

// GlobalPinnedMemoryBlock returns the compact full bodies of studio-wide pinned rules.
func (s *Store) GlobalPinnedMemoryBlock(ctx context.Context, budgetBytes int) (string, error) {
	if budgetBytes <= 0 {
		budgetBytes = 2400
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT m.path, m.title, COALESCE(v.body, '')
		 FROM memories m
		 LEFT JOIN memory_versions v ON v.memory_id = m.id AND v.version = m.current_version
		 WHERE m.project_id = ? AND m.status = 'active' AND m.pinned = 1
		 ORDER BY m.updated_at DESC`, domain.StudioProjectID)
	if err != nil {
		return "", err
	}
	defer rows.Close()

	var b strings.Builder
	count := 0
	for rows.Next() {
		var path, title, body string
		if err := rows.Scan(&path, &title, &body); err != nil {
			return "", err
		}
		body = strings.TrimSpace(body)
		if body == "" {
			continue
		}
		if len(body) > 1200 {
			body = clipUTF8Bytes(body, 1200) + "…"
		}
		header := "### global:" + path
		if strings.TrimSpace(title) != "" && title != path {
			header += "（" + strings.TrimSpace(title) + "）"
		}
		entry := header + "\n" + body + "\n\n"
		if count > 0 && b.Len()+len(entry) > budgetBytes {
			break
		}
		if count == 0 {
			b.WriteString("工作室全局置顶规范（跨所有继承项目生效，请直接遵守）：\n\n")
		}
		b.WriteString(entry)
		count++
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return strings.TrimSpace(b.String()), nil
}

// PromoteMemoryToGlobal copies an active project memory into Studio HQ's Global Shared Memory.
func (s *Store) PromoteMemoryToGlobal(ctx context.Context, srcProjectID, srcPath, dstPath string, pinnedOverride *bool) (domain.Memory, error) {
	if _, err := s.EnsureStudioProject(ctx, ""); err != nil {
		return domain.Memory{}, err
	}
	m, v, err := s.MemoryByPath(ctx, srcProjectID, srcPath)
	if err != nil {
		return domain.Memory{}, err
	}
	if m == nil || v == nil {
		return domain.Memory{}, ErrNotFound
	}
	targetPath := strings.TrimSpace(dstPath)
	if targetPath == "" {
		targetPath = m.Path
	}
	pinned := m.Pinned
	if pinnedOverride != nil {
		pinned = *pinnedOverride
	}
	srcBytes, _ := json.Marshal([]string{"project:" + srcProjectID + ":" + m.Path})
	srcRef := string(srcBytes)
	return s.WriteMemory(ctx, domain.StudioProjectID, targetPath, m.Title, m.AppliesWhen, v.Body, srcRef, "user", pinned, "user")
}

// SearchHistory finds what the user actually said, across all sessions.
func (s *Store) SearchHistory(ctx context.Context, projectID, query string, limit int) ([]domain.Message, error) {
	if limit <= 0 || limit > 50 {
		limit = 12
	}
	like := "%" + query + "%"
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, project_id, thread_id, role, kind, body, at FROM messages
		 WHERE project_id = ? AND kind IN ('chat', 'report', 'note')
		   AND body LIKE ? ORDER BY rowid DESC LIMIT ?`, projectID, like, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Message
	for rows.Next() {
		var m domain.Message
		var at string
		if err := rows.Scan(&m.ID, &m.ProjectID, &m.ThreadID, &m.Role, &m.Kind, &m.Body, &at); err != nil {
			return nil, err
		}
		m.At = ParseTime(at)
		out = append(out, m)
	}
	return out, rows.Err()
}
