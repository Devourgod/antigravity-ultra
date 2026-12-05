package storage

import (
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"agu/internal/domain"
)

var (
	ErrInvalidCredentials = errors.New("用户名或密码错误")
	ErrUserDisabled       = errors.New("账号已被禁用")
	ErrUserExists         = errors.New("用户名已存在")
	ErrInviteInvalid      = errors.New("邀请链接无效或已过期")
	ErrLastAdmin          = errors.New("至少需要保留一个启用的管理员账号")
)

const pbkdf2Iterations = 210000

func HashPassword(password string) (string, error) {
	if len(password) < 6 {
		return "", fmt.Errorf("密码长度至少为 6 位")
	}
	var salt [16]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return "", err
	}
	dk, err := pbkdf2.Key(sha256.New, password, salt[:], pbkdf2Iterations, 32)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("pbkdf2_sha256$%d$%s$%s", pbkdf2Iterations, hex.EncodeToString(salt[:]), hex.EncodeToString(dk)), nil
}

func VerifyPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2_sha256" {
		return false
	}
	iters, err := strconv.Atoi(parts[1])
	if err != nil || iters < 10000 || iters > 2000000 {
		return false
	}
	salt, err := hex.DecodeString(parts[2])
	if err != nil || len(salt) == 0 {
		return false
	}
	want, err := hex.DecodeString(parts[3])
	if err != nil || len(want) == 0 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, iters, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func generateRandomToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func normalizeUsername(raw string) (string, error) {
	u := strings.ToLower(strings.TrimSpace(raw))
	if len(u) < 2 || len(u) > 32 {
		return "", fmt.Errorf("用户名长度需在 2–32 个字符之间")
	}
	for i := 0; i < len(u); i++ {
		c := u[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.') {
			return "", fmt.Errorf("用户名只能包含英文字母、数字、下划线、点或连字符")
		}
	}
	return u, nil
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

func (s *Store) CreateInitialAdmin(ctx context.Context, username, displayName, password string) (domain.User, error) {
	uName, err := normalizeUsername(username)
	if err != nil {
		return domain.User{}, err
	}
	dName := strings.TrimSpace(displayName)
	if dName == "" {
		dName = uName
	}
	pwHash, err := HashPassword(password)
	if err != nil {
		return domain.User{}, err
	}
	ts := now()
	u := domain.User{
		ID:          newID("usr"),
		Username:    uName,
		DisplayName: dName,
		Role:        domain.UserRoleAdmin,
		CreatedAt:   ParseTime(ts),
		UpdatedAt:   ParseTime(ts),
	}
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			return ErrUserExists
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO users(id, username, display_name, password_hash, role, disabled, created_at, updated_at)
			 VALUES(?,?,?,?,?,0,?,?)`,
			u.ID, u.Username, u.DisplayName, pwHash, u.Role, ts, ts)
		return err
	})
	if err != nil {
		return domain.User{}, err
	}
	return u, nil
}

func (s *Store) CreateUser(ctx context.Context, username, displayName, password, role string) (domain.User, error) {
	uName, err := normalizeUsername(username)
	if err != nil {
		return domain.User{}, err
	}
	dName := strings.TrimSpace(displayName)
	if dName == "" {
		dName = uName
	}
	if role != domain.UserRoleAdmin {
		role = domain.UserRoleUser
	}
	pwHash, err := HashPassword(password)
	if err != nil {
		return domain.User{}, err
	}
	ts := now()
	u := domain.User{
		ID:          newID("usr"),
		Username:    uName,
		DisplayName: dName,
		Role:        role,
		CreatedAt:   ParseTime(ts),
		UpdatedAt:   ParseTime(ts),
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO users(id, username, display_name, password_hash, role, disabled, created_at, updated_at)
		 VALUES(?,?,?,?,?,0,?,?)`,
		u.ID, u.Username, u.DisplayName, pwHash, u.Role, ts, ts)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return domain.User{}, ErrUserExists
		}
		return domain.User{}, err
	}
	return u, nil
}

