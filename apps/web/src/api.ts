import type {
  Activity,
  AdminUser,
  Artifact,
  Attachment,
  AuthStatus,
  AuthUser,
  DocInfo,
  Invite,
  InviteProjectGrant,
  Memory,
  MemoryChange,
  MemoryStats,
  Message,
  ModelOption,
  NodeInfo,
  Project,
  ProjectDetail,
  ProjectMember,
  Settings,
  StudioOverview,
  SystemStatus,
  Thread,
  ThreadDetail,
  ThreadDiff,
} from './types';

const TOKEN_KEY = 'agu.token';
let unauthorizedListener: (() => void) | null = null;

export function setUnauthorizedListener(cb: (() => void) | null) {
  unauthorizedListener = cb;
}

// Capture LAN access token from ?token=... once and strip it from address bar (reused from v1).
(function captureToken() {
  if (typeof window === 'undefined') return;
  try {
    const u = new URL(window.location.href);
    const t = u.searchParams.get('token');
    if (!t) return;
    localStorage.setItem(TOKEN_KEY, t);
    u.searchParams.delete('token');
    window.history.replaceState({}, '', u.pathname + (u.search ? u.search : '') + u.hash);
  } catch {
    // ignore invalid URL
  }
})();

export function authToken(): string {
  try {
    return localStorage.getItem(TOKEN_KEY) || '';
  } catch {
    return '';
  }
}

export function setAuthToken(token: string) {
  try {
    if (token.trim()) localStorage.setItem(TOKEN_KEY, token.trim());
    else localStorage.removeItem(TOKEN_KEY);
  } catch {
    // ignore storage failures
  }
}

let allowedTokenOrigins = new Set<string>();

export function setAllowedTokenOrigins(origins: string[]): void {
  const next = new Set<string>();
  for (const raw of origins) {
    const trimmed = (raw || '').trim();
    if (!trimmed) continue;
    try {
      next.add(new URL(trimmed, window.location.origin).origin);
    } catch {
      // ignore invalid origin
    }
  }
  allowedTokenOrigins = next;
}

export function isTrustedAppOrigin(url: string): boolean {
  if (!url) return false;
  try {
    const parsed = new URL(url, window.location.origin);
    if (parsed.origin === window.location.origin) return true;
    return allowedTokenOrigins.has(parsed.origin);
  } catch {
    return false;
  }
}

export function withToken(url: string): string {
  const t = authToken();
  if (!t || !url) return url;
  // Never append AGU access tokens to untrusted third-party origins or data:/blob: URLs.
  if (/^(data:|blob:|mailto:|javascript:)/i.test(url.trim())) return url;
  try {
    const parsed = new URL(url, window.location.origin);
    if (parsed.origin !== window.location.origin && !allowedTokenOrigins.has(parsed.origin)) {
      return url;
    }
    if (!parsed.searchParams.has('token')) {
      parsed.searchParams.set('token', t);
    }
    // Preserve relative paths when caller passed a same-origin relative URL.
    if (url.startsWith('/') && !url.startsWith('//')) {
      return `${parsed.pathname}${parsed.search}${parsed.hash}`;
    }
    return parsed.toString();
  } catch {
    return url;
  }
}

export function withThumb(url: string, width = 480): string {
  if (!url) return url;
  if (/^(data:|blob:)/i.test(url) || /\.svg(\?|$)/i.test(url)) return withToken(url);
  const sep = url.includes('?') ? '&' : '?';
  const resized = url.includes('w=') ? url : `${url}${sep}w=${width}`;
  return withToken(resized);
}

