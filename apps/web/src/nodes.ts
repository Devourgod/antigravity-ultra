import type { EngineStatus, ModelOption, NodeInfo, Project, SystemStatus, Thread } from './types';

export const KNOWN_ENGINES = ['agy', 'claude', 'codex', 'gemini-cli'] as const;

export const FALLBACK_CLAUDE_MODELS: ModelOption[] = [
  { id: 'claude-sonnet-4-6', name: 'Claude Sonnet 4.6' },
  { id: 'claude-opus-4-6', name: 'Claude Opus 4.6' },
  { id: 'claude-haiku-4-5', name: 'Claude Haiku 4.5' },
  { id: 'sonnet', name: 'Sonnet (alias)' },
  { id: 'opus', name: 'Opus (alias)' },
  { id: 'haiku', name: 'Haiku (alias)' },
];

const CODEX_REASONING_TIERS = [
  { id: 'low', label: 'Low' },
  { id: 'medium', label: 'Medium' },
  { id: 'high', label: 'High' },
  { id: 'xhigh', label: 'Extra High' },
  { id: 'max', label: 'Max' },
] as const;

const CODEX_BASE_MODELS: ModelOption[] = [
  { id: 'gpt-6.3-astra', name: 'GPT-6.3-Astra' },
  { id: 'gpt-6.2-sol', name: 'GPT-6.2-Sol' },
  { id: 'gpt-6.2-astra', name: 'GPT-6.2-Astra' },
  { id: 'gpt-6.1-terra', name: 'GPT-6.1 Terra' },
  { id: 'gpt-6.1-sol', name: 'GPT-6.1-Sol' },
  { id: 'gpt-6-astra', name: 'GPT-6-Astra' },
  { id: 'gpt-6-sol', name: 'GPT-6-Sol' },
  { id: 'gpt-6-luna', name: 'GPT-6-Luna' },
  { id: 'gpt-5.6-luna', name: 'GPT-5.6-Luna' },
];

export const FALLBACK_CODEX_MODELS: ModelOption[] = CODEX_BASE_MODELS.flatMap((m) =>
  CODEX_REASONING_TIERS.map((tier) => ({
    id: `${m.id}@${tier.id}`,
    name: `${m.name} (${tier.label})`,
  })),
);

export function engineShortLabel(engine?: string): string {
  const clean = (engine || '').trim();
  if (!clean) return 'agy';
  return clean;
}

export function engineDisplayName(engine?: string): string {
  switch ((engine || '').trim()) {
    case 'agy':
      return 'Antigravity';
    case 'claude':
      return 'Claude Code';
    case 'codex':
      return 'Codex CLI';
    case 'gemini-cli':
      return 'Gemini CLI';
    default:
      return (engine || '').trim() || 'Antigravity';
  }
}

export function engineTextClass(engine?: string): string {
  switch ((engine || '').trim()) {
    case 'claude':
      return 'text-[#e09f67]';
    case 'codex':
      return 'text-[#38bdf8]';
    case 'gemini-cli':
      return 'text-[#58c08d]';
    default:
      return 'text-[#7aa7f7]';
  }
}

export function sortNodes(nodes: NodeInfo[]): NodeInfo[] {
  return [...nodes].sort((a, b) => {
    const aLocal = a.isLocal || a.id === 'local' ? 0 : 1;
    const bLocal = b.isLocal || b.id === 'local' ? 0 : 1;
    if (aLocal !== bLocal) return aLocal - bLocal;
    const aOnline = a.online ? 0 : 1;
    const bOnline = b.online ? 0 : 1;
    if (aOnline !== bOnline) return aOnline - bOnline;
    return (a.name || a.id).localeCompare(b.name || b.id, 'zh-CN');
  });
}

