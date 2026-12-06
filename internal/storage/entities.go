package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"agu/internal/domain"
)

var (
	ErrNotFound     = errors.New("对象不存在")
	ErrStaleVersion = errors.New("版本已失效，请重新读取后再提交")
)

// ---------- projects ----------

const projectCols = `id, name, root, goal, instructions, kind, inherit_global_memory, home_node, last_seq, created_at`

func scanProject(sc interface{ Scan(...any) error }) (domain.Project, error) {
	var p domain.Project
	var created string
	var inherit int
	if err := sc.Scan(&p.ID, &p.Name, &p.Root, &p.Goal, &p.Instructions, &p.Kind, &inherit, &p.HomeNode, &p.LastSeq, &created); err != nil {
		return p, err
	}
	if p.Kind == "" {
		p.Kind = domain.ProjectKindRegular
	}
	p.InheritGlobalMemory = inherit != 0
	p.CreatedAt = ParseTime(created)
	return p, nil
}

func (s *Store) CreateProject(ctx context.Context, name, root, goal, instructions string, inheritGlobal ...bool) (domain.Project, error) {
	inherit := true
	if len(inheritGlobal) > 0 {
		inherit = inheritGlobal[0]
	}
	p := domain.Project{
		ID:                  newID("prj"),
		Name:                name,
		Root:                root,
		Goal:                goal,
		Instructions:        instructions,
		Kind:                domain.ProjectKindRegular,
		InheritGlobalMemory: inherit,
		HomeNode:            "local",
		CreatedAt:           ParseTime(now()),
	}
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO projects(id, name, root, goal, instructions, kind, inherit_global_memory, home_node, created_at) VALUES(?,?,?,?,?,?,?,?,?)`,
			p.ID, p.Name, p.Root, p.Goal, instructions, p.Kind, boolInt(p.InheritGlobalMemory), p.HomeNode, now()); err != nil {
			return err
		}
		coordinatorID := newID("thd")
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO threads(id, project_id, kind, title, mode, status, resolution, exec_mode, created_at, updated_at)
			 VALUES(?, ?, 'coordinator', '协调入口', 'work', 'running', 'open', 'direct', ?, ?)`,
			coordinatorID, p.ID, now(), now()); err != nil {
			return err
		}
		_, err := appendEventTx(ctx, tx, p.ID, coordinatorID, "", "project.created",
			map[string]string{"name": name, "root": root})
		return err
	})
	return p, err
}

