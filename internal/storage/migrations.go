package storage

type Migration struct {
	Version int
	Name    string
	SQL     []string
}

// Migrations are forward-only for the clean AGU v2 schema.
var migrations = []Migration{
	{
		Version: 1,
		Name:    "agu_v2_initial",
		SQL: []string{
			`CREATE TABLE projects(
				id TEXT PRIMARY KEY,
				name TEXT NOT NULL,
				root TEXT NOT NULL,
				goal TEXT NOT NULL DEFAULT '',
				instructions TEXT NOT NULL DEFAULT '',
				home_node TEXT NOT NULL DEFAULT 'local',
				last_seq INTEGER NOT NULL DEFAULT 0,
				created_at TEXT NOT NULL
			)`,
			`CREATE TABLE threads(
				id TEXT PRIMARY KEY,
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				kind TEXT NOT NULL,
				parent_id TEXT NOT NULL DEFAULT '',
				title TEXT NOT NULL,
				mode TEXT NOT NULL DEFAULT 'work',
				status TEXT NOT NULL,
				resolution TEXT NOT NULL DEFAULT 'open',
				exec_mode TEXT NOT NULL DEFAULT 'direct',
				workspace_ref TEXT NOT NULL DEFAULT '',
				cli_session_id TEXT NOT NULL DEFAULT '',
				model TEXT NOT NULL DEFAULT '',
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL,
				closed_at TEXT
			)`,
			`CREATE INDEX threads_project ON threads(project_id, updated_at DESC)`,
			`CREATE TABLE turns(
				id TEXT PRIMARY KEY,
				thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
				seq INTEGER NOT NULL,
				state TEXT NOT NULL,
				model TEXT NOT NULL DEFAULT '',
				prompt_tokens INTEGER NOT NULL DEFAULT 0,
				completion_tokens INTEGER NOT NULL DEFAULT 0,
				start_rowid INTEGER NOT NULL DEFAULT 0,
				started_at TEXT NOT NULL,
				ended_at TEXT
			)`,
			`CREATE INDEX turns_thread ON turns(thread_id, started_at)`,
			`CREATE TABLE events(
				id TEXT PRIMARY KEY,
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				seq INTEGER NOT NULL,
				thread_id TEXT NOT NULL DEFAULT '',
				turn_id TEXT NOT NULL DEFAULT '',
				type TEXT NOT NULL,
				payload TEXT NOT NULL DEFAULT '{}',
				at TEXT NOT NULL,
				UNIQUE(project_id, seq)
			)`,
			`CREATE INDEX events_project_seq ON events(project_id, seq)`,
			`CREATE TABLE messages(
				id TEXT PRIMARY KEY,
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
				role TEXT NOT NULL,
				kind TEXT NOT NULL DEFAULT 'chat',
				body TEXT NOT NULL,
				reasoning TEXT NOT NULL DEFAULT '',
				refs TEXT NOT NULL DEFAULT '[]',
				attachments TEXT NOT NULL DEFAULT '[]',
				operation_key TEXT NOT NULL DEFAULT '',
				at TEXT NOT NULL
			)`,
			`CREATE UNIQUE INDEX messages_operation ON messages(operation_key) WHERE operation_key <> ''`,
			`CREATE INDEX messages_thread ON messages(thread_id, at)`,
			`CREATE TABLE activities(
				id TEXT PRIMARY KEY,
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
				turn_id TEXT NOT NULL DEFAULT '',
				external_id TEXT NOT NULL,
				kind TEXT NOT NULL DEFAULT 'other',
				title TEXT NOT NULL,
				status TEXT NOT NULL DEFAULT 'running',
				input_summary TEXT NOT NULL DEFAULT '',
				output_summary TEXT NOT NULL DEFAULT '',
				locations TEXT NOT NULL DEFAULT '[]',
				started_at TEXT NOT NULL,
				ended_at TEXT,
				UNIQUE(thread_id, external_id)
			)`,
			`CREATE INDEX activities_thread ON activities(thread_id, started_at)`,
			`CREATE TABLE todos(
				id TEXT PRIMARY KEY,
				thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
				text TEXT NOT NULL,
				status TEXT NOT NULL DEFAULT 'pending',
				ord INTEGER NOT NULL DEFAULT 0,
				updated_at TEXT NOT NULL
			)`,
			`CREATE INDEX todos_thread ON todos(thread_id, ord)`,
			`CREATE TABLE decisions(
				id TEXT PRIMARY KEY,
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
				question TEXT NOT NULL,
				options TEXT NOT NULL DEFAULT '[]',
				chosen TEXT NOT NULL DEFAULT '',
				status TEXT NOT NULL DEFAULT 'pending',
				created_at TEXT NOT NULL,
				decided_at TEXT
			)`,
			`CREATE INDEX decisions_thread ON decisions(thread_id, created_at)`,
			`CREATE TABLE permissions(
				id TEXT PRIMARY KEY,
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
				tool_call_id TEXT NOT NULL DEFAULT '',
				title TEXT NOT NULL,
				kind TEXT NOT NULL DEFAULT 'other',
				detail TEXT NOT NULL DEFAULT '',
				options TEXT NOT NULL DEFAULT '[]',
				chosen_option TEXT NOT NULL DEFAULT '',
				status TEXT NOT NULL DEFAULT 'pending',
				created_at TEXT NOT NULL,
				decided_at TEXT
			)`,
			`CREATE INDEX permissions_thread ON permissions(thread_id, created_at)`,
			`CREATE TABLE artifacts(
				id TEXT PRIMARY KEY,
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				thread_id TEXT NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
				kind TEXT NOT NULL,
				name TEXT NOT NULL,
				current_version INTEGER NOT NULL DEFAULT 1,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL
			)`,
			`CREATE INDEX artifacts_project ON artifacts(project_id, updated_at DESC)`,
			`CREATE TABLE artifact_versions(
				artifact_id TEXT NOT NULL REFERENCES artifacts(id) ON DELETE CASCADE,
				version INTEGER NOT NULL,
				blob_ref TEXT NOT NULL,
				build_state TEXT NOT NULL DEFAULT 'ready',
				created_at TEXT NOT NULL,
				PRIMARY KEY(artifact_id, version)
			)`,
			`CREATE TABLE memories(
				id TEXT PRIMARY KEY,
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				kind TEXT NOT NULL DEFAULT 'topic',
				path TEXT NOT NULL,
				title TEXT NOT NULL,
				applies_when TEXT NOT NULL DEFAULT '',
				status TEXT NOT NULL DEFAULT 'active',
				current_version INTEGER NOT NULL DEFAULT 1,
				pinned INTEGER NOT NULL DEFAULT 0,
				reinforce INTEGER NOT NULL DEFAULT 0,
				source TEXT NOT NULL DEFAULT 'ai',
				use_count INTEGER NOT NULL DEFAULT 0,
				last_used_at TEXT,
				updated_at TEXT NOT NULL,
				UNIQUE(project_id, path)
			)`,
			`CREATE TABLE memory_versions(
				memory_id TEXT NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
				version INTEGER NOT NULL,
				body TEXT NOT NULL,
				source_refs TEXT NOT NULL DEFAULT '[]',
				author TEXT NOT NULL DEFAULT '',
				created_at TEXT NOT NULL,
				PRIMARY KEY(memory_id, version)
			)`,
			`CREATE TABLE memory_changes(
				id TEXT PRIMARY KEY,
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				summary TEXT NOT NULL,
				ops TEXT NOT NULL DEFAULT '[]',
				applied INTEGER NOT NULL DEFAULT 1,
				created_at TEXT NOT NULL
			)`,
			`CREATE INDEX memory_changes_project ON memory_changes(project_id, created_at DESC)`,
			`CREATE TABLE uploads(
				id TEXT PRIMARY KEY,
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				path TEXT NOT NULL,
				mime TEXT NOT NULL,
				name TEXT NOT NULL DEFAULT '',
				size INTEGER NOT NULL DEFAULT 0,
				created_at TEXT NOT NULL
			)`,
			`CREATE TABLE jobs(
				id TEXT PRIMARY KEY,
				project_id TEXT NOT NULL,
				kind TEXT NOT NULL,
				ref TEXT NOT NULL DEFAULT '',
				payload TEXT NOT NULL DEFAULT '{}',
				state TEXT NOT NULL DEFAULT 'pending',
				due_at TEXT NOT NULL,
				lease_until TEXT,
				attempts INTEGER NOT NULL DEFAULT 0,
				created_at TEXT NOT NULL
			)`,
			`CREATE INDEX jobs_due ON jobs(state, due_at)`,
			`CREATE TABLE operations(
				id TEXT PRIMARY KEY,
				project_id TEXT NOT NULL,
				key TEXT NOT NULL,
				state TEXT NOT NULL DEFAULT 'done',
				result_ref TEXT NOT NULL DEFAULT '',
				created_at TEXT NOT NULL,
				UNIQUE(project_id, key)
			)`,
		},
	},
	{
		Version: 2,
		Name:    "agu_v2_auth_rbac",
		SQL: []string{
			`CREATE TABLE users(
				id TEXT PRIMARY KEY,
				username TEXT NOT NULL UNIQUE,
				display_name TEXT NOT NULL,
				password_hash TEXT NOT NULL,
				role TEXT NOT NULL DEFAULT 'user',
				disabled INTEGER NOT NULL DEFAULT 0,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL
			)`,
			`CREATE TABLE user_sessions(
				id TEXT PRIMARY KEY,
				user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				token_hash TEXT NOT NULL UNIQUE,
				label TEXT NOT NULL DEFAULT '',
				expires_at TEXT NOT NULL,
				last_seen_at TEXT NOT NULL,
				created_at TEXT NOT NULL
			)`,
			`CREATE INDEX user_sessions_user ON user_sessions(user_id)`,
			`CREATE TABLE project_members(
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				role TEXT NOT NULL DEFAULT 'member',
				created_at TEXT NOT NULL,
				PRIMARY KEY(project_id, user_id)
			)`,
			`CREATE INDEX project_members_user ON project_members(user_id)`,
			`CREATE TABLE invites(
				id TEXT PRIMARY KEY,
				token_hash TEXT NOT NULL UNIQUE,
				role TEXT NOT NULL DEFAULT 'user',
				projects_json TEXT NOT NULL DEFAULT '[]',
				created_by TEXT NOT NULL DEFAULT '',
				note TEXT NOT NULL DEFAULT '',
				expires_at TEXT NOT NULL,
				used_by TEXT NOT NULL DEFAULT '',
				used_at TEXT,
				created_at TEXT NOT NULL
			)`,
			`ALTER TABLE messages ADD COLUMN author_name TEXT NOT NULL DEFAULT ''`,
		},
	},
	{
		Version: 5,
		Name:    "agu_v2_message_duration",
		SQL: []string{
			`ALTER TABLE messages ADD COLUMN duration_ms INTEGER NOT NULL DEFAULT 0`,
		},
	},
	{
		Version: 6,
		Name:    "agu_v2_studio_and_global_memory",
		SQL: []string{
			`ALTER TABLE projects ADD COLUMN kind TEXT NOT NULL DEFAULT 'project'`,
			`ALTER TABLE projects ADD COLUMN inherit_global_memory INTEGER NOT NULL DEFAULT 1`,
		},
	},
	{
		Version: 7,
		Name:    "agu_v2_autopilots",
		SQL: []string{
			`CREATE TABLE IF NOT EXISTS autopilots(
				id TEXT PRIMARY KEY,
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				title TEXT NOT NULL,
				goal TEXT NOT NULL,
				status TEXT NOT NULL DEFAULT 'running',
				phase TEXT NOT NULL DEFAULT 'build',
				duration_minutes INTEGER NOT NULL DEFAULT 600,
				deadline_at TEXT NOT NULL,
				current_round INTEGER NOT NULL DEFAULT 0,
				max_rounds INTEGER NOT NULL DEFAULT 30,
				review_every INTEGER NOT NULL DEFAULT 1,
				model TEXT NOT NULL DEFAULT '',
				active_thread_id TEXT NOT NULL DEFAULT '',
				last_review_notes TEXT NOT NULL DEFAULT '',
				consecutive_errors INTEGER NOT NULL DEFAULT 0,
				last_summary TEXT NOT NULL DEFAULT '',
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL,
				finished_at TEXT
			)`,
			`CREATE INDEX IF NOT EXISTS autopilots_project ON autopilots(project_id, updated_at DESC)`,
			`CREATE INDEX IF NOT EXISTS autopilots_status ON autopilots(status, deadline_at)`,
		},
	},
	{
		Version: 8,
		Name:    "agu_v2_autopilot_persistent_threads",
		SQL: []string{
			`ALTER TABLE autopilots ADD COLUMN review_prompt TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE autopilots ADD COLUMN build_thread_id TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE autopilots ADD COLUMN review_thread_id TEXT NOT NULL DEFAULT ''`,
		},
	},
	{
		Version: 9,
		Name:    "agu_v2_multi_node_agents",
		SQL: []string{
			`CREATE TABLE IF NOT EXISTS nodes(
				id TEXT PRIMARY KEY,
				name TEXT NOT NULL,
				token_hash TEXT NOT NULL UNIQUE,
				os TEXT NOT NULL DEFAULT '',
				arch TEXT NOT NULL DEFAULT '',
				hostname TEXT NOT NULL DEFAULT '',
				engines_json TEXT NOT NULL DEFAULT '[]',
				default_engine TEXT NOT NULL DEFAULT '',
				last_seen_at TEXT,
				created_at TEXT NOT NULL
			)`,
			`CREATE TABLE IF NOT EXISTS project_node_roots(
				project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
				node_id TEXT NOT NULL,
				root_path TEXT NOT NULL,
				PRIMARY KEY(project_id, node_id)
			)`,
			`ALTER TABLE threads ADD COLUMN node_id TEXT NOT NULL DEFAULT 'local'`,
			`ALTER TABLE threads ADD COLUMN engine TEXT NOT NULL DEFAULT ''`,
		},
	},
	{
		Version: 10,
		Name:    "agu_v2_node_workspace_root",
		SQL: []string{
			`ALTER TABLE nodes ADD COLUMN workspace_root TEXT NOT NULL DEFAULT ''`,
		},
	},
	{
		Version: 11,
		Name:    "agu_v2_node_allowed_engines",
		SQL: []string{
			`ALTER TABLE nodes ADD COLUMN allowed_engines_json TEXT NOT NULL DEFAULT '[]'`,
		},
	},
}