export function buildFallbackLocalNode(systemStatus?: SystemStatus): NodeInfo {
  const engines: EngineStatus[] =
    systemStatus?.engines && systemStatus.engines.length > 0
      ? systemStatus.engines
      : [
          {
            engine: 'agy',
            available: Boolean(systemStatus?.agyAvailable),
            resolvedPath: systemStatus?.agyResolvedPath,
          },
          {
            engine: 'claude',
            available: Boolean(systemStatus?.claudeAvailable),
            resolvedPath: systemStatus?.claudeResolvedPath,
          },
          {
            engine: 'codex',
            available: Boolean(systemStatus?.codexAvailable),
            resolvedPath: systemStatus?.codexResolvedPath,
          },
          {
            engine: 'gemini-cli',
            available: Boolean(systemStatus?.cliAvailable),
            resolvedPath: systemStatus?.cliResolvedPath,
            fallbackNpx: systemStatus?.cliFallbackNpx,
          },
        ];
  return {
    id: 'local',
    name: '本机',
    isLocal: true,
    online: true,
    os: '',
    arch: '',
    engines,
    defaultEngine: systemStatus?.cliEngine || 'agy',
    runningTurns: 0,
  };
}

export function ensureNodesWithLocal(nodes: NodeInfo[], systemStatus?: SystemStatus): NodeInfo[] {
  if (nodes.length > 0) return sortNodes(nodes);
  return [buildFallbackLocalNode(systemStatus)];
}

export function resolveNode(
  nodes: NodeInfo[],
  nodeId?: string,
  systemStatus?: SystemStatus,
): NodeInfo {
  const id = (nodeId || '').trim() || 'local';
  const hit = nodes.find((n) => n.id === id || (id === 'local' && n.isLocal));
  if (hit) return hit;
  if (id === 'local') return buildFallbackLocalNode(systemStatus);
  return {
    id,
    name: id,
    isLocal: false,
    online: false,
    os: '',
    arch: '',
    engines: [],
    defaultEngine: systemStatus?.cliEngine || 'agy',
    runningTurns: 0,
  };
}

export function getNodeDisplayName(node?: Pick<NodeInfo, 'id' | 'name' | 'isLocal'> | null, nodeId?: string): string {
  const id = (nodeId || node?.id || '').trim() || 'local';
  if (node?.isLocal || id === 'local') {
    const raw = (node?.name || '').trim();
    if (!raw || raw.toLowerCase() === 'local') return '本机';
    return raw;
  }
  return (node?.name || '').trim() || id;
}

export interface ResolvedThreadTarget {
  nodeId: string;
  node: NodeInfo;
  nodeName: string;
  engine: string;
  isRemote: boolean;
  online: boolean;
}

export function getEffectiveThreadTarget(
  thread: Pick<Thread, 'nodeId' | 'engine'> | null | undefined,
  nodes: NodeInfo[],
  systemStatus?: SystemStatus,
): ResolvedThreadTarget {
  const nodeId = (thread?.nodeId || '').trim() || 'local';
  const node = resolveNode(nodes, nodeId, systemStatus);
  const isRemote = !node.isLocal && nodeId !== 'local';
  const engine =
    (thread?.engine || '').trim() ||
    node.defaultEngine ||
    systemStatus?.cliEngine ||
    'agy';
  return {
    nodeId,
    node,
    nodeName: getNodeDisplayName(node, nodeId),
    engine,
    isRemote,
    online: node.isLocal || node.online,
  };
}

export function getModelsForTarget(
  nodes: NodeInfo[],
  nodeId: string,
  engine: string,
  fallbackModels: ModelOption[],
  systemStatus?: SystemStatus,
): ModelOption[] {
  const cleanEngine = (engine || '').trim() || systemStatus?.cliEngine || 'agy';
  const node = resolveNode(nodes, nodeId, systemStatus);
  const nodeEng = (node.engines || []).find((e) => e.engine === cleanEngine);
  if (nodeEng?.models && nodeEng.models.length > 0) {
    return nodeEng.models;
  }
  const sysEng = (systemStatus?.engines || []).find((e) => e.engine === cleanEngine);
  if (sysEng?.models && sysEng.models.length > 0) {
    return sysEng.models;
  }
  if (cleanEngine === 'agy' && fallbackModels.length > 0) {
    return fallbackModels;
  }
  if (cleanEngine === (systemStatus?.cliEngine || 'agy') && fallbackModels.length > 0) {
    return fallbackModels;
  }
  if (cleanEngine === 'claude') {
    return FALLBACK_CLAUDE_MODELS;
  }
  if (cleanEngine === 'codex') {
    return FALLBACK_CODEX_MODELS;
  }
  return [];
}

