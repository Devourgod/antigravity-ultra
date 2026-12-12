export type ProjectRole = 'admin' | 'member' | 'viewer';

export interface Project {
  id: string;
  name: string;
  root: string;
  goal: string;
  instructions: string;
  kind?: 'project' | 'studio';
  inheritGlobalMemory?: boolean;
  lastSeq: number;
  homeNode: string;
  nodeRoots?: Record<string, string>;
  myRole?: ProjectRole;
  createdAt: string;
}

export interface StudioProjectSummary {
  id: string;
  name: string;
  root: string;
  goal: string;
  inheritGlobalMemory: boolean;
  runningCount: number;
  waitingCount: number;
  openCount: number;
  memoryCount: number;
  latestTitle?: string;
  latestStatus?: ThreadStatus | string;
  updatedAt?: string;
}

export interface StudioOverview {
  project: Project;
  projects: StudioProjectSummary[];
  globalMemoryStats?: MemoryStats;
}

export interface AuthUser {
  id?: string;
  username?: string;
  displayName?: string;
  role: 'admin' | 'user' | string;
  isAdmin: boolean;
  authKind: 'session' | 'token' | 'local' | string;
}

export interface AuthStatus {
  authEnabled: boolean;
  tokenRequired: boolean;
  authenticated: boolean;
  samePortPreview: boolean;
  previewPort?: string;
  previewOrigin?: string;
  user?: AuthUser;
}

export interface AdminUser {
  id: string;
  username: string;
  displayName: string;
  role: 'admin' | 'user';
  disabled: boolean;
  createdAt: string;
  lastLoginAt?: string;
  projects: Record<string, string>;
}

export interface ProjectMember {
  projectId: string;
  userId: string;
  username: string;
  displayName: string;
  role: 'member' | 'viewer';
  addedAt: string;
}

export interface InviteProjectGrant {
  projectId: string;
  projectName?: string;
  role: 'member' | 'viewer';
}

export interface Invite {
  id: string;
  role: 'admin' | 'user';
  projects: InviteProjectGrant[];
  createdBy: string;
  note?: string;
  expiresAt: string;
  usedAt?: string;
  usedBy?: string;
  createdAt: string;
}

export type ThreadMode = 'work' | 'verify' | 'readonly';
export type ThreadStatus =
  | 'queued'
  | 'running'
  | 'waiting_decision'
  | 'waiting_permission'
  | 'waiting_merge'
  | 'blocked'
  | 'completed'
  | 'failed'
  | 'cancelled';

export interface Thread {
  id: string;
  projectId: string;
  kind: 'coordinator' | 'session';
  parentId?: string;
  title: string;
  mode: ThreadMode;
  status: ThreadStatus;
  resolution: 'open' | 'resolved';
  execMode?: 'direct' | 'worktree';
  workspaceRef?: string;
  nodeId?: string;
  engine?: string;
  model?: string;
  createdAt: string;
  updatedAt: string;
  closedAt?: string;
}

export interface ThreadPulse {
  todo?: string;
  todoDone: number;
  todoTotal: number;
  report?: string;
  activityTitle?: string;
  pendingActions: number;
}

export interface Attachment {
  id: string;
  url: string;
  mime: string;
  name: string;
  size?: number;
}

export interface Message {
  rowId?: number;
  id: string;
  projectId: string;
  threadId: string;
  role: 'user' | 'assistant' | 'system';
  kind: 'chat' | 'report' | 'note' | 'dispatch' | 'decision' | 'permission';
  body: string;
  reasoning?: string;
  refs: string;
  attachments?: string;
  authorName?: string;
  durationMs?: number;
  at: string;
}

export interface ActivitySummary {
  total: number;
  running: number;
  done: number;
  error: number;
  read: number;
  edit: number;
  command: number;
  search: number;
  mcp: number;
  other: number;
}

export interface Activity {
  id: string;
  projectId: string;
  threadId: string;
  turnId?: string;
  externalId: string;
  kind: 'read' | 'edit' | 'command' | 'search' | 'mcp' | 'thought' | 'plan' | 'other';
  title: string;
  status: 'running' | 'done' | 'error';
  inputSummary?: string;
  outputSummary?: string;
  locations?: string;
  startedAt: string;
  endedAt?: string;
}

export interface Todo {
  id: string;
  threadId: string;
  text: string;
  status: 'pending' | 'active' | 'done';
  ord: number;
  updatedAt: string;
}

export interface DecisionOption {
  id: string;
  label: string;
  detail?: string;
}

export interface Decision {
  id: string;
  projectId: string;
  threadId: string;
  question: string;
  options: string;
  chosen: string;
  status: 'pending' | 'decided' | 'superseded';
  createdAt: string;
  decidedAt?: string;
}

export interface PermissionOption {
  optionId: string;
  name: string;
  kind: 'allow_once' | 'allow_always' | 'reject_once' | 'reject_always' | string;
}

export interface Permission {
  id: string;
  projectId: string;
  threadId: string;
  toolCallId?: string;
  title: string;
  kind: string;
  detail?: string;
  options: string;
  chosenOption?: string;
  status: 'pending' | 'decided' | 'cancelled';
  createdAt: string;
  decidedAt?: string;
}

export interface Artifact {
  id: string;
  projectId: string;
  threadId: string;
  kind: 'html' | 'markdown' | 'image' | 'audio' | 'video' | 'file' | 'diff';
  name: string;
  preview?: string;
  currentVersion: number;
  createdAt: string;
  updatedAt: string;
}