func (s *Store) AuthenticateUser(ctx context.Context, username, password string) (domain.User, error) {
	uName := strings.ToLower(strings.TrimSpace(username))
	if uName == "" || password == "" {
		return domain.User{}, ErrInvalidCredentials
	}
	var u domain.User
	var pwHash, created, updated string
	var disabled int
	err := s.db.QueryRowContext(ctx,
		`SELECT id, username, display_name, password_hash, role, disabled, created_at, updated_at
		 FROM users WHERE username = ?`, uName).
		Scan(&u.ID, &u.Username, &u.DisplayName, &pwHash, &u.Role, &disabled, &created, &updated)
	if err == sql.ErrNoRows {
		// Burn constant work even for unknown usernames.
		_ = VerifyPassword(password, "pbkdf2_sha256$210000$00112233445566778899aabbccddeeff$00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff")
		return domain.User{}, ErrInvalidCredentials
	}
	if err != nil {
		return domain.User{}, err
	}
	if !VerifyPassword(password, pwHash) {
		return domain.User{}, ErrInvalidCredentials
	}
	u.Disabled = disabled == 1
	if u.Disabled {
		return domain.User{}, ErrUserDisabled
	}
	u.CreatedAt = ParseTime(created)
	u.UpdatedAt = ParseTime(updated)
	return u, nil
}

func (s *Store) GetUser(ctx context.Context, id string) (domain.User, error) {
	var u domain.User
	var created, updated string
	var disabled int
	err := s.db.QueryRowContext(ctx,
		`SELECT id, username, display_name, role, disabled, created_at, updated_at FROM users WHERE id = ?`, id).
		Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &disabled, &created, &updated)
	if err == sql.ErrNoRows {
		return domain.User{}, ErrNotFound
	}
	if err != nil {
		return domain.User{}, err
	}
	u.Disabled = disabled == 1
	u.CreatedAt = ParseTime(created)
	u.UpdatedAt = ParseTime(updated)
	return u, nil
}