function sanitizeDirSegment(raw: string): string {
  const cleaned = raw
    .trim()
    .replace(/[\x00-\x1f\x7f]/g, '')
    .replace(/[<>:"/\\|?*]/g, '_')
    .replace(/^\.+|\.+$/g, '')
    .trim();
  if (!cleaned || cleaned === '.' || cleaned === '..') return '';
  return cleaned;
}

export function getProjectFolderName(project: Project | null | undefined): string {
  if (!project) return '';
  const rawRoot = (project.root || '').trim().replace(/[/\\]+$/, '');
  if (rawRoot && !(rawRoot.length === 2 && rawRoot[1] === ':')) {
    const parts = rawRoot.split(/[/\\]/);
    const base = sanitizeDirSegment(parts[parts.length - 1] || '');
    if (base) return base;
  }
  const byName = sanitizeDirSegment(project.name || '');
  if (byName) return byName;
  return sanitizeDirSegment(project.id || '');
}

export function deriveNodeProjectDir(
  project: Project | null | undefined,
  node: Pick<NodeInfo, 'workspaceRoot' | 'os'> | null | undefined,
): string {
  const base = (node?.workspaceRoot || '').trim();
  if (!base || !project) return '';
  const folder = getProjectFolderName(project);
  if (!folder) return '';
  const os = (node?.os || '').trim().toLowerCase();
  const isWin = os === 'windows' || (!os && base.includes('\\'));
  const trimmed = base.replace(/[/\\]+$/, '');
  if (isWin) {
    return trimmed ? `${trimmed}\\${folder}` : `\\${folder}`;
  }
  return trimmed ? `${trimmed}/${folder}` : `/${folder}`;
}

export function isProjectRootMapped(
  project: Project | null | undefined,
  nodeId?: string,
  nodes?: NodeInfo[],
): boolean {
  const id = (nodeId || '').trim() || 'local';
  if (id === 'local') return true;
  if (!project) return true;
  const val = project.nodeRoots?.[id];
  if (val && val.trim()) return true;
  if (nodes && nodes.length > 0) {
    const n = nodes.find((item) => item.id === id);
    if (n?.workspaceRoot && n.workspaceRoot.trim()) return true;
  }
  return false;
}

export function getOrderedEnginesForNode(node: NodeInfo): EngineStatus[] {
  const byName = new Map<string, EngineStatus>();
  for (const e of node.engines || []) {
    if (e?.engine) byName.set(e.engine, e);
  }
  const out: EngineStatus[] = [];
  for (const key of KNOWN_ENGINES) {
    const existing = byName.get(key);
    if (existing) {
      out.push(existing);
      byName.delete(key);
    } else if (!node.engines || node.engines.length === 0) {
      out.push({ engine: key, available: true });
    } else {
      out.push({ engine: key, available: false });
    }
  }
  for (const rest of byName.values()) {
    out.push(rest);
  }
  return out;
}

export function getAllowedEngineSet(node: Pick<NodeInfo, 'allowedEngines'> | null | undefined): Set<string> | null {
  const list = (node?.allowedEngines || []).map((x) => x.trim()).filter(Boolean);
  if (list.length === 0) return null;
  return new Set(list);
}

export function getSelectableEnginesForNode(node: NodeInfo): EngineStatus[] {
  const ordered = getOrderedEnginesForNode(node);
  const allowedSet = getAllowedEngineSet(node);
  if (!allowedSet) return ordered;
  const filtered = ordered.filter((e) => allowedSet.has(e.engine));
  return filtered.length > 0 ? filtered : ordered;
}

export function shouldShowThreadBadge(
  thread: Pick<Thread, 'nodeId' | 'engine'>,
  nodes: NodeInfo[],
  systemStatus?: SystemStatus,
): boolean {
  const nodeId = (thread.nodeId || '').trim() || 'local';
  const defaultEngine = systemStatus?.cliEngine || 'agy';
  const engine = (thread.engine || '').trim();
  const hasRemoteNodes = nodes.some((n) => !n.isLocal && n.id !== 'local');
  if (nodeId !== 'local') return true;
  if (engine && engine !== defaultEngine) return true;
  return hasRemoteNodes;
}
