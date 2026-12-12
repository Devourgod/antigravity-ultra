package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"agu/internal/domain"
)

const nodeCols = `id, name, os, arch, hostname, engines_json, allowed_engines_json, default_engine, workspace_root, last_seen_at, created_at`

// NormalizeAllowedEngines canonicalizes and deduplicates an engine allowlist,
// keeping only supported CLI engine IDs (agy | claude | codex | gemini-cli).
// An empty slice means unrestricted (all detected engines allowed).
func NormalizeAllowedEngines(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		eng := normalizeStoredEngine(item)
		if eng == "" || seen[eng] {
			continue
		}
		seen[eng] = true
		out = append(out, eng)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func EncodeAllowedEngines(list []string) string {
	norm := NormalizeAllowedEngines(list)
	if len(norm) == 0 {
		return "[]"
	}
	b, err := json.Marshal(norm)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func ParseAllowedEngines(raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" || s == "[]" {
		return nil
	}
	var list []string
	if err := json.Unmarshal([]byte(s), &list); err != nil {
		return nil
	}
	return NormalizeAllowedEngines(list)
}

func containsEngine(list []string, eng string) bool {
	for _, item := range list {
		if item == eng {
			return true
		}
	}
	return false
}

func normalizeStoredEngine(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return ""
	case "agy", "antigravity":
		return "agy"
	case "claude", "claude-code", "claude_code":
		return "claude"
	case "codex", "codex-cli", "codex_cli", "openai-codex":
		return "codex"
	case "gemini-cli", "gemini":
		return "gemini-cli"
	default:
		return ""
	}
}

func generateNodeToken() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "agu_node_" + hex.EncodeToString(b[:]), nil
}

func scanNode(sc interface{ Scan(...any) error }) (domain.Node, error) {
	var n domain.Node
	var lastSeen sql.NullString
	var created string
	if err := sc.Scan(&n.ID, &n.Name, &n.OS, &n.Arch, &n.Hostname, &n.EnginesJSON, &n.AllowedEnginesJSON, &n.DefaultEngine, &n.WorkspaceRoot, &lastSeen, &created); err != nil {
		return n, err
	}
	if n.EnginesJSON == "" {
		n.EnginesJSON = "[]"
	}
	if n.AllowedEnginesJSON == "" {
		n.AllowedEnginesJSON = "[]"
	}
	n.CreatedAt = ParseTime(created)
	if lastSeen.Valid && strings.TrimSpace(lastSeen.String) != "" {
		ts := ParseTime(lastSeen.String)
		if !ts.IsZero() {
			n.LastSeenAt = &ts
		}
	}
	return n, nil
}

// CreateNode registers a new remote worker node, stores only the SHA-256 hash of its
// generated `agu_node_<32 hex>` token, and returns the one-time raw token.
func (s *Store) CreateNode(ctx context.Context, name, defaultEngine string, workspaceRoot ...string) (domain.Node, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return domain.Node{}, "", fmt.Errorf("节点名称不能为空")
	}
	defaultEngine = normalizeStoredEngine(defaultEngine)
	wsRoot := ""
	if len(workspaceRoot) > 0 {
		wsRoot = strings.TrimSpace(workspaceRoot[0])
	}
	rawToken, err := generateNodeToken()
	if err != nil {
		return domain.Node{}, "", err
	}
	tsStr := now()
	n := domain.Node{
		ID:                 newID("nd"),
		Name:               name,
		EnginesJSON:        "[]",
		AllowedEnginesJSON: "[]",
		DefaultEngine:      defaultEngine,
		WorkspaceRoot:      wsRoot,
		CreatedAt:          ParseTime(tsStr),
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO nodes(id, name, token_hash, os, arch, hostname, engines_json, allowed_engines_json, default_engine, workspace_root, created_at)
		 VALUES(?, ?, ?, '', '', '', '[]', '[]', ?, ?, ?)`,
		n.ID, n.Name, HashToken(rawToken), n.DefaultEngine, n.WorkspaceRoot, tsStr)
	if err != nil {
		return domain.Node{}, "", err
	}
	return n, rawToken, nil
}

func (s *Store) ListNodes(ctx context.Context) ([]domain.Node, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+nodeCols+` FROM nodes ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Node
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) GetNode(ctx context.Context, id string) (domain.Node, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+nodeCols+` FROM nodes WHERE id = ?`, strings.TrimSpace(id))
	n, err := scanNode(row)
	if err == sql.ErrNoRows {
		return n, ErrNotFound
	}
	return n, err
}