func (s *Store) ListUsers(ctx context.Context) ([]domain.User, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, username, display_name, role, disabled, created_at, updated_at
		 FROM users ORDER BY CASE WHEN role='admin' THEN 0 ELSE 1 END, created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.User{}
	for rows.Next() {
		var u domain.User
		var created, updated string
		var disabled int
		if err := rows.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Role, &disabled, &created, &updated); err != nil {
			return nil, err
		}
		u.Disabled = disabled == 1
		u.CreatedAt = ParseTime(created)
		u.UpdatedAt = ParseTime(updated)
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) UpdateUser(ctx context.Context, id string, displayName *string, role *string, disabled *bool, newPassword *string) (domain.User, error) {
	var pwHash string
	if newPassword != nil && *newPassword != "" {
		var err error
		pwHash, err = HashPassword(*newPassword)
		if err != nil {
			return domain.User{}, err
		}
	}
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		var cur domain.User
		var created, updated string
		var curDisabled int
		err := tx.QueryRowContext(ctx,
			`SELECT id, username, display_name, role, disabled, created_at, updated_at FROM users WHERE id = ?`, id).
			Scan(&cur.ID, &cur.Username, &cur.DisplayName, &cur.Role, &curDisabled, &created, &updated)
		if err == sql.ErrNoRows {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		cur.Disabled = curDisabled == 1

		nextName := cur.DisplayName
		if displayName != nil && strings.TrimSpace(*displayName) != "" {
			nextName = strings.TrimSpace(*displayName)
		}
		nextRole := cur.Role
		if role != nil {
			if *role == domain.UserRoleAdmin {
				nextRole = domain.UserRoleAdmin
			} else {
				nextRole = domain.UserRoleUser
			}
		}
		nextDisabled := cur.Disabled
		if disabled != nil {
			nextDisabled = *disabled
		}
		if cur.Role == domain.UserRoleAdmin && !cur.Disabled && (nextRole != domain.UserRoleAdmin || nextDisabled) {
			var otherAdmins int
			if err := tx.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM users WHERE role = 'admin' AND disabled = 0 AND id <> ?`, id).Scan(&otherAdmins); err != nil {
				return err
			}
			if otherAdmins == 0 {
				return ErrLastAdmin
			}
		}
		ts := now()
		if pwHash != "" {
			_, err = tx.ExecContext(ctx,
				`UPDATE users SET display_name = ?, role = ?, disabled = ?, password_hash = ?, updated_at = ? WHERE id = ?`,
				nextName, nextRole, boolInt(nextDisabled), pwHash, ts, id)
		} else {
			_, err = tx.ExecContext(ctx,
				`UPDATE users SET display_name = ?, role = ?, disabled = ?, updated_at = ? WHERE id = ?`,
				nextName, nextRole, boolInt(nextDisabled), ts, id)
		}
		if err != nil {
			return err
		}
		if nextDisabled || pwHash != "" {
			if _, err := tx.ExecContext(ctx, `DELETE FROM user_sessions WHERE user_id = ?`, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return domain.User{}, err
	}
	return s.GetUser(ctx, id)
}

func (s *Store) DeleteUser(ctx context.Context, id string) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		var role string
		var curDisabled int
		err := tx.QueryRowContext(ctx, `SELECT role, disabled FROM users WHERE id = ?`, id).Scan(&role, &curDisabled)
		if err == sql.ErrNoRows {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if role == domain.UserRoleAdmin && curDisabled == 0 {
			var otherAdmins int
			if err := tx.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM users WHERE role = 'admin' AND disabled = 0 AND id <> ?`, id).Scan(&otherAdmins); err != nil {
				return err
			}
			if otherAdmins == 0 {
				return ErrLastAdmin
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_sessions WHERE user_id = ?`, id); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id)
		return err
	})
}

func (s *Store) CreateSession(ctx context.Context, userID, label string, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		ttl = 30 * 24 * time.Hour
	}
	raw, err := generateRandomToken()
	if err != nil {
		return "", err
	}
	ts := time.Now().UTC()
	tsStr := ts.Format(time.RFC3339Nano)
	expStr := ts.Add(ttl).Format(time.RFC3339Nano)
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO user_sessions(id, user_id, token_hash, label, expires_at, last_seen_at, created_at)
		 VALUES(?,?,?,?,?,?,?)`,
		newID("ses"), userID, HashToken(raw), label, expStr, tsStr, tsStr)
	if err != nil {
		return "", err
	}
	return raw, nil
}

func (s *Store) ResolveSession(ctx context.Context, rawToken string) (domain.User, string, error) {
	if strings.TrimSpace(rawToken) == "" {
		return domain.User{}, "", ErrNotFound
	}
	var sesID, expStr, lastSeen string
	var u domain.User
	var created, updated string
	var disabled int
	err := s.db.QueryRowContext(ctx,
		`SELECT s.id, s.expires_at, s.last_seen_at, u.id, u.username, u.display_name, u.role, u.disabled, u.created_at, u.updated_at
		 FROM user_sessions s
		 JOIN users u ON u.id = s.user_id
		 WHERE s.token_hash = ?`, HashToken(rawToken)).
		Scan(&sesID, &expStr, &lastSeen, &u.ID, &u.Username, &u.DisplayName, &u.Role, &disabled, &created, &updated)
	if err == sql.ErrNoRows {
		return domain.User{}, "", ErrNotFound
	}
	if err != nil {
		return domain.User{}, "", err
	}
	if disabled == 1 || time.Now().UTC().After(ParseTime(expStr)) {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM user_sessions WHERE id = ?`, sesID)
		return domain.User{}, "", ErrNotFound
	}
	if time.Since(ParseTime(lastSeen)) > 5*time.Minute {
		_, _ = s.db.ExecContext(ctx, `UPDATE user_sessions SET last_seen_at = ? WHERE id = ?`, now(), sesID)
	}
	u.CreatedAt = ParseTime(created)
	u.UpdatedAt = ParseTime(updated)
	return u, sesID, nil
}

func (s *Store) DeleteSession(ctx context.Context, rawToken string) error {
	if strings.TrimSpace(rawToken) == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM user_sessions WHERE token_hash = ?`, HashToken(rawToken))
	return err
}

func (s *Store) DeleteUserSessions(ctx context.Context, userID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM user_sessions WHERE user_id = ?`, userID)
	return err
}

// ---------- project members ----------

func (s *Store) SetProjectMember(ctx context.Context, projectID, userID, role string) error {
	if role != domain.ProjectRoleViewer {
		role = domain.ProjectRoleMember
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO project_members(project_id, user_id, role, created_at) VALUES(?,?,?,?)
		 ON CONFLICT(project_id, user_id) DO UPDATE SET role = excluded.role`,
		projectID, userID, role, now())
	return err
}