export interface Memory {
  id: string;
  projectId: string;
  kind: string;
  path: string;
  title: string;
  appliesWhen: string;
  summary?: string;
  status: string;
  currentVersion: number;
  pinned: boolean;
  reinforce: number;
  source: string;
  useCount: number;
  updatedAt: string;
}

export interface MemoryChange {
  id: string;
  projectId: string;
  summary: string;
  ops: string;
  applied: boolean;
  createdAt: string;
}

export interface MemoryStats {
  bytes: number;
  budgetBytes: number;
  totalCount: number;
  pinnedCount: number;
  topicCount: number;
  omittedCount: number;
  needsCurator: boolean;
  indexPreview: string;
}

export interface DocInfo {
  path: string;
  title: string;
  summary: string;
}

export interface DiffFile {
  path: string;
  status: string;
  additions: number;
  deletions: number;
  patch: string;
}

export interface ThreadDiff {
  execMode: string;
  branch?: string;
  worktreePath?: string;
  previewPath?: string;
  clean: boolean;
  additions: number;
  deletions: number;
  files: DiffFile[];
  summary?: string;
}

export interface CoordinatorStatus {
  busy: boolean;
  phase?: 'thinking' | 'reporting' | string;
  label?: string;
  since?: string;
}

export interface ProjectWebPage {
  path: string;
  name: string;
  title: string;
  preview?: string;
  updatedAt: string;
}

export interface ProjectDetail {
  project: Project;
  myRole?: ProjectRole;
  coordinatorId: string;
  coordinatorMessages: Message[];
  coordinatorHasMore?: boolean;
  coordinatorOldestRowId?: number;
  coordinatorStatus?: CoordinatorStatus;
  threads: Thread[];
  pulse: Record<string, ThreadPulse>;
  artifacts?: Artifact[];
  webPages?: ProjectWebPage[];
}

export interface RunHealth {
  runningTool?: string;
  runningToolSince?: string;
  lastActivityAt?: string;
}

export interface ThreadDetail {
  thread: Thread;
  todos: Todo[];
  messages: Message[];
  hasMoreMessages?: boolean;
  oldestMessageRowId?: number;
  activities: Activity[];
  activitySummary?: ActivitySummary;
  activitiesLoaded?: boolean;
  decisions: Decision[];
  permissions: Permission[];
  artifacts: Artifact[];
  usage: number;
  runningSince?: string | null;
  runHealth?: RunHealth | null;
  lastTurnMs?: number;
  totalRunMs?: number;
  turnCount?: number;
}

export interface ModelOption {
  id: string;
  name: string;
}

export interface EngineStatus {
  engine: 'agy' | 'claude' | 'codex' | 'gemini-cli' | string;
  available: boolean;
  binary?: string;
  resolvedPath?: string;
  fallbackNpx?: boolean;
  models?: ModelOption[];
}

export interface NodeInfo {
  id: string;
  name: string;
  isLocal: boolean;
  online: boolean;
  os: string;
  arch: string;
  hostname?: string;
  engines: EngineStatus[];
  allowedEngines?: string[];
  defaultEngine: string;
  workspaceRoot?: string;
  binarySha256?: string;
  updateAvailable?: boolean;
  runningTurns: number;
  lastSeenAt?: string;
  createdAt?: string;
}

export interface SystemStatus {
  provider: string;
  cliEngine: 'agy' | 'claude' | 'codex' | 'gemini-cli';
  agyAvailable: boolean;
  agyResolvedPath?: string;
  claudeAvailable?: boolean;
  claudeResolvedPath?: string;
  codexAvailable?: boolean;
  codexResolvedPath?: string;
  engines?: EngineStatus[];
  apiKeyConfigured: boolean;
  oauthConfigured: boolean;
  cliAuthMode: 'oauth' | 'apikey';
  coordinatorModel: string;
  curatorModel: string;
  cliBinary: string;
  cliAvailable: boolean;
  cliResolvedPath?: string;
  cliFallbackNpx: boolean;
  cliModel?: string;
  permissionPolicy: 'smart' | 'auto' | 'yolo' | 'ask';
  showActivityTrace?: boolean;
}

export interface PromptsConfig {
  coordinator?: string;
  coordinatorReport?: string;
  sessionWork?: string;
  memoryScribe?: string;
  memoryCurator?: string;
}

export interface Settings {
  provider: 'agy' | 'claude' | 'codex' | 'gemini-cli' | 'gemini' | 'mock';
  cliEngine: 'agy' | 'claude' | 'codex' | 'gemini-cli';
  apiKeyConfigured: boolean;
  oauthConfigured: boolean;
  cliAuthMode: 'oauth' | 'apikey';
  coordinatorModel: string;
  curatorModel: string;
  coordinatorThinking: string;
  cliBinary: string;
  cliModel: string;
  permissionPolicy: 'smart' | 'auto' | 'yolo' | 'ask';
  sandbox: boolean;
  showActivityTrace?: boolean;
  previewOrigin?: string;
  prompts?: PromptsConfig;
  defaultPrompts?: PromptsConfig;
}

export interface SSEEnvelope {
  projectId: string;
  seq: number;
  type: string;
  threadId?: string;
  turnId?: string;
  payload?: unknown;
  at: string;
  ephemeral?: boolean;
}