// EnsureStudioProject idempotently provisions the built-in Studio HQ project
// (prj_studio_hq), which owns both the cross-project Studio Coordinator and Global Shared Memories.
func (s *Store) EnsureStudioProject(ctx context.Context, fallbackRoot string) (domain.Project, error) {
	if existing, err := s.GetProject(ctx, domain.StudioProjectID); err == nil {
		return existing, nil
	}
	root := s.inferStudioRoot(ctx, fallbackRoot)
	p := domain.Project{
		ID:                  domain.StudioProjectID,
		Name:                "工作室总控",
		Root:                root,
		Goal:                "跨项目统筹、盘点各游戏进度、克隆/初始化新项目、维护工作室全局公共记忆与公共基建",
		Instructions:        "",
		Kind:                domain.ProjectKindStudio,
		InheritGlobalMemory: false,
		HomeNode:            "local",
		CreatedAt:           ParseTime(now()),
	}
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM projects WHERE id = ?`, domain.StudioProjectID).Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			return nil
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO projects(id, name, root, goal, instructions, kind, inherit_global_memory, home_node, created_at) VALUES(?,?,?,?,?,?,?,?,?)`,
			p.ID, p.Name, p.Root, p.Goal, p.Instructions, p.Kind, 0, p.HomeNode, now()); err != nil {
			return err
		}
		coordinatorID := newID("thd")
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO threads(id, project_id, kind, title, mode, status, resolution, exec_mode, created_at, updated_at)
			 VALUES(?, ?, 'coordinator', '总控入口', 'work', 'running', 'open', 'direct', ?, ?)`,
			coordinatorID, p.ID, now(), now()); err != nil {
			return err
		}
		_, err := appendEventTx(ctx, tx, p.ID, coordinatorID, "", "project.created",
			map[string]string{"name": p.Name, "root": p.Root, "kind": p.Kind})
		return err
	})
	if err != nil {
		return domain.Project{}, err
	}
	return s.GetProject(ctx, domain.StudioProjectID)
}

func (s *Store) inferStudioRoot(ctx context.Context, fallbackRoot string) string {
	projects, _ := s.ListProjects(ctx)
	// Find the deepest common existing parent directory across regular projects on the most common volume.
	byVol := map[string][]string{}
	for _, prj := range projects {
		r := strings.TrimSpace(prj.Root)
		if r == "" {
			continue
		}
		abs, err := filepath.Abs(r)
		if err != nil {
			continue
		}
		if info, err := os.Stat(abs); err != nil || !info.IsDir() {
			continue
		}
		vol := strings.ToUpper(filepath.VolumeName(abs))
		byVol[vol] = append(byVol[vol], abs)
	}
	var bestRoots []string
	for _, list := range byVol {
		if len(list) > len(bestRoots) {
			bestRoots = list
		}
	}
	if len(bestRoots) == 1 {
		parent := filepath.Dir(bestRoots[0])
		if info, err := os.Stat(parent); err == nil && info.IsDir() {
			return parent
		}
		return bestRoots[0]
	}
	if len(bestRoots) >= 2 {
		cur := bestRoots[0]
		for _, other := range bestRoots[1:] {
			cur = commonAncestorDir(cur, other)
		}
		if cur != "" {
			if info, err := os.Stat(cur); err == nil && info.IsDir() {
				return cur
			}
		}
	}
	if strings.TrimSpace(fallbackRoot) != "" {
		if abs, err := filepath.Abs(fallbackRoot); err == nil {
			return abs
		}
	}
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return "."
}

func commonAncestorDir(a, b string) string {
	aParts := strings.Split(filepath.Clean(a), string(filepath.Separator))
	bParts := strings.Split(filepath.Clean(b), string(filepath.Separator))
	var common []string
	for i := 0; i < len(aParts) && i < len(bParts); i++ {
		if !strings.EqualFold(aParts[i], bParts[i]) {
			break
		}
		common = append(common, aParts[i])
	}
	if len(common) == 0 {
		return ""
	}
	joined := strings.Join(common, string(filepath.Separator))
	if strings.HasSuffix(joined, ":") {
		joined += string(filepath.Separator)
	}
	return joined
}

func (s *Store) GetProject(ctx context.Context, id string) (domain.Project, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+projectCols+` FROM projects WHERE id = ?`, id)
	p, err := scanProject(row)
	if err == sql.ErrNoRows {
		return p, ErrNotFound
	}
	if err != nil {
		return p, err
	}
	if roots, rerr := s.ProjectNodeRoots(ctx, p.ID); rerr == nil && len(roots) > 0 {
		p.NodeRoots = roots
	}
	return p, nil
}

func (s *Store) ListProjects(ctx context.Context) ([]domain.Project, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+projectCols+` FROM projects WHERE kind <> ? ORDER BY created_at`, domain.ProjectKindStudio)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) > 0 {
		if allRoots, rerr := s.allProjectNodeRoots(ctx); rerr == nil && len(allRoots) > 0 {
			for i := range out {
				if roots := allRoots[out[i].ID]; len(roots) > 0 {
					out[i].NodeRoots = roots
				}
			}
		}
	}
	return out, nil
}

func (s *Store) UpdateProject(ctx context.Context, id, name, goal, instructions string) error {
	cur, err := s.GetProject(ctx, id)
	if err != nil {
		return err
	}
	return s.UpdateProjectFields(ctx, id, name, cur.Root, goal, instructions, cur.InheritGlobalMemory)
}

func (s *Store) UpdateProjectFields(ctx context.Context, id, name, root, goal, instructions string, inheritGlobal bool) error {
	if id == domain.StudioProjectID {
		inheritGlobal = false
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE projects SET name = ?, root = ?, goal = ?, instructions = ?, inherit_global_memory = ? WHERE id = ?`,
		name, root, goal, instructions, boolInt(inheritGlobal), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	_, err = s.AppendEvent(ctx, id, "", "", "project.updated", map[string]any{
		"name": name, "inheritGlobalMemory": inheritGlobal,
	})
	return err
}

func (s *Store) DeleteProject(ctx context.Context, id string) error {
	if id == domain.StudioProjectID {
		return errors.New("工作室总控为系统内置入口，不可删除")
	}
	return s.withTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM projects WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM jobs WHERE project_id = ?`, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM operations WHERE project_id = ?`, id); err != nil {
			return err
		}
		return nil
	})
}