func (s *Store) RemoveProjectMember(ctx context.Context, projectID, userID string) error {
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM project_members WHERE project_id = ? AND user_id = ?`, projectID, userID)
	return err
}

func (s *Store) ListProjectMembers(ctx context.Context, projectID string) ([]domain.ProjectMember, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT pm.project_id, pm.user_id, u.username, u.display_name, u.role, pm.role, pm.created_at
		 FROM project_members pm
		 JOIN users u ON u.id = pm.user_id
		 WHERE pm.project_id = ?
		 ORDER BY pm.created_at ASC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.ProjectMember{}
	for rows.Next() {
		var m domain.ProjectMember
		var created string
		if err := rows.Scan(&m.ProjectID, &m.UserID, &m.Username, &m.DisplayName, &m.UserRole, &m.Role, &created); err != nil {
			return nil, err
		}
		m.CreatedAt = ParseTime(created)
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) UserProjectRoles(ctx context.Context, userID string) (map[string]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT project_id, role FROM project_members WHERE user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var pid, role string
		if err := rows.Scan(&pid, &role); err != nil {
			return nil, err
		}
		out[pid] = role
	}
	return out, rows.Err()
}

func (s *Store) ProjectRoleForUser(ctx context.Context, projectID, userID string) (string, error) {
	var role string
	err := s.db.QueryRowContext(ctx,
		`SELECT role FROM project_members WHERE project_id = ? AND user_id = ?`, projectID, userID).Scan(&role)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return role, err
}

// ---------- invites ----------

func (s *Store) CreateInvite(ctx context.Context, role string, grants []domain.InviteProjectGrant, createdBy, note string, ttl time.Duration) (domain.Invite, string, error) {
	if role != domain.UserRoleAdmin {
		role = domain.UserRoleUser
	}
	if ttl <= 0 {
		ttl = 7 * 24 * time.Hour
	}
	raw, err := generateRandomToken()
	if err != nil {
		return domain.Invite{}, "", err
	}
	cleanGrants := make([]domain.InviteProjectGrant, 0, len(grants))
	for _, g := range grants {
		if strings.TrimSpace(g.ProjectID) == "" {
			continue
		}
		r := g.Role
		if r != domain.ProjectRoleViewer {
			r = domain.ProjectRoleMember
		}
		cleanGrants = append(cleanGrants, domain.InviteProjectGrant{ProjectID: g.ProjectID, Role: r})
	}
	grantsJSON, _ := json.Marshal(cleanGrants)
	ts := time.Now().UTC()
	exp := ts.Add(ttl)
	inv := domain.Invite{
		ID:        newID("inv"),
		Role:      role,
		Projects:  cleanGrants,
		CreatedBy: createdBy,
		Note:      strings.TrimSpace(note),
		ExpiresAt: exp,
		CreatedAt: ts,
	}
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO invites(id, token_hash, role, projects_json, created_by, note, expires_at, used_by, created_at)
		 VALUES(?,?,?,?,?,?,?,'',?)`,
		inv.ID, HashToken(raw), inv.Role, string(grantsJSON), inv.CreatedBy, inv.Note,
		exp.Format(time.RFC3339Nano), ts.Format(time.RFC3339Nano))
	if err != nil {
		return domain.Invite{}, "", err
	}
	s.hydrateInviteProjectNames(ctx, &inv)
	return inv, raw, nil
}

func (s *Store) hydrateInviteProjectNames(ctx context.Context, inv *domain.Invite) {
	for i := range inv.Projects {
		if p, err := s.GetProject(ctx, inv.Projects[i].ProjectID); err == nil {
			inv.Projects[i].ProjectName = p.Name
		}
	}
}