func (s *Store) ResolveNodeByToken(ctx context.Context, rawToken string) (domain.Node, error) {
	tok := strings.TrimSpace(rawToken)
	if tok == "" {
		return domain.Node{}, ErrNotFound
	}
	row := s.db.QueryRowContext(ctx, `SELECT `+nodeCols+` FROM nodes WHERE token_hash = ?`, HashToken(tok))
	n, err := scanNode(row)
	if err == sql.ErrNoRows {
		return n, ErrNotFound
	}
	return n, err
}

func (s *Store) UpdateNodeMeta(ctx context.Context, id, name, defaultEngine string, workspaceRoot ...string) (domain.Node, error) {
	id = strings.TrimSpace(id)
	cur, err := s.GetNode(ctx, id)
	if err != nil {
		return domain.Node{}, err
	}
	nextName := strings.TrimSpace(name)
	if nextName == "" {
		nextName = cur.Name
	}
	nextEngine := normalizeStoredEngine(defaultEngine)
	nextWS := cur.WorkspaceRoot
	if len(workspaceRoot) > 0 {
		nextWS = strings.TrimSpace(workspaceRoot[0])
	}
	if allowed := ParseAllowedEngines(cur.AllowedEnginesJSON); len(allowed) > 0 && nextEngine != "" && !containsEngine(allowed, nextEngine) {
		nextEngine = allowed[0]
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE nodes SET name = ?, default_engine = ?, workspace_root = ? WHERE id = ?`,
		nextName, nextEngine, nextWS, id); err != nil {
		return domain.Node{}, err
	}
	return s.GetNode(ctx, id)
}

func (s *Store) SetNodeAllowedEngines(ctx context.Context, id string, allowed []string) (domain.Node, error) {
	id = strings.TrimSpace(id)
	cur, err := s.GetNode(ctx, id)
	if err != nil {
		return domain.Node{}, err
	}
	norm := NormalizeAllowedEngines(allowed)
	encoded := EncodeAllowedEngines(norm)
	nextDefault := cur.DefaultEngine
	if len(norm) > 0 && (nextDefault == "" || !containsEngine(norm, nextDefault)) {
		nextDefault = norm[0]
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE nodes SET allowed_engines_json = ?, default_engine = ? WHERE id = ?`,
		encoded, nextDefault, id); err != nil {
		return domain.Node{}, err
	}
	return s.GetNode(ctx, id)
}

func (s *Store) UpdateNodeRuntime(ctx context.Context, id, osName, arch, hostname, enginesJSON, defaultEngine string, workspaceRoot ...string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return ErrNotFound
	}
	if strings.TrimSpace(enginesJSON) == "" {
		enginesJSON = "[]"
	}
	defaultEngine = normalizeStoredEngine(defaultEngine)
	wsRoot := ""
	if len(workspaceRoot) > 0 {
		wsRoot = strings.TrimSpace(workspaceRoot[0])
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE nodes
		 SET os = ?, arch = ?, hostname = ?, engines_json = ?,
		     default_engine = CASE WHEN default_engine = '' THEN ? ELSE default_engine END,
		     workspace_root = CASE WHEN workspace_root = '' AND ? <> '' THEN ? ELSE workspace_root END,
		     last_seen_at = ?
		 WHERE id = ?`,
		strings.TrimSpace(osName),
		strings.TrimSpace(arch),
		strings.TrimSpace(hostname),
		enginesJSON,
		defaultEngine,
		wsRoot,
		wsRoot,
		now(),
		id,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) TouchNodeLastSeen(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE nodes SET last_seen_at = ? WHERE id = ?`, now(), strings.TrimSpace(id))
	return err
}