// ---------- threads ----------

const threadCols = `id, project_id, kind, parent_id, title, mode, status, resolution, exec_mode, workspace_ref, cli_session_id, node_id, engine, model, created_at, updated_at, closed_at`

func scanThread(sc interface{ Scan(...any) error }) (domain.Thread, error) {
	var t domain.Thread
	var created, updated string
	var closed sql.NullString
	err := sc.Scan(&t.ID, &t.ProjectID, &t.Kind, &t.ParentID, &t.Title, &t.Mode, &t.Status, &t.Resolution,
		&t.ExecMode, &t.WorkspaceRef, &t.CLISessionID, &t.NodeID, &t.Engine, &t.Model,
		&created, &updated, &closed)
	if err != nil {
		return t, err
	}
	if strings.TrimSpace(t.NodeID) == "" {
		t.NodeID = domain.LocalNodeID
	}
	t.CreatedAt = ParseTime(created)
	t.UpdatedAt = ParseTime(updated)
	if closed.Valid {
		ts := ParseTime(closed.String)
		t.ClosedAt = &ts
	}
	return t, nil
}

func (s *Store) CoordinatorThread(ctx context.Context, projectID string) (domain.Thread, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT `+threadCols+` FROM threads WHERE project_id = ? AND kind = 'coordinator' LIMIT 1`, projectID)
	t, err := scanThread(row)
	if err == sql.ErrNoRows {
		return t, ErrNotFound
	}
	return t, err
}

func (s *Store) CreateThread(ctx context.Context, projectID, kind, parentID, title, mode string) (domain.Thread, error) {
	return s.CreateThreadWithTarget(ctx, projectID, kind, parentID, title, mode, domain.LocalNodeID, "", "")
}

func (s *Store) CreateThreadWithTarget(ctx context.Context, projectID, kind, parentID, title, mode, nodeID, engine, model string) (domain.Thread, error) {
	if mode == "" {
		mode = domain.ModeWork
	}
	nodeID = strings.TrimSpace(nodeID)
	if nodeID == "" {
		nodeID = domain.LocalNodeID
	}
	engine = normalizeStoredEngine(engine)
	model = strings.TrimSpace(model)
	t := domain.Thread{
		ID: newID("thd"), ProjectID: projectID, Kind: kind, ParentID: parentID,
		Title: title, Mode: mode, Status: domain.StatusQueued, Resolution: domain.ResolutionOpen,
		ExecMode: "direct", NodeID: nodeID, Engine: engine, Model: model,
	}
	tsStr := now()
	ts := ParseTime(tsStr)
	t.CreatedAt, t.UpdatedAt = ts, ts
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			`INSERT INTO threads(id, project_id, kind, parent_id, title, mode, status, resolution, exec_mode, node_id, engine, model, created_at, updated_at)
			 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			t.ID, t.ProjectID, t.Kind, t.ParentID, t.Title, t.Mode, t.Status, t.Resolution, t.ExecMode, t.NodeID, t.Engine, t.Model, tsStr, tsStr)
		if err != nil {
			return err
		}
		_, err = appendEventTx(ctx, tx, projectID, t.ID, "", "thread.created",
			map[string]string{"title": title, "kind": kind, "mode": mode, "parentId": parentID, "nodeId": t.NodeID, "engine": t.Engine})
		return err
	})
	return t, err
}

func (s *Store) GetThread(ctx context.Context, id string) (domain.Thread, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+threadCols+` FROM threads WHERE id = ?`, id)
	t, err := scanThread(row)
	if err == sql.ErrNoRows {
		return t, ErrNotFound
	}
	return t, err
}

func (s *Store) GetThreadByCLISessionID(ctx context.Context, cliSessionID string) (domain.Thread, error) {
	sid := strings.TrimSpace(cliSessionID)
	if sid == "" {
		return domain.Thread{}, ErrNotFound
	}
	row := s.db.QueryRowContext(ctx, `SELECT `+threadCols+` FROM threads WHERE cli_session_id = ? ORDER BY updated_at DESC LIMIT 1`, sid)
	t, err := scanThread(row)
	if err == sql.ErrNoRows {
		return t, ErrNotFound
	}
	return t, err
}