async function request<T>(url: string, init?: RequestInit): Promise<T> {
  const token = authToken();
  const res = await fetch(url, {
    credentials: 'same-origin',
    ...init,
    headers: {
      ...(init?.body && !(init.body instanceof FormData) ? { 'Content-Type': 'application/json' } : {}),
      ...(token ? { 'X-AGU-Token': token } : {}),
      ...(init?.headers || {}),
    },
  });
  if (!res.ok) {
    let msg = `请求失败 (${res.status})`;
    try {
      const data = await res.json();
      if (data?.error) msg = data.error;
    } catch {
      // ignore parse failure
    }
    if (res.status === 401 && !url.startsWith('/api/auth/')) {
      unauthorizedListener?.();
    }
    throw new Error(msg);
  }
  if (res.status === 204) return undefined as T;
  const text = await res.text();
  if (!text) return undefined as T;
  return JSON.parse(text) as T;
}

export const api = {
  // Auth & Invites
  authMe: () => request<AuthStatus>('/api/auth/me'),
  authSetup: (body: { username: string; displayName?: string; password: string }) =>
    request<{ user: AuthUser }>('/api/auth/setup', { method: 'POST', body: JSON.stringify(body) }),
  authLogin: (body: { username: string; password: string }) =>
    request<{ user: AuthUser }>('/api/auth/login', { method: 'POST', body: JSON.stringify(body) }),
  authLogout: () => request<{ ok: boolean }>('/api/auth/logout', { method: 'POST' }),
  authChangePassword: (body: { currentPassword: string; newPassword: string }) =>
    request<{ ok: boolean }>('/api/auth/password', { method: 'POST', body: JSON.stringify(body) }),
  getInvite: (token: string) => request<Invite>(`/api/auth/invite/${encodeURIComponent(token)}`),
  acceptInvite: (body: { token: string; username: string; displayName?: string; password: string }) =>
    request<{ user: AuthUser }>('/api/auth/accept-invite', { method: 'POST', body: JSON.stringify(body) }),

  // Admin: Users, Project RBAC & Invites
  adminListUsers: () => request<AdminUser[]>('/api/admin/users'),
  adminCreateUser: (body: {
    username: string;
    displayName?: string;
    password: string;
    role: 'admin' | 'user';
    projects?: InviteProjectGrant[];
  }) => request<AdminUser>('/api/admin/users', { method: 'POST', body: JSON.stringify(body) }),
  adminUpdateUser: (
    id: string,
    body: { displayName?: string; role?: 'admin' | 'user'; disabled?: boolean; password?: string },
  ) => request<AdminUser>(`/api/admin/users/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  adminDeleteUser: (id: string) => request<{ ok: boolean }>(`/api/admin/users/${id}`, { method: 'DELETE' }),
  adminListProjectMembers: (projectId: string) =>
    request<ProjectMember[]>(`/api/admin/projects/${projectId}/members`),
  adminSetProjectMember: (projectId: string, userId: string, role: 'member' | 'viewer' | '') =>
    request<ProjectMember[]>(`/api/admin/projects/${projectId}/members`, {
      method: 'PUT',
      body: JSON.stringify({ userId, role }),
    }),
  adminListInvites: () => request<Invite[]>('/api/admin/invites'),
  adminCreateInvite: (body: {
    role: 'admin' | 'user';
    projects: InviteProjectGrant[];
    note?: string;
    expireHours?: number;
  }) => request<{ invite: Invite; token: string }>('/api/admin/invites', { method: 'POST', body: JSON.stringify(body) }),
  adminDeleteInvite: (id: string) => request<{ ok: boolean }>(`/api/admin/invites/${id}`, { method: 'DELETE' }),

  health: () =>
    request<{ ok: boolean; version: string; provider: string; previewPort: string; previewOrigin?: string }>(
      '/api/health',
    ),
  systemStatus: () => request<SystemStatus>('/api/system/status'),
  systemModels: (refresh = false) =>
    request<ModelOption[]>(`/api/system/models${refresh ? '?refresh=1' : ''}`),
  getSettings: () => request<Settings>('/api/settings'),
  patchSettings: (body: Partial<Settings> & { apiKey?: string }) =>
    request<Settings>('/api/settings', { method: 'PATCH', body: JSON.stringify(body) }),

  getStudio: () => request<StudioOverview>('/api/studio'),
  listGlobalMemories: () => request<Memory[]>('/api/global/memories'),
  getGlobalMemoryStats: () => request<MemoryStats>('/api/global/memories/stats'),

  // Nodes & Multi-Machine Roots
  listNodes: () => request<NodeInfo[]>('/api/nodes'),
  createNode: (input: {
    name: string;
    defaultEngine?: string;
    workspaceRoot?: string;
    allowedEngines?: string[];
  }) =>
    request<{ node: NodeInfo; token: string }>('/api/nodes', {
      method: 'POST',
      body: JSON.stringify(input),
    }),
  updateNode: (
    id: string,
    input: {
      name?: string;
      defaultEngine?: string;
      workspaceRoot?: string;
      allowedEngines?: string[];
    },
  ) =>
    request<NodeInfo>(`/api/nodes/${encodeURIComponent(id)}`, {
      method: 'PATCH',
      body: JSON.stringify(input),
    }),
  deleteNode: async (id: string): Promise<void> => {
    await request<{ ok?: boolean } | void>(`/api/nodes/${encodeURIComponent(id)}`, {
      method: 'DELETE',
    });
  },
  rotateNodeToken: (id: string) =>
    request<{ node: NodeInfo; token: string }>(`/api/nodes/${encodeURIComponent(id)}/rotate-token`, {
      method: 'POST',
    }),
  triggerNodeUpdate: (id: string) =>
    request<{ ok: boolean; sha256?: string; size?: number }>(
      `/api/nodes/${encodeURIComponent(id)}/update`,
      { method: 'POST', body: JSON.stringify({}) },
    ),
  getProjectNodeRoots: (projectId: string) =>
    request<Record<string, string>>(`/api/projects/${encodeURIComponent(projectId)}/node-roots`),
  setProjectNodeRoot: (projectId: string, nodeId: string, rootPath: string) =>
    request<Record<string, string>>(`/api/projects/${encodeURIComponent(projectId)}/node-roots`, {
      method: 'PUT',
      body: JSON.stringify({ nodeId, rootPath }),
    }),

  listProjects: () => request<Project[]>('/api/projects'),
  createProject: (body: {
    name: string;
    root: string;
    goal?: string;
    instructions?: string;
    createDir?: boolean;
    inheritGlobalMemory?: boolean;
  }) => request<Project>('/api/projects', { method: 'POST', body: JSON.stringify(body) }),
  getProject: (id: string) => request<ProjectDetail>(`/api/projects/${id}`),
  updateProject: (
    id: string,
    body: { name?: string; root?: string; goal?: string; instructions?: string; inheritGlobalMemory?: boolean },
  ) => request<Project>(`/api/projects/${id}`, { method: 'PATCH', body: JSON.stringify(body) }),
  deleteProject: (id: string) => request<{ ok: boolean }>(`/api/projects/${id}`, { method: 'DELETE' }),

  sendProjectMessage: (projectId: string, content: string, attachmentIds: string[], operationId: string) =>
    request<Message>(`/api/projects/${projectId}/messages`, {
      method: 'POST',
      body: JSON.stringify({ content, attachmentIds, operationId }),
    }),

  createThread: (
    projectId: string,
    body: {
      title?: string;
      task: string;
      mode?: string;
      nodeId?: string;
      engine?: string;
      model?: string;
      isolated?: boolean;
      attachmentIds?: string[];
    },
  ) => request<Thread>(`/api/projects/${projectId}/threads`, { method: 'POST', body: JSON.stringify(body) }),

  getThread: (id: string) => request<ThreadDetail>(`/api/threads/${encodeURIComponent(id)}`),
  listThreadActivities: (threadId: string, offset = 0, limit = 60) =>
    request<{ activities: Activity[]; total: number; offset: number; limit: number; hasMore: boolean }>(
      `/api/threads/${threadId}/activities?offset=${offset}&limit=${limit}`,
    ),
  listThreadMessages: (threadId: string, before?: number, limit = 20) => {
    const q = new URLSearchParams({ limit: String(limit) });
    if (before && before > 0) q.set('before', String(before));
    return request<{ messages: Message[]; hasMore: boolean; oldestRowId: number }>(
      `/api/threads/${threadId}/messages?${q.toString()}`,
    );
  },
  sendThreadMessage: (
    threadId: string,
    content: string,
    attachmentIds: string[],
    operationId: string,
    interrupt = false,
  ) =>
    request<Message>(`/api/threads/${threadId}/messages`, {
      method: 'POST',
      body: JSON.stringify({ content, attachmentIds, operationId, interrupt }),
    }),

  threadDiff: (threadId: string) => request<ThreadDiff>(`/api/threads/${threadId}/diff`),
  verifyThread: (threadId: string, criteria?: string) =>
    request<Thread>(`/api/threads/${threadId}/verify`, {
      method: 'POST',
      body: JSON.stringify({ criteria: criteria || '' }),
    }),
  mergeThread: (threadId: string) => request<{ ok: boolean }>(`/api/threads/${threadId}/merge`, { method: 'POST' }),
  discardThread: (threadId: string) => request<{ ok: boolean }>(`/api/threads/${threadId}/discard`, { method: 'POST' }),
  cancelThread: (threadId: string, resume = false) =>
    request<{ ok: boolean }>(`/api/threads/${threadId}/cancel`, {
      method: 'POST',
      body: resume ? JSON.stringify({ resume: true }) : undefined,
    }),
  retryThread: (threadId: string) => request<{ ok: boolean }>(`/api/threads/${threadId}/retry`, { method: 'POST' }),
  resolveThread: (threadId: string) => request<{ ok: boolean }>(`/api/threads/${threadId}/resolve`, { method: 'POST' }),
  reopenThread: (threadId: string) => request<{ ok: boolean }>(`/api/threads/${threadId}/reopen`, { method: 'POST' }),
  setThreadMode: (threadId: string, mode: 'work' | 'readonly') =>
    request<Thread>(`/api/threads/${threadId}/mode`, { method: 'POST', body: JSON.stringify({ mode }) }),
  setThreadModel: (threadId: string, model: string) =>
    request<Thread>(`/api/threads/${threadId}/model`, { method: 'POST', body: JSON.stringify({ model }) }),
  setThreadTarget: (
    threadId: string,
    input: { nodeId?: string; engine?: string; model?: string },
  ) =>
    request<Thread>(`/api/threads/${encodeURIComponent(threadId)}/target`, {
      method: 'POST',
      body: JSON.stringify(input),
    }),

  chooseDecision: (decisionId: string, optionId: string) =>
    request(`/api/decisions/${decisionId}/choose`, { method: 'POST', body: JSON.stringify({ optionId }) }),
  decidePermission: (permissionId: string, optionId: string) =>
    request(`/api/permissions/${permissionId}/decide`, { method: 'POST', body: JSON.stringify({ optionId }) }),

  listArtifacts: (projectId: string) => request<Artifact[]>(`/api/projects/${projectId}/artifacts`),
  getArtifact: (id: string) =>
    request<{ artifact: Artifact; content: string; mime?: string; binary?: boolean; size?: number; rawUrl?: string }>(
      `/api/artifacts/${encodeURIComponent(id)}`,
    ),

  listMemories: (projectId: string) => request<Memory[]>(`/api/projects/${projectId}/memories`),
  getMemoryStats: (projectId: string) => request<MemoryStats>(`/api/projects/${projectId}/memories/stats`),
  getMemoryBody: (projectId: string, path: string) =>
    request<{ memory: Memory; body: string; sources: Array<{ id: string; title: string; status: string }> }>(
      `/api/projects/${projectId}/memories/body?path=${encodeURIComponent(path)}`,
    ),
  writeMemory: (
    projectId: string,
    body: { path: string; title: string; appliesWhen?: string; body: string; pinned?: boolean; scope?: 'project' | 'global' },
  ) => request<Memory>(`/api/projects/${projectId}/memories`, { method: 'POST', body: JSON.stringify(body) }),
  promoteMemoryToGlobal: (projectId: string, path: string, pinned?: boolean) =>
    request<Memory>(`/api/projects/${projectId}/memories/promote`, {
      method: 'POST',
      body: JSON.stringify(pinned === undefined ? { path } : { path, pinned }),
    }),
  setMemoryPinned: (projectId: string, path: string, pinned: boolean) =>
    request<Memory>(`/api/projects/${projectId}/memories/pin`, {
      method: 'PATCH',
      body: JSON.stringify({ path, pinned }),
    }),
  deleteMemory: (projectId: string, path: string) =>
    request<{ ok: boolean }>(`/api/projects/${projectId}/memories?path=${encodeURIComponent(path)}`, {
      method: 'DELETE',
    }),
  consolidateMemory: (projectId: string) =>
    request<{ ok: boolean }>(`/api/projects/${projectId}/memory/consolidate`, { method: 'POST' }),
  listMemoryChanges: (projectId: string) =>
    request<MemoryChange[]>(`/api/projects/${projectId}/memory/changes`),

  listDocs: (projectId: string) => request<DocInfo[]>(`/api/projects/${projectId}/docs`),
  getDocBody: (projectId: string, path: string) =>
    request<{ path: string; body: string }>(`/api/projects/${projectId}/docs/body?path=${encodeURIComponent(path)}`),
  getProjectFile: (projectId: string, path: string, threadId?: string) => {
    const q = new URLSearchParams({ path });
    if (threadId) q.set('thread', threadId);
    return request<{ path: string; body: string; kind?: string; previewPath?: string }>(
      `/api/projects/${projectId}/file?${q.toString()}`,
    );
  },

  uploadImage: async (projectId: string, file: File): Promise<Attachment> => {
    const fd = new FormData();
    fd.append('file', file);
    return request<Attachment>(`/api/projects/${projectId}/uploads`, { method: 'POST', body: fd });
  },
};

export function parseJSONSafe<T>(raw: string | undefined, fallback: T): T {
  if (!raw) return fallback;
  try {
    const parsed = JSON.parse(raw);
    if (parsed === null || parsed === undefined) return fallback;
    if (Array.isArray(fallback) && !Array.isArray(parsed)) return fallback;
    return parsed as T;
  } catch {
    return fallback;
  }
}

export function newOpId(): string {
  return `op_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 8)}`;
}

export function plainSummary(raw?: string): string {
  if (!raw) return '';
  return raw
    .replace(/<!--[\s\S]*?-->/g, '')
    .replace(/^#{1,6}\s+/gm, '')
    .replace(/\*\*(.*?)\*\*/g, '$1')
    .replace(/`([^`]+)`/g, '$1')
    .replace(/^[-*]\s+/gm, '')
    .replace(/\s+/g, ' ')
    .trim();
}

export function mergeMessagePages(older: Message[], newer: Message[]): Message[] {
  const byId = new Map<string, Message>();
  const order: string[] = [];
  for (const m of older) {
    if (!byId.has(m.id)) order.push(m.id);
    byId.set(m.id, m);
  }
  for (const m of newer) {
    if (!byId.has(m.id)) order.push(m.id);
    byId.set(m.id, m);
  }
  const merged = order.map((id) => byId.get(id)!);
  if (merged.every((m) => typeof m.rowId === 'number' && m.rowId > 0)) {
    merged.sort((a, b) => (a.rowId || 0) - (b.rowId || 0));
  }
  return merged;
}