func (s *Store) RotateNodeToken(ctx context.Context, id string) (domain.Node, string, error) {
	id = strings.TrimSpace(id)
	rawToken, err := generateNodeToken()
	if err != nil {
		return domain.Node{}, "", err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE nodes SET token_hash = ? WHERE id = ?`, HashToken(rawToken), id)
	if err != nil {
		return domain.Node{}, "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return domain.Node{}, "", ErrNotFound
	}
	node, err := s.GetNode(ctx, id)
	if err != nil {
		return domain.Node{}, "", err
	}
	return node, rawToken, nil
}

func (s *Store) DeleteNode(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" || id == domain.LocalNodeID {
		return fmt.Errorf("不能删除内置本机节点")
	}
	return s.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM project_node_roots WHERE node_id = ?`, id); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM nodes WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (s *Store) SetProjectNodeRoot(ctx context.Context, projectID, nodeID, rootPath string) error {
	projectID = strings.TrimSpace(projectID)
	nodeID = strings.TrimSpace(nodeID)
	rootPath = strings.TrimSpace(rootPath)
	if projectID == "" || nodeID == "" {
		return fmt.Errorf("projectId 和 nodeId 不能为空")
	}
	if rootPath == "" {
		_, err := s.db.ExecContext(ctx, `DELETE FROM project_node_roots WHERE project_id = ? AND node_id = ?`, projectID, nodeID)
		return err
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO project_node_roots(project_id, node_id, root_path) VALUES(?, ?, ?)
		 ON CONFLICT(project_id, node_id) DO UPDATE SET root_path = excluded.root_path`,
		projectID, nodeID, rootPath)
	return err
}

func (s *Store) ProjectNodeRoots(ctx context.Context, projectID string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT node_id, root_path FROM project_node_roots WHERE project_id = ?`, strings.TrimSpace(projectID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var nodeID, rootPath string
		if err := rows.Scan(&nodeID, &rootPath); err != nil {
			return nil, err
		}
		out[nodeID] = rootPath
	}
	return out, rows.Err()
}

func (s *Store) ProjectNodeRoot(ctx context.Context, projectID, nodeID string) (string, bool, error) {
	var rootPath string
	err := s.db.QueryRowContext(ctx,
		`SELECT root_path FROM project_node_roots WHERE project_id = ? AND node_id = ?`,
		strings.TrimSpace(projectID), strings.TrimSpace(nodeID)).Scan(&rootPath)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return rootPath, strings.TrimSpace(rootPath) != "", nil
}

func (s *Store) allProjectNodeRoots(ctx context.Context) (map[string]map[string]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT project_id, node_id, root_path FROM project_node_roots`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]string{}
	for rows.Next() {
		var projectID, nodeID, rootPath string
		if err := rows.Scan(&projectID, &nodeID, &rootPath); err != nil {
			return nil, err
		}
		if out[projectID] == nil {
			out[projectID] = map[string]string{}
		}
		out[projectID][nodeID] = rootPath
	}
	return out, rows.Err()
}

// SetThreadTarget updates a thread's execution node, engine, and model.
// If either nodeID or engine actually changes, cli_session_id is cleared so the
// next turn starts cleanly on the new node/engine instead of trying to resume an
// incompatible upstream CLI session ID.
func (s *Store) SetThreadTarget(ctx context.Context, threadID, nodeID, engine, model string) (domain.Thread, error) {
	cur, err := s.GetThread(ctx, threadID)
	if err != nil {
		return domain.Thread{}, err
	}
	nextNode := strings.TrimSpace(nodeID)
	if nextNode == "" {
		nextNode = domain.LocalNodeID
	}
	nextEngine := normalizeStoredEngine(engine)
	nextModel := strings.TrimSpace(model)

	targetChanged := cur.NodeID != nextNode || cur.Engine != nextEngine
	if targetChanged {
		_, err = s.db.ExecContext(ctx,
			`UPDATE threads SET node_id = ?, engine = ?, model = ?, cli_session_id = '', updated_at = ? WHERE id = ?`,
			nextNode, nextEngine, nextModel, now(), threadID)
	} else {
		_, err = s.db.ExecContext(ctx,
			`UPDATE threads SET node_id = ?, engine = ?, model = ?, updated_at = ? WHERE id = ?`,
			nextNode, nextEngine, nextModel, now(), threadID)
	}
	if err != nil {
		return domain.Thread{}, err
	}
	return s.GetThread(ctx, threadID)
}