func (s *Store) ListThreads(ctx context.Context, projectID string, includeResolved bool) ([]domain.Thread, error) {
	q := `SELECT ` + threadCols + ` FROM threads WHERE project_id = ? AND kind = 'session'`
	if !includeResolved {
		q += ` AND resolution = 'open'`
	}
	q += ` ORDER BY updated_at DESC, created_at DESC`
	rows, err := s.db.QueryContext(ctx, q, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Thread
	for rows.Next() {
		t, err := scanThread(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) SetThreadMode(ctx context.Context, threadID, mode string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE threads SET mode = ?, updated_at = ? WHERE id = ?`,
		mode, now(), threadID)
	return err
}

func (s *Store) SetThreadStatus(ctx context.Context, threadID, status string) (domain.Event, error) {
	var ev domain.Event
	t, err := s.GetThread(ctx, threadID)
	if err != nil {
		return ev, err
	}
	if t.Status == status {
		return ev, nil
	}
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`UPDATE threads SET status = ?, updated_at = ? WHERE id = ?`,
			status, now(), threadID); err != nil {
			return err
		}
		payload := map[string]string{"from": t.Status, "to": status}
		seq, err := appendEventTx(ctx, tx, t.ProjectID, threadID, "", "thread.status_changed", payload)
		if err != nil {
			return err
		}
		ev = domain.Event{
			ProjectID: t.ProjectID, Seq: seq, ThreadID: threadID,
			Type: "thread.status_changed", Payload: payloadJSON(payload), At: ParseTime(now()),
		}
		return nil
	})
	return ev, err
}

func (s *Store) CompleteThread(ctx context.Context, threadID string) (domain.Event, error) {
	var ev domain.Event
	t, err := s.GetThread(ctx, threadID)
	if err != nil {
		return ev, err
	}
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`UPDATE threads SET status = ?, closed_at = ?, updated_at = ? WHERE id = ?`,
			domain.StatusCompleted, now(), now(), threadID); err != nil {
			return err
		}
		payload := map[string]string{"from": t.Status, "to": domain.StatusCompleted}
		seq, err := appendEventTx(ctx, tx, t.ProjectID, threadID, "", "thread.status_changed", payload)
		if err != nil {
			return err
		}
		ev = domain.Event{
			ProjectID: t.ProjectID, Seq: seq, ThreadID: threadID,
			Type: "thread.status_changed", Payload: payloadJSON(payload), At: ParseTime(now()),
		}
		return nil
	})
	return ev, err
}

func (s *Store) SetResolution(ctx context.Context, threadID, resolution string) (domain.Event, error) {
	var ev domain.Event
	t, err := s.GetThread(ctx, threadID)
	if err != nil {
		return ev, err
	}
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`UPDATE threads SET resolution = ?, updated_at = ? WHERE id = ?`, resolution, now(), threadID); err != nil {
			return err
		}
		payload := map[string]string{"resolution": resolution}
		seq, err := appendEventTx(ctx, tx, t.ProjectID, threadID, "", "thread.resolution_changed", payload)
		if err != nil {
			return err
		}
		ev = domain.Event{
			ProjectID: t.ProjectID, Seq: seq, ThreadID: threadID,
			Type: "thread.resolution_changed", Payload: payloadJSON(payload), At: ParseTime(now()),
		}
		return nil
	})
	return ev, err
}

func (s *Store) SetExecMode(ctx context.Context, threadID, mode string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE threads SET exec_mode = ?, updated_at = ? WHERE id = ?`, mode, now(), threadID)
	return err
}

func (s *Store) SetWorkspaceRef(ctx context.Context, threadID, ref string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE threads SET workspace_ref = ?, updated_at = ? WHERE id = ?`, ref, now(), threadID)
	return err
}

func (s *Store) SetCLISessionID(ctx context.Context, threadID, sessionID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE threads SET cli_session_id = ?, updated_at = ? WHERE id = ?`, sessionID, now(), threadID)
	return err
}

func (s *Store) SetThreadModel(ctx context.Context, threadID, model string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE threads SET model = ?, updated_at = ? WHERE id = ?`, model, now(), threadID)
	return err
}

func (s *Store) TouchThread(ctx context.Context, threadID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE threads SET updated_at = ? WHERE id = ?`, now(), threadID)
	return err
}