func (s *Store) GetInviteByToken(ctx context.Context, rawToken string) (domain.Invite, error) {
	if strings.TrimSpace(rawToken) == "" {
		return domain.Invite{}, ErrInviteInvalid
	}
	var inv domain.Invite
	var grantsJSON, expStr, createdStr string
	var usedAt sql.NullString
	err := s.db.QueryRowContext(ctx,
		`SELECT id, role, projects_json, created_by, note, expires_at, used_by, used_at, created_at
		 FROM invites WHERE token_hash = ?`, HashToken(rawToken)).
		Scan(&inv.ID, &inv.Role, &grantsJSON, &inv.CreatedBy, &inv.Note, &expStr, &inv.UsedBy, &usedAt, &createdStr)
	if err == sql.ErrNoRows {
		return domain.Invite{}, ErrInviteInvalid
	}
	if err != nil {
		return domain.Invite{}, err
	}
	inv.ExpiresAt = ParseTime(expStr)
	inv.CreatedAt = ParseTime(createdStr)
	if usedAt.Valid {
		t := ParseTime(usedAt.String)
		inv.UsedAt = &t
	}
	_ = json.Unmarshal([]byte(grantsJSON), &inv.Projects)
	if inv.UsedBy != "" || time.Now().UTC().After(inv.ExpiresAt) {
		return domain.Invite{}, ErrInviteInvalid
	}
	s.hydrateInviteProjectNames(ctx, &inv)
	return inv, nil
}

func (s *Store) ListInvites(ctx context.Context) ([]domain.Invite, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, role, projects_json, created_by, note, expires_at, used_by, used_at, created_at
		 FROM invites ORDER BY created_at DESC LIMIT 50`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Invite{}
	for rows.Next() {
		var inv domain.Invite
		var grantsJSON, expStr, createdStr string
		var usedAt sql.NullString
		if err := rows.Scan(&inv.ID, &inv.Role, &grantsJSON, &inv.CreatedBy, &inv.Note, &expStr, &inv.UsedBy, &usedAt, &createdStr); err != nil {
			return nil, err
		}
		inv.ExpiresAt = ParseTime(expStr)
		inv.CreatedAt = ParseTime(createdStr)
		if usedAt.Valid {
			t := ParseTime(usedAt.String)
			inv.UsedAt = &t
		}
		_ = json.Unmarshal([]byte(grantsJSON), &inv.Projects)
		out = append(out, inv)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		s.hydrateInviteProjectNames(ctx, &out[i])
	}
	return out, nil
}

func (s *Store) DeleteInvite(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM invites WHERE id = ?`, id)
	return err
}

func (s *Store) AcceptInvite(ctx context.Context, rawToken, username, displayName, password string) (domain.User, error) {
	uName, err := normalizeUsername(username)
	if err != nil {
		return domain.User{}, err
	}
	dName := strings.TrimSpace(displayName)
	if dName == "" {
		dName = uName
	}
	pwHash, err := HashPassword(password)
	if err != nil {
		return domain.User{}, err
	}

	var u domain.User
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		var invID, invRole, grantsJSON, expStr, usedBy string
		err := tx.QueryRowContext(ctx,
			`SELECT id, role, projects_json, expires_at, used_by FROM invites WHERE token_hash = ?`,
			HashToken(rawToken)).Scan(&invID, &invRole, &grantsJSON, &expStr, &usedBy)
		if err == sql.ErrNoRows || usedBy != "" || time.Now().UTC().After(ParseTime(expStr)) {
			return ErrInviteInvalid
		}
		if err != nil {
			return err
		}
		ts := now()
		u = domain.User{
			ID:          newID("usr"),
			Username:    uName,
			DisplayName: dName,
			Role:        invRole,
			CreatedAt:   ParseTime(ts),
			UpdatedAt:   ParseTime(ts),
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO users(id, username, display_name, password_hash, role, disabled, created_at, updated_at)
			 VALUES(?,?,?,?,?,0,?,?)`,
			u.ID, u.Username, u.DisplayName, pwHash, u.Role, ts, ts); err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				return ErrUserExists
			}
			return err
		}
		var grants []domain.InviteProjectGrant
		_ = json.Unmarshal([]byte(grantsJSON), &grants)
		for _, g := range grants {
			if g.ProjectID == "" {
				continue
			}
			role := g.Role
			if role != domain.ProjectRoleViewer {
				role = domain.ProjectRoleMember
			}
			_, _ = tx.ExecContext(ctx,
				`INSERT INTO project_members(project_id, user_id, role, created_at) VALUES(?,?,?,?)
				 ON CONFLICT(project_id, user_id) DO UPDATE SET role = excluded.role`,
				g.ProjectID, u.ID, role, ts)
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE invites SET used_by = ?, used_at = ? WHERE id = ? AND used_by = ''`,
			u.ID, ts, invID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrInviteInvalid
		}
		return nil
	})
	return u, err
}