func (s *Store) ActiveWriterCount(ctx context.Context, projectID, excludeThreadID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM threads
		 WHERE project_id = ? AND id <> ? AND kind = 'session' AND mode = 'work' AND resolution = 'open'
		   AND status IN ('queued','running','waiting_decision','waiting_permission','waiting_merge','blocked')`,
		projectID, excludeThreadID).Scan(&n)
	return n, err
}

func (s *Store) QueuedSessions(ctx context.Context) ([]domain.Thread, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+threadCols+` FROM threads
		 WHERE kind = 'session' AND status = 'queued' AND resolution = 'open'
		 ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Thread
	for rows.Next() {
		t, err := scanThread(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ---------- turns ----------

func (s *Store) StartTurn(ctx context.Context, threadID, model string) (domain.Turn, error) {
	t := domain.Turn{ID: newID("trn"), ThreadID: threadID, State: "running", Model: model}
	var th domain.Thread
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, `SELECT `+threadCols+` FROM threads WHERE id = ?`, threadID)
		var scanErr error
		th, scanErr = scanThread(row)
		if scanErr != nil {
			return scanErr
		}
		if err := tx.QueryRowContext(ctx,
			`SELECT COALESCE(MAX(seq), 0) + 1 FROM turns WHERE thread_id = ?`, threadID).Scan(&t.Seq); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx,
			`SELECT COALESCE(MAX(rowid), 0) FROM messages WHERE thread_id = ?`, threadID).Scan(&t.StartRowID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO turns(id, thread_id, seq, state, model, start_rowid, started_at) VALUES(?,?,?,?,?,?,?)`,
			t.ID, threadID, t.Seq, t.State, model, t.StartRowID, now()); err != nil {
			return err
		}
		_, err := appendEventTx(ctx, tx, th.ProjectID, threadID, t.ID, "turn.started",
			map[string]any{"seq": t.Seq, "model": model})
		return err
	})
	t.StartedAt = ParseTime(now())
	return t, err
}

func (s *Store) FinishTurn(ctx context.Context, turnID, state string, promptTokens, completionTokens int) error {
	var projectID, threadID string
	return s.withTx(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx,
			`SELECT t.project_id, turns.thread_id
			 FROM turns JOIN threads t ON t.id = turns.thread_id WHERE turns.id = ?`, turnID)
		if err := row.Scan(&projectID, &threadID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE turns SET state = ?, ended_at = ?, prompt_tokens = ?, completion_tokens = ? WHERE id = ?`,
			state, now(), promptTokens, completionTokens, turnID); err != nil {
			return err
		}
		_, err := appendEventTx(ctx, tx, projectID, threadID, turnID, "turn.ended",
			map[string]any{"state": state, "promptTokens": promptTokens, "completionTokens": completionTokens})
		return err
	})
}

func (s *Store) RecoverInterrupted(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, thread_id FROM turns WHERE state = 'running'`)
	if err != nil {
		return nil, err
	}
	type pair struct{ turnID, threadID string }
	var pairs []pair
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.turnID, &p.threadID); err != nil {
			rows.Close()
			return nil, err
		}
		pairs = append(pairs, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	seen := map[string]bool{}
	var threads []string
	for _, p := range pairs {
		if _, err := s.db.ExecContext(ctx,
			`UPDATE turns SET state = 'interrupted', ended_at = ? WHERE id = ?`, now(), p.turnID); err != nil {
			return nil, err
		}
		if !seen[p.threadID] {
			seen[p.threadID] = true
			// Do not revive threads that were explicitly cancelled or resolved before crash.
			if th, terr := s.GetThread(ctx, p.threadID); terr == nil &&
				th.Status != domain.StatusCancelled && th.Resolution != domain.ResolutionResolved {
				threads = append(threads, p.threadID)
			}
		}
	}
	for _, id := range threads {
		_, _ = s.SetThreadStatus(ctx, id, domain.StatusQueued)
		_ = s.FinishRunningActivities(ctx, id, "error")
		_ = s.CancelPendingPermissions(ctx, id)
	}
	rows, err = s.db.QueryContext(ctx,
		`SELECT id FROM threads WHERE status IN (?, ?) AND kind = ? AND resolution != ?`,
		domain.StatusRunning, domain.StatusWaitingPermission, domain.ThreadSession, domain.ResolutionResolved)
	if err != nil {
		return threads, err
	}
	var orphans []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return threads, err
		}
		if !seen[id] {
			orphans = append(orphans, id)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return threads, err
	}
	rows.Close()
	for _, id := range orphans {
		seen[id] = true
		_, _ = s.SetThreadStatus(ctx, id, domain.StatusQueued)
		_ = s.FinishRunningActivities(ctx, id, "error")
		_ = s.CancelPendingPermissions(ctx, id)
		threads = append(threads, id)
	}
	return threads, nil
}

// ---------- messages ----------

const messageCols = `id, project_id, thread_id, role, kind, body, reasoning, refs, attachments, author_name, duration_ms, at, rowid`

type MessageInput struct {
	ProjectID    string
	ThreadID     string
	Role         string
	Kind         string
	Body         string
	Reasoning    string
	Refs         string
	Attachments  string
	AuthorName   string
	DurationMs   int64
	OperationKey string
}

func scanMessage(sc interface{ Scan(...any) error }) (domain.Message, error) {
	var m domain.Message
	var at string
	err := sc.Scan(&m.ID, &m.ProjectID, &m.ThreadID, &m.Role, &m.Kind, &m.Body,
		&m.Reasoning, &m.Refs, &m.Attachments, &m.AuthorName, &m.DurationMs, &at, &m.RowID)
	m.At = ParseTime(at)
	return m, err
}

func (s *Store) AddMessage(ctx context.Context, in MessageInput) (domain.Message, error) {
	if in.Kind == "" {
		in.Kind = "chat"
	}
	if in.Refs == "" {
		in.Refs = "[]"
	}
	if in.Attachments == "" {
		in.Attachments = "[]"
	}
	ts := now()
	m := domain.Message{
		ID: newID("msg"), ProjectID: in.ProjectID, ThreadID: in.ThreadID, Role: in.Role,
		Kind: in.Kind, Body: in.Body, Reasoning: in.Reasoning, Refs: in.Refs,
		Attachments: in.Attachments, AuthorName: strings.TrimSpace(in.AuthorName),
		DurationMs: in.DurationMs, At: ParseTime(ts),
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO messages(id, project_id, thread_id, role, kind, body, reasoning, refs, attachments, author_name, duration_ms, operation_key, at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		m.ID, m.ProjectID, m.ThreadID, m.Role, m.Kind, m.Body, m.Reasoning, m.Refs,
		m.Attachments, m.AuthorName, m.DurationMs, in.OperationKey, ts)
	if err == nil {
		_ = s.TouchThread(ctx, in.ThreadID)
	}
	return m, err
}

func (s *Store) AddMessageOnce(ctx context.Context, in MessageInput) (domain.Message, bool, error) {
	if in.OperationKey != "" {
		var existingID string
		err := s.db.QueryRowContext(ctx,
			`SELECT id FROM messages WHERE operation_key = ?`, in.OperationKey).Scan(&existingID)
		if err == nil {
			m, err := s.GetMessage(ctx, existingID)
			if err != nil {
				return domain.Message{}, false, err
			}
			if m.ProjectID != in.ProjectID || m.ThreadID != in.ThreadID {
				return domain.Message{}, false, ErrStaleVersion
			}
			return m, false, nil
		}
		if err != sql.ErrNoRows {
			return domain.Message{}, false, err
		}
	}
	m, err := s.AddMessage(ctx, in)
	if err != nil && in.OperationKey != "" && strings.Contains(strings.ToLower(err.Error()), "unique") {
		var existingID string
		if qerr := s.db.QueryRowContext(ctx,
			`SELECT id FROM messages WHERE operation_key = ?`, in.OperationKey).Scan(&existingID); qerr == nil {
			existing, gerr := s.GetMessage(ctx, existingID)
			if gerr != nil {
				return domain.Message{}, false, gerr
			}
			if existing.ProjectID != in.ProjectID || existing.ThreadID != in.ThreadID {
				return domain.Message{}, false, ErrStaleVersion
			}
			return existing, false, nil
		}
	}
	return m, err == nil, err
}

func (s *Store) GetMessage(ctx context.Context, id string) (domain.Message, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+messageCols+` FROM messages WHERE id = ?`, id)
	return scanMessage(row)
}

func (s *Store) ListMessages(ctx context.Context, threadID string, limit int) ([]domain.Message, error) {
	msgs, _, _, err := s.ListMessagesPage(ctx, threadID, 0, limit)
	return msgs, err
}

// ListMessagesPage returns up to `limit` messages strictly older than `beforeRowID`
// (or the latest `limit` messages when beforeRowID <= 0) in chronological order,
// along with whether even older messages exist and the oldest returned RowID cursor.
func (s *Store) ListMessagesPage(ctx context.Context, threadID string, beforeRowID int64, limit int) ([]domain.Message, bool, int64, error) {
	if limit <= 0 || limit > 200 {
		limit = 20
	}
	var rows *sql.Rows
	var err error
	if beforeRowID > 0 {
		rows, err = s.db.QueryContext(ctx,
			`SELECT `+messageCols+` FROM messages WHERE thread_id = ? AND rowid < ?
			 ORDER BY rowid DESC LIMIT ?`, threadID, beforeRowID, limit+1)
	} else {
		rows, err = s.db.QueryContext(ctx,
			`SELECT `+messageCols+` FROM messages WHERE thread_id = ?
			 ORDER BY rowid DESC LIMIT ?`, threadID, limit+1)
	}
	if err != nil {
		return nil, false, 0, err
	}
	defer rows.Close()
	var out []domain.Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, false, 0, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, false, 0, err
	}
	hasMore := false
	if len(out) > limit {
		hasMore = true
		out = out[:limit]
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	var oldest int64
	if len(out) > 0 {
		oldest = out[0].RowID
	}
	return out, hasMore, oldest, nil
}

func (s *Store) VisibleMessages(ctx context.Context, threadID string, limit int) ([]domain.Message, error) {
	return s.ListMessages(ctx, threadID, limit)
}

// ---------- todos ----------

type TodoItem struct {
	Text   string `json:"text"`
	Status string `json:"status"` // pending | active | done
}

func (s *Store) ReplaceTodosDetailed(ctx context.Context, threadID string, items []TodoItem) ([]domain.Todo, error) {
	var projectID string
	if err := s.db.QueryRowContext(ctx, `SELECT project_id FROM threads WHERE id = ?`, threadID).Scan(&projectID); err != nil {
		return nil, err
	}
	out := make([]domain.Todo, 0, len(items))
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM todos WHERE thread_id = ?`, threadID); err != nil {
			return err
		}
		ts := now()
		for i, item := range items {
			st := strings.ToLower(strings.TrimSpace(item.Status))
			switch st {
			case "in_progress", "active", "running":
				st = "active"
			case "completed", "done", "skipped":
				st = "done"
			default:
				st = "pending"
			}
			td := domain.Todo{
				ID: newID("todo"), ThreadID: threadID,
				Text: strings.TrimSpace(item.Text), Status: st, Ord: i + 1, UpdatedAt: ParseTime(ts),
			}
			if td.Text == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO todos(id, thread_id, text, status, ord, updated_at) VALUES(?,?,?,?,?,?)`,
				td.ID, td.ThreadID, td.Text, td.Status, td.Ord, ts); err != nil {
				return err
			}
			out = append(out, td)
		}
		raw, _ := json.Marshal(out)
		_, err := appendEventTx(ctx, tx, projectID, threadID, "", "todos.updated", json.RawMessage(raw))
		return err
	})
	return out, err
}

func (s *Store) ListTodos(ctx context.Context, threadID string) ([]domain.Todo, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, thread_id, text, status, ord, updated_at FROM todos WHERE thread_id = ? ORDER BY ord, rowid`, threadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Todo
	for rows.Next() {
		var t domain.Todo
		var updated string
		if err := rows.Scan(&t.ID, &t.ThreadID, &t.Text, &t.Status, &t.Ord, &updated); err != nil {
			return nil, err
		}
		t.UpdatedAt = ParseTime(updated)
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) CompleteAllTodos(ctx context.Context, threadID string) error {
	t, err := s.GetThread(ctx, threadID)
	if err != nil {
		return err
	}
	return s.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			`UPDATE todos SET status = 'done', updated_at = ? WHERE thread_id = ? AND status <> 'done'`,
			now(), threadID); err != nil {
			return err
		}
		_, err := appendEventTx(ctx, tx, t.ProjectID, threadID, "", "todos.completed", map[string]string{})
		return err
	})
}

// ---------- operations ----------

func (s *Store) BeginOperation(ctx context.Context, projectID, key string) (bool, error) {
	if key == "" {
		return true, nil
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO operations(id, project_id, key, state, created_at) VALUES(?,?,?,?,?)`,
		newID("op"), projectID, key, "done", now())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
