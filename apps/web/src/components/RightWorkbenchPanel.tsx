import { useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertCircle,
  AlertTriangle,
  BookOpen,
  Brain,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  FileText,
  FolderGit2,
  FolderKanban,
  Globe,
  Layers,
  Loader2,
  Maximize2,
  MessageSquare,
  Minimize2,
  PanelRightClose,
  Pencil,
  Pin,
  PinOff,
  Plus,
  RefreshCw,
  Search,
  Sparkles,
  Trash2,
  X,
  XCircle,
} from 'lucide-react';
import type {
  Artifact,
  DocInfo,
  Memory,
  MemoryChange,
  MemoryStats,
  ModelOption,
  NodeInfo,
  Project,
  ProjectWebPage,
  StudioOverview,
  SystemStatus,
  Thread,
  ThreadPulse,
} from '../types';
import { api, plainSummary } from '../api';
import { swrCache } from '../cache';
import {
  getEffectiveThreadTarget,
  getModelsForTarget,
  isProjectRootMapped,
} from '../nodes';
import { NodeTargetPicker, ThreadTargetBadge } from './NodeTargetPicker';

export type RightWorkbenchTab = 'threads' | 'context';

interface RightWorkbenchPanelProps {
  project: Project;
  threads: Thread[];
  pulse: Record<string, ThreadPulse>;
  artifacts: Artifact[];
  webPages?: ProjectWebPage[];
  studioOverview?: StudioOverview | null;
  nodes?: NodeInfo[];
  systemStatus?: SystemStatus;
  models?: ModelOption[];
  activeThreadId: string | null;
  activeTab: RightWorkbenchTab;
  expanded: boolean;
  contextRefreshTick: number;
  readOnly?: boolean;
  isAdmin?: boolean;
  onTabChange: (tab: RightWorkbenchTab) => void;
  onSelectProject?: (projectId: string) => void;
  onOpenStudioGlobalMemory?: () => void;
  onSelectThread: (threadId: string) => void;
  onThreadCreated?: (thread: Thread) => void;
  onPrefetchThread?: (threadId: string) => void;
  onBackToList: () => void;
  onToggleExpand: () => void;
  onCollapse: () => void;
  onOpenArtifact: (artifact: Artifact) => void;
  onOpenWebPage?: (page: ProjectWebPage) => void;
  onOpenFile: (path: string) => void;
  onOpenMemory: (path: string, edit?: boolean) => void;
  onOpenMemoryIndex: (memories: Memory[], indexPreview?: string) => void;
  onProjectSaved: (project: Project) => void;
  onOpenNodeSettings?: () => void;
  onOpenProjectRoots?: () => void;
  onToast?: (msg: string) => void;
  sessionPane: React.ReactNode;
}

function formatShortDate(iso?: string): string {
  if (!iso) return '';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  const now = new Date();
  const diffMin = Math.floor((now.getTime() - d.getTime()) / 60000);
  if (diffMin < 1) return '刚刚';
  if (diffMin < 60) return `${diffMin}分钟前`;
  if (
    d.getFullYear() === now.getFullYear() &&
    d.getMonth() === now.getMonth() &&
    d.getDate() === now.getDate()
  ) {
    return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
  }
  return `${d.getMonth() + 1}月${d.getDate()}日`;
}

function threadPreview(t: Thread, p?: ThreadPulse): string {
  if (t.status === 'waiting_decision') return p?.activityTitle || '等待你拍板选择方向';
  if (t.status === 'waiting_permission') return p?.activityTitle || '等待你授权高风险操作';
  if (t.status === 'running' || t.status === 'queued') {
    return p?.activityTitle || p?.todo || '正在后台推进…';
  }
  const rep = plainSummary(p?.report);
  if (rep) return rep;
  if (p?.todo) return p.todo;
  if (t.status === 'failed') return '执行异常，点击查看原因或重试';
  if (t.status === 'completed' || t.status === 'waiting_merge') return '已完成，点击查看详情';
  return '';
}

export function RightWorkbenchPanel({
  project,
  threads,
  pulse,
  artifacts,
  webPages = [],
  studioOverview,
  nodes = [],
  systemStatus,
  models = [],
  activeThreadId,
  activeTab,
  expanded,
  contextRefreshTick,
  readOnly = false,
  isAdmin = true,
  onTabChange,
  onSelectProject,
  onOpenStudioGlobalMemory,
  onSelectThread,
  onThreadCreated,
  onPrefetchThread,
  onBackToList,
  onToggleExpand,
  onCollapse,
  onOpenArtifact,
  onOpenWebPage,
  onOpenFile,
  onOpenMemory,
  onOpenMemoryIndex,
  onProjectSaved,
  onOpenNodeSettings,
  onOpenProjectRoots,
  onToast,
  sessionPane,
}: RightWorkbenchPanelProps) {
  const isStudio = project.kind === 'studio' || project.id === 'prj_studio_hq';
  const [query, setQuery] = useState('');
  const [showResolved, setShowResolved] = useState(false);

  // Quick New Work Session form state (with Node + Engine + Model selector)
  const [showNewSession, setShowNewSession] = useState(false);
  const [newTitle, setNewTitle] = useState('');
  const [newTask, setNewTask] = useState('');
  const [newMode, setNewMode] = useState<'work' | 'readonly'>('work');
  const [newNodeId, setNewNodeId] = useState('local');
  const [newEngine, setNewEngine] = useState<string>(() => systemStatus?.cliEngine || 'agy');
  const [newModel, setNewModel] = useState('');
  const [creatingThread, setCreatingThread] = useState(false);

  useEffect(() => {
    setShowNewSession(false);
  }, [project.id]);

  const newTarget = useMemo(
    () => getEffectiveThreadTarget({ nodeId: newNodeId, engine: newEngine }, nodes, systemStatus),
    [newNodeId, newEngine, nodes, systemStatus],
  );
  const newTargetModels = useMemo(
    () => getModelsForTarget(nodes, newTarget.nodeId, newTarget.engine, models, systemStatus),
    [nodes, newTarget.nodeId, newTarget.engine, models, systemStatus],
  );
  const newTargetOffline = newTarget.isRemote && !newTarget.online;
  const newTargetUnmapped =
    newTarget.isRemote && !isStudio && !isProjectRootMapped(project, newTarget.nodeId, nodes);

  const handleCreateSession = async (e?: React.FormEvent) => {
    e?.preventDefault();
    const taskText = newTask.trim();
    if (!taskText || creatingThread || readOnly) return;
    setCreatingThread(true);
    try {
      const created = await api.createThread(project.id, {
        title: newTitle.trim() || undefined,
        task: taskText,
        mode: newMode,
        nodeId: newTarget.nodeId,
        engine: newTarget.engine,
        model: newModel || undefined,
      });
      setNewTitle('');
      setNewTask('');
      setNewModel('');
      setShowNewSession(false);
      onToast?.(`已在 ${newTarget.nodeName} · ${newTarget.engine} 启动会话「${created.title}」`);
      onThreadCreated?.(created);
    } catch (ex) {
      onToast?.(ex instanceof Error ? ex.message : '创建工作会话失败');
    } finally {
      setCreatingThread(false);
    }
  };

  // Collapsible section toggles for 讨论串 overview
  const [openBoard, setOpenBoard] = useState(true);
  const [boardFilter, setBoardFilter] = useState<'all' | 'web' | 'doc'>('all');
  const [openWaiting, setOpenWaiting] = useState(true);
  const [openRunning, setOpenRunning] = useState(true);
  const [openDone, setOpenDone] = useState(true);

  // Context tab state (Project instructions + Memories + Docs)
  const [instructions, setInstructions] = useState(project.instructions || '');
  const [instDirty, setInstDirty] = useState(false);
  const [instStatus, setInstStatus] = useState('');
  const instTimerRef = useRef<number | null>(null);
  const lastSavedInstRef = useRef(project.instructions || '');

  const [memories, setMemories] = useState<Memory[]>([]);
  const [memStats, setMemStats] = useState<MemoryStats | null>(null);
  const [globalMemStats, setGlobalMemStats] = useState<MemoryStats | null>(null);
  const [memChanges, setMemChanges] = useState<MemoryChange[]>([]);
  const [showChanges, setShowChanges] = useState(false);
  const [docs, setDocs] = useState<DocInfo[]>([]);
  const [contextLoading, setContextLoading] = useState(false);
  const [consolidating, setConsolidating] = useState(false);
  const [togglingGlobal, setTogglingGlobal] = useState(false);
  const [promotingPath, setPromotingPath] = useState('');
  const [showNewMemForm, setShowNewMemForm] = useState(false);
  const [newMemPath, setNewMemPath] = useState('');
  const [newMemTitle, setNewMemTitle] = useState('');
  const [newMemWhen, setNewMemWhen] = useState('');
  const [newMemBody, setNewMemBody] = useState('');
  const [newMemPinned, setNewMemPinned] = useState(false);
  const [savingNewMem, setSavingNewMem] = useState(false);

  const activeProjectIdRef = useRef(project.id);
  activeProjectIdRef.current = project.id;
  const instructionsOwnerRef = useRef(project.id);
  const onProjectSavedRef = useRef(onProjectSaved);
  onProjectSavedRef.current = onProjectSaved;

  const refreshContextData = async (pid: string) => {
    const [mems, stats, changes, docList] = await Promise.all([
      api.listMemories(pid),
      api.getMemoryStats(pid).catch(() => null),
      api.listMemoryChanges(pid).catch(() => []),
      api.listDocs(pid),
    ]);
    swrCache.setContextData(pid, { memories: mems, memStats: stats, memChanges: changes, docs: docList });
    if (activeProjectIdRef.current !== pid) return;
    setMemories(mems);
    setMemStats(stats);
    setMemChanges(changes);
    setDocs(docList);
  };

  useEffect(() => {
    instructionsOwnerRef.current = project.id;
    setInstructions(project.instructions || '');
    lastSavedInstRef.current = project.instructions || '';
    setInstDirty(false);
    setInstStatus('');
    const cached = swrCache.getContextData(project.id);
    if (cached) {
      setMemories(cached.memories);
      setMemStats(cached.memStats);
      setMemChanges(cached.memChanges);
      setDocs(cached.docs);
    } else {
      setMemories([]);
      setMemStats(null);
      setMemChanges([]);
      setDocs([]);
    }
  }, [project.id, project.instructions]);

  useEffect(() => {
    if (activeTab !== 'context') return;
    let alive = true;
    const cached = swrCache.getContextData(project.id);
    if (cached) {
      setMemories(cached.memories);
      setMemStats(cached.memStats);
      setMemChanges(cached.memChanges);
      setDocs(cached.docs);
      setContextLoading(false);
    } else {
      setContextLoading(true);
    }
    Promise.all([
      api.listMemories(project.id),
      api.getMemoryStats(project.id).catch(() => null),
      api.listMemoryChanges(project.id).catch(() => []),
      api.listDocs(project.id),
      isStudio ? Promise.resolve(null) : api.getGlobalMemoryStats().catch(() => null),
    ])
      .then(([mems, stats, changes, docList, gStats]) => {
        if (!alive) return;
        swrCache.setContextData(project.id, { memories: mems, memStats: stats, memChanges: changes, docs: docList });
        setMemories(mems);
        setMemStats(stats);
        setMemChanges(changes);
        setDocs(docList);
        if (!isStudio) setGlobalMemStats(gStats);
      })
      .catch(() => {
        // ignore transient error
      })
      .finally(() => {
        if (alive) setContextLoading(false);
      });
    return () => {
      alive = false;
    };
  }, [activeTab, project.id, contextRefreshTick, isStudio]);

  // 800ms debounced auto-save for project instructions (admin-only)
  useEffect(() => {
    if (!isAdmin) return;
    if (instructionsOwnerRef.current !== project.id) return;
    if (instructions === lastSavedInstRef.current) {
      setInstDirty(false);
      return;
    }
    const targetPid = project.id;
    const textToSave = instructions;
    setInstDirty(true);
    setInstStatus('待保存…');
    if (instTimerRef.current) window.clearTimeout(instTimerRef.current);
    instTimerRef.current = window.setTimeout(async () => {
      try {
        if (activeProjectIdRef.current === targetPid) {
          setInstStatus('保存中…');
        }
        const updated = await api.updateProject(targetPid, { instructions: textToSave });
        if (activeProjectIdRef.current === targetPid) {
          lastSavedInstRef.current = updated.instructions || '';
          setInstDirty(false);
          setInstStatus('已自动保存');
        }
        onProjectSavedRef.current(updated);
      } catch {
        if (activeProjectIdRef.current === targetPid) {
          setInstStatus('保存失败');
        }
      }
    }, 800);
    return () => {
      if (instTimerRef.current) window.clearTimeout(instTimerRef.current);
    };
  }, [instructions, project.id, isAdmin]);

  const handleConsolidate = async () => {
    if (consolidating) return;
    setConsolidating(true);
    try {
      await api.consolidateMemory(project.id);
      await refreshContextData(project.id);
    } finally {
      setConsolidating(false);
    }
  };

  const handleTogglePinMemory = async (m: Memory) => {
    await api.setMemoryPinned(project.id, m.path, !m.pinned);
    await refreshContextData(project.id);
  };

  const handleDeleteMemory = async (m: Memory) => {
    if (!window.confirm(`确定移除记忆「${m.title || m.path}」吗？`)) return;
    await api.deleteMemory(project.id, m.path);
    await refreshContextData(project.id);
  };

  const handleToggleInheritGlobal = async () => {
    if (!isAdmin || togglingGlobal || isStudio) return;
    setTogglingGlobal(true);
    try {
      const next = !(project.inheritGlobalMemory ?? true);
      const updated = await api.updateProject(project.id, { inheritGlobalMemory: next });
      onProjectSaved(updated);
      onToast?.(next ? '已开启继承工作室全局公共记忆' : '已关闭本项目的全局记忆继承');
    } catch (err) {
      onToast?.(err instanceof Error ? err.message : '更新失败');
    } finally {
      setTogglingGlobal(false);
    }
  };

  const handlePromoteToGlobal = async (m: Memory) => {
    if (!isAdmin || promotingPath) return;
    setPromotingPath(m.path);
    try {
      await api.promoteMemoryToGlobal(project.id, m.path);
      const gStats = await api.getGlobalMemoryStats().catch(() => null);
      if (gStats) setGlobalMemStats(gStats);
      onToast?.(`已将「${m.title || m.path}」提升为全局公共记忆`);
    } catch (err) {
      onToast?.(err instanceof Error ? err.message : '提升失败');
    } finally {
      setPromotingPath('');
    }
  };

  const handleCreateMemory = async (e: React.FormEvent) => {
    e.preventDefault();
    const path = newMemPath.trim();
    const body = newMemBody.trim();
    if (!path || !body || savingNewMem) return;
    setSavingNewMem(true);
    try {
      await api.writeMemory(project.id, {
        path: path.endsWith('.md') ? path : `${path}.md`,
        title: newMemTitle.trim() || path,
        appliesWhen: newMemWhen.trim(),
        body,
        pinned: newMemPinned,
      });
      setNewMemPath('');
      setNewMemTitle('');
      setNewMemWhen('');
      setNewMemBody('');
      setNewMemPinned(false);
      setShowNewMemForm(false);
      await refreshContextData(project.id);
      onToast?.(isStudio ? '已新增工作室全局公共记忆' : '已新增项目记忆');
    } catch (err) {
      onToast?.(err instanceof Error ? err.message : '保存记忆失败');
    } finally {
      setSavingNewMem(false);
    }
  };

  // Group threads cleanly: 等待您处理 / 进行中 / 已完成
  const { waitingThreads, runningThreads, doneThreads, attentionCount, openCount } = useMemo(() => {
    const q = query.trim().toLowerCase();
    const visible = threads.filter((t) => {
      if (!showResolved && t.resolution === 'resolved') return false;
      if (!q) return true;
      const p = pulse[t.id];
      return (
        t.title.toLowerCase().includes(q) ||
        (p?.activityTitle || '').toLowerCase().includes(q) ||
        (p?.todo || '').toLowerCase().includes(q) ||
        (p?.report || '').toLowerCase().includes(q)
      );
    });

    const waiting: Thread[] = [];
    const running: Thread[] = [];
    const done: Thread[] = [];

    for (const t of visible) {
      if (
        t.resolution === 'open' &&
        ['waiting_decision', 'waiting_permission', 'blocked'].includes(t.status)
      ) {
        waiting.push(t);
      } else if (t.resolution === 'open' && (t.status === 'running' || t.status === 'queued')) {
        running.push(t);
      } else {
        done.push(t);
      }
    }

    const totalAttention = threads.filter(
      (t) =>
        t.resolution === 'open' &&
        ['waiting_decision', 'waiting_permission', 'blocked', 'running', 'queued'].includes(
          t.status,
        ),
    ).length;
    const totalOpen = threads.filter((t) => t.resolution === 'open').length;

    return {
      waitingThreads: waiting,
      runningThreads: running,
      doneThreads: done,
      attentionCount: totalAttention,
      openCount: totalOpen,
    };
  }, [threads, pulse, query, showResolved]);

  const renderThreadRow = (t: Thread, kind: 'waiting' | 'running' | 'done') => {
    const p = pulse[t.id];
    const preview = threadPreview(t, p);
    const isErr = t.status === 'failed' || t.status === 'blocked';
    const isSelected = activeThreadId === t.id;

    return (
      <button
        key={t.id}
        type="button"
        onMouseEnter={() => onPrefetchThread?.(t.id)}
        onFocus={() => onPrefetchThread?.(t.id)}
        onPointerDown={() => onPrefetchThread?.(t.id)}
        onClick={() => onSelectThread(t.id)}
        className={`w-full flex items-start gap-2.5 px-2.5 py-2.5 rounded-[9px] text-left transition-colors cursor-pointer group ${
          isSelected
            ? 'bg-[#171c23] border border-[#2b3442]'
            : 'border border-transparent hover:bg-[#141920]'
        }`}
      >
        <span className="mt-0.5 shrink-0">
          {kind === 'running' ? (
            <Loader2 className="w-4 h-4 text-[#7aa7f7] animate-spin" />
          ) : kind === 'waiting' ? (
            <AlertCircle className="w-4 h-4 text-[#e2b04a]" />
          ) : isErr ? (
            <XCircle className="w-4 h-4 text-[#ef7a7a]" />
          ) : (
            <CheckCircle2 className="w-4 h-4 text-[#58c08d]" />
          )}
        </span>
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-1.5">
            <span className="text-[13px] font-medium text-[#e6eaf0] group-hover:text-[#7aa7f7] transition-colors truncate flex-1">
              {t.title}
            </span>
            <ThreadTargetBadge
              thread={t}
              nodes={nodes}
              systemStatus={systemStatus}
              project={project}
            />
            <span className="text-[11px] text-[#8b95a6] shrink-0 tabular-nums">
              {formatShortDate(t.updatedAt || t.createdAt)}
            </span>
          </div>
          {preview && (
            <div className="mt-0.5 text-[12px] text-[#8b95a6] line-clamp-2 leading-[1.5]">
              {preview}
            </div>
          )}
        </div>
      </button>
    );
  };

  return (
    <section
      className={`h-full flex flex-col min-w-0 min-h-0 bg-[#0c0f13] ${
        expanded ? 'flex-1' : 'w-full border-l border-[#232a34]'
      }`}
    >
      {/* Unified Claude-Projects-style 54px top tab bar */}
      <header className="h-[54px] shrink-0 flex items-center gap-1 px-3 border-b border-[#232a34] bg-[#0c0f13] select-none">
        <button
          type="button"
          onClick={() => {
            if (activeTab === 'threads' && activeThreadId !== null) {
              onBackToList();
            } else {
              onTabChange('threads');
            }
          }}
          className={`h-[32px] px-2.5 rounded-[7px] text-[12.5px] font-medium inline-flex items-center gap-1.5 transition-colors cursor-pointer ${
            activeTab === 'threads'
              ? 'bg-[#171c23] text-[#e6eaf0] border border-[#232a34]'
              : 'text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#141920] border border-transparent'
          }`}
        >
          <MessageSquare className="w-3.5 h-3.5" />
          <span>讨论串</span>
          {(attentionCount > 0 || openCount > 0) && (
            <span
              className={`min-w-[18px] h-[18px] px-1 rounded-full text-[10.5px] font-semibold inline-flex items-center justify-center ${
                attentionCount > 0
                  ? 'bg-[#7aa7f7] text-[#07101c]'
                  : 'bg-[#232a34] text-[#98a2b3]'
              }`}
            >
              {attentionCount > 0 ? attentionCount : openCount}
            </span>
          )}
        </button>

        <button
          type="button"
          onClick={() => onTabChange('context')}
          className={`h-[32px] px-2.5 rounded-[7px] text-[12.5px] font-medium inline-flex items-center gap-1.5 transition-colors cursor-pointer ${
            activeTab === 'context'
              ? 'bg-[#171c23] text-[#e6eaf0] border border-[#232a34]'
              : 'text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#141920] border border-transparent'
          }`}
        >
          <Layers className="w-3.5 h-3.5" />
          <span>上下文</span>
        </button>

        <div className="ml-auto flex items-center gap-1">
          {(expanded || (activeTab === 'threads' && activeThreadId !== null)) && (
            <button
              type="button"
              onClick={onToggleExpand}
              title={expanded ? '恢复分屏视图' : '展开全屏查看会话'}
              className="h-[28px] px-2 rounded-[6px] text-[11.5px] text-[#98a2b3] hover:text-[#e6eaf0] hover:bg-[#171c23] inline-flex items-center gap-1 transition-colors cursor-pointer"
            >
              {expanded ? (
                <>
                  <Minimize2 className="w-3.5 h-3.5" />
                  <span className="hidden sm:inline">分屏</span>
                </>
              ) : (
                <>
                  <Maximize2 className="w-3.5 h-3.5" />
                  <span className="hidden sm:inline">展开</span>
                </>
              )}
            </button>
          )}
          <button
            type="button"
            onClick={onCollapse}
            title="收起右侧工作面板"
            className="w-[28px] h-[28px] rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23] transition-colors cursor-pointer"
          >
            <PanelRightClose className="w-4 h-4" />
          </button>
        </div>
      </header>

      {/* Body */}
      {activeTab === 'threads' && activeThreadId !== null ? (
        <div className="flex-1 min-h-0 flex flex-col overflow-hidden">{sessionPane}</div>
      ) : activeTab === 'threads' ? (
        /* 讨论串 Overview (Claude Projects style: Search + Artifacts strip + Grouped Thread lists) */
        <div className="flex-1 overflow-y-auto px-3.5 py-3.5 space-y-5 min-h-0">
          {/* Search + Resolved filter */}
          <div className="flex items-center gap-2">
            <div className="relative flex-1 min-w-0">
              <Search className="w-3.5 h-3.5 text-[#8b95a6] absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none" />
              <input
                type="text"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                placeholder="搜索讨论串…"
                className="w-full h-[32px] pl-8 pr-2.5 rounded-[8px] bg-[#12161c] border border-[#232a34] focus:border-[#7aa7f7] focus:outline-none text-[12.5px] text-[#e6eaf0] placeholder:text-[#8b95a6]"
              />
            </div>
            <button
              type="button"
              onClick={() => setShowResolved((v) => !v)}
              className={`h-[32px] px-2.5 rounded-[8px] text-[11.5px] border transition-colors shrink-0 cursor-pointer ${
                showResolved
                  ? 'bg-[#7aa7f7]/15 border-[#7aa7f7]/40 text-[#7aa7f7]'
                  : 'bg-[#12161c] border-[#232a34] text-[#8b95a6] hover:text-[#e6eaf0]'
              }`}
            >
              已解决
            </button>
            {!readOnly && !isStudio && (
              <button
                type="button"
                onClick={() => {
                  if (!showNewSession) {
                    setNewEngine(systemStatus?.cliEngine || 'agy');
                  }
                  setShowNewSession((v) => !v);
                }}
                title="指定节点、引擎与模型直接新建工作会话"
                className={`h-[32px] px-2.5 rounded-[8px] text-[11.5px] font-medium border inline-flex items-center gap-1 transition-colors shrink-0 cursor-pointer ${
                  showNewSession
                    ? 'bg-[#7aa7f7]/18 border-[#7aa7f7]/55 text-[#eef3fa]'
                    : 'bg-[#171c23] border-[#232a34] hover:border-[#7aa7f7]/50 text-[#e6eaf0]'
                }`}
              >
                <Plus className="w-3.5 h-3.5 text-[#7aa7f7]" />
                <span>新建</span>
              </button>
            )}
          </div>

          {/* Quick New Work Session card with Node + Engine + Model selector */}
          {showNewSession && !readOnly && !isStudio && (
            <form
              onSubmit={(e) => void handleCreateSession(e)}
              className="rounded-[11px] border border-[#2f3a48] bg-[#12161c] p-3 space-y-2.5 shadow-lg"
            >
              <div className="flex items-center justify-between gap-2">
                <span className="text-[12px] font-semibold text-[#e6eaf0]">新建工作会话</span>
                <button
                  type="button"
                  onClick={() => setShowNewSession(false)}
                  className="w-5 h-5 rounded flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] cursor-pointer"
                >
                  <X className="w-3.5 h-3.5" />
                </button>
              </div>
              <div className="flex items-center gap-1.5 flex-wrap">
                <NodeTargetPicker
                  nodeId={newTarget.nodeId}
                  engine={newTarget.engine}
                  nodes={nodes}
                  systemStatus={systemStatus}
                  project={project}
                  compact
                  onChange={({ nodeId, engine }) => {
                    setNewNodeId(nodeId);
                    setNewEngine(engine);
                    setNewModel('');
                  }}
                  onManageNodes={isAdmin ? onOpenNodeSettings : undefined}
                />
                <select
                  value={newModel}
                  onChange={(e) => setNewModel(e.target.value)}
                  title="选择模型（留空使用引擎默认）"
                  className="h-[26px] max-w-[175px] px-2 rounded-[7px] bg-[#0c0f13] border border-[#232a34] focus:border-[#7aa7f7]/50 text-[11px] font-mono text-[#cfd6e2] outline-none truncate"
                >
                  <option value="">默认模型</option>
                  {newTargetModels.map((m) => (
                    <option key={m.id} value={m.id}>
                      {m.name}
                    </option>
                  ))}
                </select>
                <div className="ml-auto inline-flex items-center rounded-[6px] bg-[#0c0f13] border border-[#232a34] p-0.5 text-[10.5px]">
                  <button
                    type="button"
                    onClick={() => setNewMode('work')}
                    className={`px-2 py-0.5 rounded-[5px] cursor-pointer ${
                      newMode === 'work' ? 'bg-[#171c23] text-[#e6eaf0]' : 'text-[#8b95a6]'
                    }`}
                  >
                    工作
                  </button>
                  <button
                    type="button"
                    onClick={() => setNewMode('readonly')}
                    className={`px-2 py-0.5 rounded-[5px] cursor-pointer ${
                      newMode === 'readonly' ? 'bg-[#171c23] text-[#e6eaf0]' : 'text-[#8b95a6]'
                    }`}
                  >
                    只读
                  </button>
                </div>
              </div>

              {newTargetOffline && (
                <div className="flex items-center gap-1.5 px-2.5 py-1.5 rounded-[7px] bg-[#ef7a7a]/10 border border-[#ef7a7a]/35 text-[11px] text-[#ef7a7a]">
                  <AlertTriangle className="w-3.5 h-3.5 shrink-0" />
                  <span>节点「{newTarget.nodeName}」当前离线，需先在该电脑运行 agu agent。</span>
                </div>
              )}
              {!newTargetOffline && newTargetUnmapped && (
                <div className="flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-[7px] bg-[#e2b04a]/10 border border-[#e2b04a]/35 text-[11px] text-[#e2b04a]">
                  <span className="inline-flex items-center gap-1.5 min-w-0">
                    <FolderGit2 className="w-3.5 h-3.5 shrink-0" />
                    <span className="truncate">节点「{newTarget.nodeName}」尚未配置本项目本地目录。</span>
                  </span>
                  {isAdmin && onOpenProjectRoots && (
                    <button
                      type="button"
                      onClick={onOpenProjectRoots}
                      className="shrink-0 underline hover:text-[#f7d484] cursor-pointer"
                    >
                      去配置
                    </button>
                  )}
                </div>
              )}

              <input
                value={newTitle}
                onChange={(e) => setNewTitle(e.target.value)}
                placeholder="会话标题（选填，留空自动提取）"
                className="w-full px-2.5 py-1.5 rounded-[7px] bg-[#0c0f13] border border-[#232a34] focus:border-[#7aa7f7]/50 text-[12px] text-[#e6eaf0] placeholder:text-[#7c8799] outline-none"
              />
              <textarea
                required
                rows={3}
                value={newTask}
                onChange={(e) => setNewTask(e.target.value)}
                onKeyDown={(e) => {
                  if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
                    e.preventDefault();
                    void handleCreateSession();
                  }
                }}
                placeholder={`描述要交给 ${newTarget.nodeName} · ${newTarget.engine} 执行的任务…`}
                className="w-full px-2.5 py-2 rounded-[7px] bg-[#0c0f13] border border-[#232a34] focus:border-[#7aa7f7]/50 text-[12.5px] leading-[1.55] text-[#e6eaf0] placeholder:text-[#7c8799] outline-none resize-y"
              />
              <div className="flex items-center justify-between gap-2">
                <span className="text-[10.5px] text-[#8b95a6]">Ctrl+Enter 快速启动</span>
                <div className="flex items-center gap-1.5">
                  <button
                    type="button"
                    onClick={() => setShowNewSession(false)}
                    className="px-2.5 py-1 rounded-[6px] text-[11.5px] text-[#8b95a6] hover:text-[#e6eaf0] cursor-pointer"
                  >
                    取消
                  </button>
                  <button
                    type="submit"
                    disabled={creatingThread || !newTask.trim()}
                    className="px-3 py-1 rounded-[6px] text-[11.5px] font-semibold bg-[#7aa7f7] hover:brightness-105 text-[#07101c] disabled:opacity-45 inline-flex items-center gap-1 cursor-pointer"
                  >
                    {creatingThread && <Loader2 className="w-3 h-3 animate-spin" />}
                    <span>启动会话</span>
                  </button>
                </div>
              </div>
            </form>
          )}

          {/* Studio HQ live portfolio cards across all projects */}
          {isStudio && (studioOverview?.projects?.length || 0) > 0 && (
            <div className="space-y-2">
              <div className="flex items-center justify-between">
                <span className="text-[12px] font-medium text-[#e6eaf0] inline-flex items-center gap-1.5">
                  <FolderKanban className="w-3.5 h-3.5 text-[#58c08d]" />
                  <span>全工作室项目态势</span>
                  <span className="text-[#8b95a6] font-normal">({studioOverview!.projects.length})</span>
                </span>
              </div>
              <div className="grid grid-cols-1 gap-2">
                {studioOverview!.projects.map((sp) => (
                  <button
                    key={sp.id}
                    type="button"
                    onClick={() => onSelectProject?.(sp.id)}
                    className="w-full px-3 py-2.5 rounded-[9px] border border-[#232a34] bg-[#12161c] hover:border-[#7aa7f7]/50 hover:bg-[#171c23] text-left transition-colors cursor-pointer group"
                  >
                    <div className="flex items-center justify-between gap-2">
                      <span className="text-[13px] font-medium text-[#e6eaf0] group-hover:text-[#7aa7f7] truncate">
                        {sp.name}
                      </span>
                      <div className="flex items-center gap-1.5 shrink-0">
                        {sp.waitingCount > 0 && (
                          <span className="text-[10.5px] px-1.5 py-0.5 rounded-full bg-[#e2b04a]/15 text-[#e2b04a] border border-[#e2b04a]/35 tabular-nums">
                            待处理 {sp.waitingCount}
                          </span>
                        )}
                        {sp.runningCount > 0 && (
                          <span className="text-[10.5px] px-1.5 py-0.5 rounded-full bg-[#7aa7f7]/15 text-[#7aa7f7] border border-[#7aa7f7]/35 tabular-nums">
                            运行中 {sp.runningCount}
                          </span>
                        )}
                        {sp.runningCount === 0 && sp.waitingCount === 0 && (
                          <span className="text-[10.5px] text-[#8b95a6]">空闲</span>
                        )}
                      </div>
                    </div>
                    <div className="mt-1 flex items-center justify-between gap-2 text-[11px] text-[#8b95a6]">
                      <span className="truncate font-mono opacity-85">{sp.root}</span>
                      <span className="shrink-0">
                        记忆 {sp.memoryCount} · {sp.inheritGlobalMemory ? '继承全局' : '独立'}
                      </span>
                    </div>
                    {sp.latestTitle && (
                      <div className="mt-1 text-[11.5px] text-[#98a2b3] truncate">
                        最近：{sp.latestTitle}
                      </div>
                    )}
                  </button>
                ))}
              </div>
            </div>
          )}

          {/* 看板 (Board): playable web pages + published docs/artifacts */}
          {(() => {
            const htmlArtifactNames = new Set(
              artifacts.filter((a) => a.kind === 'html').map((a) => a.name.toLowerCase()),
            );
            const dedupWebPages = webPages.filter((wp) => !htmlArtifactNames.has(wp.name.toLowerCase()));
            const webCount = dedupWebPages.length + artifacts.filter((a) => a.kind === 'html').length;
            const docCount = artifacts.filter((a) => a.kind !== 'html').length;
            const totalBoard = dedupWebPages.length + artifacts.length;
            if (totalBoard === 0) return null;

            const showWeb = boardFilter === 'all' || boardFilter === 'web';
            const showDoc = boardFilter === 'all' || boardFilter === 'doc';
            const filteredArtifacts = artifacts.filter((a) => (a.kind === 'html' ? showWeb : showDoc));

            return (
              <div>
                <div className="flex items-center justify-between gap-2 mb-2">
                  <button
                    type="button"
                    onClick={() => setOpenBoard((v) => !v)}
                    className="flex items-center gap-1 text-[12px] font-medium text-[#98a2b3] hover:text-[#e6eaf0] cursor-pointer"
                  >
                    <span>看板</span>
                    <span className="text-[#8b95a6]">· {totalBoard}</span>
                    {openBoard ? (
                      <ChevronDown className="w-3.5 h-3.5 text-[#8b95a6]" />
                    ) : (
                      <ChevronRight className="w-3.5 h-3.5 text-[#8b95a6]" />
                    )}
                  </button>
                  {openBoard && webCount > 0 && docCount > 0 && (
                    <div className="flex items-center gap-0.5 text-[10.5px]">
                      {(
                        [
                          { id: 'all', label: '全部' },
                          { id: 'web', label: `网页 ${webCount}` },
                          { id: 'doc', label: `文档 ${docCount}` },
                        ] as const
                      ).map((tab) => (
                        <button
                          key={tab.id}
                          type="button"
                          onClick={() => setBoardFilter(tab.id)}
                          className={`px-1.5 py-0.5 rounded-[5px] transition-colors cursor-pointer ${
                            boardFilter === tab.id
                              ? 'bg-[#171c23] text-[#e6eaf0] border border-[#2a3340]'
                              : 'text-[#8b95a6] hover:text-[#e6eaf0] border border-transparent'
                          }`}
                        >
                          {tab.label}
                        </button>
                      ))}
                    </div>
                  )}
                </div>
                {openBoard && (
                  <div className="flex gap-2.5 overflow-x-auto pb-1.5">
                    {showWeb &&
                      dedupWebPages.map((wp) => (
                        <button
                          key={`web:${wp.path}`}
                          type="button"
                          onClick={() => (onOpenWebPage ? onOpenWebPage(wp) : onOpenFile(wp.path))}
                          title={wp.path}
                          className="w-[154px] shrink-0 rounded-[10px] border border-[#232a34] bg-[#12161c] hover:border-[#58c08d]/60 hover:bg-[#171c23] p-2 text-left transition-colors cursor-pointer group flex flex-col"
                        >
                          <div className="h-[62px] rounded-[6px] bg-[#0c0f13] border border-[#1d232c] p-2 mb-2 overflow-hidden flex flex-col justify-between">
                            <div className="flex items-center justify-between gap-1">
                              <span className="inline-flex items-center gap-1 text-[9px] uppercase tracking-[0.06em] text-[#58c08d] font-medium">
                                <Globe className="w-3 h-3 shrink-0" />
                                网页
                              </span>
                              <span className="text-[9px] text-[#8b95a6]">可交互</span>
                            </div>
                            <div className="text-[10px] leading-[1.35] text-[#98a2b3] line-clamp-2">
                              {wp.title || wp.name}
                            </div>
                          </div>
                          <div className="text-[12px] font-medium text-[#e6eaf0] group-hover:text-[#58c08d] truncate">
                            {wp.name}
                          </div>
                          <div className="text-[10.5px] text-[#8b95a6] mt-0.5 tabular-nums">
                            {formatShortDate(wp.updatedAt)}
                          </div>
                        </button>
                      ))}
                    {filteredArtifacts.slice(0, 12).map((art) => {
                      const isHtml = art.kind === 'html';
                      return (
                        <button
                          key={art.id}
                          type="button"
                          onClick={() => onOpenArtifact(art)}
                          className={`w-[154px] shrink-0 rounded-[10px] border border-[#232a34] bg-[#12161c] ${
                            isHtml ? 'hover:border-[#58c08d]/60' : 'hover:border-[#7aa7f7]/55'
                          } hover:bg-[#171c23] p-2 text-left transition-colors cursor-pointer group flex flex-col`}
                        >
                          <div className="h-[62px] rounded-[6px] bg-[#0c0f13] border border-[#1d232c] p-2 mb-2 overflow-hidden flex flex-col justify-between">
                            <div className="flex items-center justify-between gap-1">
                              <span
                                className={`inline-flex items-center gap-1 text-[9px] uppercase tracking-[0.06em] font-medium ${
                                  isHtml ? 'text-[#58c08d]' : 'text-[#7aa7f7]'
                                }`}
                              >
                                {isHtml ? (
                                  <Globe className="w-3 h-3 shrink-0" />
                                ) : (
                                  <FileText className="w-3 h-3 shrink-0" />
                                )}
                                {art.kind === 'markdown' ? 'MD' : isHtml ? '网页' : art.kind.toUpperCase()}
                              </span>
                              <span className="text-[9px] text-[#8b95a6]">v{art.currentVersion}</span>
                            </div>
                            <div className="text-[10px] leading-[1.35] text-[#8b95a6] line-clamp-2 whitespace-pre-line">
                              {art.preview || '点击在查看器中打开'}
                            </div>
                          </div>
                          <div
                            className={`text-[12px] font-medium text-[#e6eaf0] truncate ${
                              isHtml ? 'group-hover:text-[#58c08d]' : 'group-hover:text-[#7aa7f7]'
                            }`}
                          >
                            {art.name}
                          </div>
                          <div className="text-[10.5px] text-[#8b95a6] mt-0.5 tabular-nums">
                            {formatShortDate(art.updatedAt || art.createdAt)}
                          </div>
                        </button>
                      );
                    })}
                  </div>
                )}
              </div>
            );
          })()}

          {/* Waiting for user section */}
          {waitingThreads.length > 0 && (
            <div>
              <button
                type="button"
                onClick={() => setOpenWaiting((v) => !v)}
                className="flex items-center gap-1 text-[12px] font-medium text-[#e2b04a] mb-1.5 cursor-pointer"
              >
                <span>等待您处理 · {waitingThreads.length}</span>
                {openWaiting ? (
                  <ChevronDown className="w-3.5 h-3.5" />
                ) : (
                  <ChevronRight className="w-3.5 h-3.5" />
                )}
              </button>
              {openWaiting && (
                <div className="space-y-0.5">
                  {waitingThreads.map((t) => renderThreadRow(t, 'waiting'))}
                </div>
              )}
            </div>
          )}

          {/* Running section */}
          {runningThreads.length > 0 && (
            <div>
              <button
                type="button"
                onClick={() => setOpenRunning((v) => !v)}
                className="flex items-center gap-1 text-[12px] font-medium text-[#7aa7f7] mb-1.5 cursor-pointer"
              >
                <span>进行中 · {runningThreads.length}</span>
                {openRunning ? (
                  <ChevronDown className="w-3.5 h-3.5" />
                ) : (
                  <ChevronRight className="w-3.5 h-3.5" />
                )}
              </button>
              {openRunning && (
                <div className="space-y-0.5">
                  {runningThreads.map((t) => renderThreadRow(t, 'running'))}
                </div>
              )}
            </div>
          )}

          {/* Completed / Idle section */}
          {doneThreads.length > 0 && (
            <div>
              <button
                type="button"
                onClick={() => setOpenDone((v) => !v)}
                className="flex items-center gap-1 text-[12px] font-medium text-[#98a2b3] hover:text-[#e6eaf0] mb-1.5 cursor-pointer"
              >
                <span>已完成 · {doneThreads.length}</span>
                {openDone ? (
                  <ChevronDown className="w-3.5 h-3.5 text-[#8b95a6]" />
                ) : (
                  <ChevronRight className="w-3.5 h-3.5 text-[#8b95a6]" />
                )}
              </button>
              {openDone && (
                <div className="space-y-0.5">
                  {doneThreads.map((t) => renderThreadRow(t, 'done'))}
                </div>
              )}
            </div>
          )}

          {waitingThreads.length === 0 && runningThreads.length === 0 && doneThreads.length === 0 && (
            <div className="py-12 text-center space-y-3">
              <div className="text-[13px] text-[#8b95a6]">
                {query.trim() ? '没有匹配的讨论串' : '当前还没有工作会话'}
              </div>
              {!query.trim() && (
                <p className="text-[12px] text-[#8b95a6]/80 max-w-[260px] mx-auto leading-relaxed">
                  直接在左侧和协调管家对话，它会自动拆出工作会话并把进展汇报给你。
                </p>
              )}
            </div>
          )}
        </div>
      ) : (
        /* 上下文 Tab: Project Instructions + Memories + Docs */
        <div className="flex-1 overflow-y-auto px-4 py-4 space-y-5 min-h-0">
          {/* Project Instructions (auto-saved 800ms, admin-only editable) */}
          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <span className="text-[12px] font-medium text-[#e6eaf0]">
                {isStudio ? '工作室全局指令' : '项目指令'}{' '}
                {!isAdmin && <span className="text-[10.5px] font-normal text-[#8b95a6]">（只读）</span>}
              </span>
              {isAdmin && instStatus && (
                <span className={`text-[11px] ${instDirty ? 'text-[#e2b04a]' : 'text-[#8b95a6]'}`}>
                  {instStatus}
                </span>
              )}
            </div>
            <textarea
              value={instructions}
              readOnly={!isAdmin}
              onChange={(e) => {
                if (isAdmin) setInstructions(e.target.value);
              }}
              rows={isStudio ? 3 : 4}
              placeholder={
                isAdmin
                  ? isStudio
                    ? '填写工作室级跨项目约定或总控指令（停止输入自动保存）…'
                    : '告诉协调管家和所有工作会话需要长期遵守的规范、目录约定或技术偏好（停止输入自动保存）…'
                  : '暂无项目指令'
              }
              className={`w-full rounded-[9px] bg-[#12161c] border px-3 py-2 text-[12.5px] leading-[1.6] text-[#e6eaf0] placeholder:text-[#8b95a6] focus:outline-none resize-y transition-colors ${
                !isAdmin
                  ? 'border-[#232a34] opacity-85 cursor-default'
                  : instDirty
                    ? 'border-[#e2b04a]/60 focus:border-[#e2b04a]'
                    : 'border-[#232a34] focus:border-[#7aa7f7]'
              }`}
            />
          </div>

          {/* Global Shared Memory inheritance toggle for regular projects */}
          {!isStudio && (
            <div className="rounded-[9px] border border-[#232a34] bg-[#12161c] px-3 py-2.5 flex items-center justify-between gap-2.5">
              <div className="min-w-0 flex-1">
                <div className="flex items-center gap-1.5 text-[12px] font-medium text-[#e6eaf0]">
                  <Globe className="w-3.5 h-3.5 text-[#58c08d] shrink-0" />
                  <span>工作室全局公共记忆</span>
                  {globalMemStats && (
                    <span className="text-[11px] font-normal text-[#8b95a6]">
                      · {globalMemStats.totalCount} 条
                    </span>
                  )}
                </div>
                <div className="text-[11px] text-[#8b95a6] mt-0.5 leading-snug">
                  {project.inheritGlobalMemory ?? true
                    ? '已开启：新会话自动注入全局索引，踩坑经验按需查阅（零臃肿）'
                    : '已关闭：本项目独立运行，不继承工作室全局公共记忆'}
                </div>
              </div>
              <div className="flex items-center gap-1.5 shrink-0">
                {isAdmin && onOpenStudioGlobalMemory && (
                  <button
                    type="button"
                    onClick={onOpenStudioGlobalMemory}
                    className="px-2 py-1 rounded-[6px] text-[11px] text-[#98a2b3] hover:text-[#e6eaf0] bg-[#0c0f13] border border-[#232a34] hover:border-[#7aa7f7]/50 cursor-pointer"
                  >
                    管理
                  </button>
                )}
                {isAdmin && (
                  <button
                    type="button"
                    disabled={togglingGlobal}
                    onClick={() => void handleToggleInheritGlobal()}
                    title={project.inheritGlobalMemory ?? true ? '点击关闭全局记忆继承' : '点击开启全局记忆继承'}
                    className={`w-9 h-5 rounded-full transition-colors relative cursor-pointer disabled:opacity-50 ${
                      project.inheritGlobalMemory ?? true ? 'bg-[#58c08d]' : 'bg-[#2a3340]'
                    }`}
                  >
                    <span
                      className={`absolute top-0.5 w-4 h-4 rounded-full bg-white transition-transform ${
                        project.inheritGlobalMemory ?? true ? 'left-[18px]' : 'left-0.5'
                      }`}
                    />
                  </button>
                )}
              </div>
            </div>
          )}

          {/* Project or Global Shared Memories */}
          <div className="space-y-2">
            <div className="flex items-center justify-between gap-2">
              <span className="inline-flex items-center gap-1.5 text-[12px] font-medium text-[#e6eaf0]">
                {isStudio ? (
                  <Globe className="w-3.5 h-3.5 text-[#58c08d]" />
                ) : (
                  <Brain className="w-3.5 h-3.5 text-[#7aa7f7]" />
                )}
                <span>{isStudio ? '全局公共记忆' : '项目记忆'}</span>
                <span className="text-[#8b95a6] font-normal">({memories.length})</span>
              </span>
              <div className="flex items-center gap-1">
                {!readOnly && (isStudio ? isAdmin : true) && (
                  <button
                    type="button"
                    onClick={() => setShowNewMemForm((v) => !v)}
                    className="inline-flex items-center gap-1 px-2 py-1 rounded-[6px] text-[11px] text-[#98a2b3] hover:text-[#e6eaf0] bg-[#12161c] border border-[#232a34] hover:border-[#58c08d]/50 cursor-pointer"
                  >
                    <Plus className="w-3 h-3 text-[#58c08d]" />
                    <span>{isStudio ? '新增全局' : '新增'}</span>
                  </button>
                )}
                {!readOnly && (
                  <button
                    type="button"
                    onClick={() => void handleConsolidate()}
                    disabled={consolidating}
                    className="inline-flex items-center gap-1 px-2 py-1 rounded-[6px] text-[11px] text-[#98a2b3] hover:text-[#e6eaf0] bg-[#12161c] border border-[#232a34] hover:border-[#7aa7f7]/50 cursor-pointer disabled:opacity-50"
                  >
                    {consolidating ? (
                      <Loader2 className="w-3 h-3 animate-spin" />
                    ) : (
                      <Sparkles className="w-3 h-3 text-[#7aa7f7]" />
                    )}
                    <span>整理记忆</span>
                  </button>
                )}
              </div>
            </div>

            {showNewMemForm && (
              <form
                onSubmit={(e) => void handleCreateMemory(e)}
                className="rounded-[9px] border border-[#2f3a48] bg-[#12161c] p-3 space-y-2"
              >
                <div className="grid grid-cols-1 sm:grid-cols-2 gap-2">
                  <input
                    value={newMemPath}
                    onChange={(e) => setNewMemPath(e.target.value)}
                    placeholder={isStudio ? '路径，如 platforms/taptap.md' : '路径，如 modules/notes.md'}
                    className="rounded-[7px] bg-[#0c0f13] border border-[#232a34] px-2.5 py-1.5 text-[12px] font-mono text-[#e6eaf0] placeholder:text-[#8b95a6] focus:outline-none focus:border-[#7aa7f7]"
                    required
                  />
                  <input
                    value={newMemTitle}
                    onChange={(e) => setNewMemTitle(e.target.value)}
                    placeholder="标题，如 TapTap 上架踩坑手册"
                    className="rounded-[7px] bg-[#0c0f13] border border-[#232a34] px-2.5 py-1.5 text-[12px] text-[#e6eaf0] placeholder:text-[#8b95a6] focus:outline-none focus:border-[#7aa7f7]"
                    required
                  />
                </div>
                <input
                  value={newMemWhen}
                  onChange={(e) => setNewMemWhen(e.target.value)}
                  placeholder="适用场景/索引一句话摘要（决定 Agent 何时按需翻阅）"
                  className="w-full rounded-[7px] bg-[#0c0f13] border border-[#232a34] px-2.5 py-1.5 text-[12px] text-[#e6eaf0] placeholder:text-[#8b95a6] focus:outline-none focus:border-[#7aa7f7]"
                />
                <textarea
                  value={newMemBody}
                  onChange={(e) => setNewMemBody(e.target.value)}
                  rows={4}
                  placeholder="记忆正文（支持 Markdown）…"
                  className="w-full rounded-[7px] bg-[#0c0f13] border border-[#232a34] px-2.5 py-1.5 text-[12px] leading-[1.5] text-[#e6eaf0] placeholder:text-[#8b95a6] focus:outline-none focus:border-[#7aa7f7] resize-y"
                  required
                />
                <div className="flex items-center justify-between gap-2 pt-0.5">
                  <label className="inline-flex items-center gap-1.5 text-[11.5px] text-[#cfd6e2] cursor-pointer">
                    <input
                      type="checkbox"
                      checked={newMemPinned}
                      onChange={(e) => setNewMemPinned(e.target.checked)}
                      className="rounded"
                    />
                    <span>{isStudio ? '设为全局常驻红线（所有项目必读）' : '设为常驻（全会话必读）'}</span>
                  </label>
                  <div className="flex items-center gap-1.5">
                    <button
                      type="button"
                      onClick={() => setShowNewMemForm(false)}
                      className="px-2.5 py-1 rounded-[6px] text-[11.5px] text-[#8b95a6] hover:text-[#e6eaf0] cursor-pointer"
                    >
                      取消
                    </button>
                    <button
                      type="submit"
                      disabled={savingNewMem}
                      className="px-2.5 py-1 rounded-[6px] text-[11.5px] font-medium bg-[#7aa7f7] text-[#07101c] hover:brightness-105 disabled:opacity-50 cursor-pointer"
                    >
                      {savingNewMem ? '保存中…' : '保存'}
                    </button>
                  </div>
                </div>
              </form>
            )}

            {contextLoading ? (
              <div className="py-4 text-[12px] text-[#8b95a6] flex items-center gap-1.5">
                <Loader2 className="w-3.5 h-3.5 animate-spin" /> 加载中…
              </div>
            ) : memories.length === 0 ? (
              <div className="text-[12px] text-[#8b95a6] px-3 py-2.5 rounded-[8px] border border-[#232a34] bg-[#12161c]">
                {isStudio
                  ? '暂无全局公共记忆。可在上方新增，或在各游戏项目的记忆条目上点地球图标一键提升。'
                  : '还没有沉淀记忆。和管家交代长期偏好，或在会话形成架构约定后会自动沉淀。'}
              </div>
            ) : (
              (() => {
                const pinnedMems = memories.filter((m) => m.pinned);
                const topicMems = memories.filter((m) => !m.pinned);
                const budgetBytes = memStats?.budgetBytes || 16 * 1024;
                const usedBytes = memStats?.bytes || 0;
                const pct = Math.min(100, Math.round((usedBytes / budgetBytes) * 100));
                const kbUsed = (usedBytes / 1024).toFixed(1);
                const kbBudget = Math.round(budgetBytes / 1024);
                const barColor =
                  pct >= 90 || (memStats?.omittedCount || 0) > 0
                    ? 'bg-[#ef7a7a]'
                    : pct >= 70 || memStats?.needsCurator
                      ? 'bg-[#e2b04a]'
                      : 'bg-[#58c08d]';

                const renderMemRow = (m: Memory) => (
                  <div
                    key={m.id}
                    className="group flex items-start gap-1.5 px-3 py-2 rounded-[8px] border border-[#232a34] bg-[#12161c] hover:border-[#7aa7f7]/45 transition-colors"
                  >
                    <button
                      type="button"
                      onClick={() => onOpenMemory(m.path)}
                      className="flex-1 min-w-0 text-left cursor-pointer"
                    >
                      <div className="flex items-center gap-1.5">
                        <span className="text-[12.5px] font-medium text-[#e6eaf0] group-hover:text-[#7aa7f7] truncate">
                          {m.title || m.path}
                        </span>
                      </div>
                      <div className="text-[10.5px] font-mono text-[#8b95a6]/85 truncate mt-0.5">
                        {isStudio ? `global:${m.path}` : m.path}
                      </div>
                      {(m.summary || m.appliesWhen) && (
                        <div className="mt-0.5 text-[11.5px] text-[#8b95a6] line-clamp-2">
                          {plainSummary(m.summary || m.appliesWhen)}
                        </div>
                      )}
                    </button>
                    {!readOnly && (
                      <div className="flex items-center gap-0.5 shrink-0 opacity-75 sm:opacity-0 sm:group-hover:opacity-100 transition-opacity pt-0.5">
                        {!isStudio && isAdmin && (
                          <button
                            type="button"
                            disabled={promotingPath === m.path}
                            title="提升为工作室全局公共记忆（供其他项目共享）"
                            onClick={() => void handlePromoteToGlobal(m)}
                            className="w-6 h-6 rounded-[5px] flex items-center justify-center text-[#8b95a6] hover:text-[#58c08d] hover:bg-[#1e2630] cursor-pointer disabled:opacity-50"
                          >
                            {promotingPath === m.path ? (
                              <Loader2 className="w-3 h-3 animate-spin" />
                            ) : (
                              <Globe className="w-3 h-3" />
                            )}
                          </button>
                        )}
                        <button
                          type="button"
                          title="编辑该记忆"
                          onClick={() => onOpenMemory(m.path, true)}
                          className="w-6 h-6 rounded-[5px] flex items-center justify-center text-[#8b95a6] hover:text-[#7aa7f7] hover:bg-[#1e2630] cursor-pointer"
                        >
                          <Pencil className="w-3 h-3" />
                        </button>
                        <button
                          type="button"
                          title={m.pinned ? '取消常驻（改为按需加载）' : '设为全会话常驻（必读）'}
                          onClick={() => void handleTogglePinMemory(m)}
                          className={`w-6 h-6 rounded-[5px] flex items-center justify-center hover:bg-[#1e2630] cursor-pointer ${
                            m.pinned ? 'text-[#e2b04a]' : 'text-[#8b95a6] hover:text-[#e6eaf0]'
                          }`}
                        >
                          {m.pinned ? <PinOff className="w-3 h-3" /> : <Pin className="w-3 h-3" />}
                        </button>
                        <button
                          type="button"
                          title="删除该记忆"
                          onClick={() => void handleDeleteMemory(m)}
                          className="w-6 h-6 rounded-[5px] flex items-center justify-center text-[#8b95a6] hover:text-[#ef7a7a] hover:bg-[#ef7a7a]/10 cursor-pointer"
                        >
                          <Trash2 className="w-3 h-3" />
                        </button>
                      </div>
                    )}
                  </div>
                );

                return (
                  <div className="space-y-2.5">
                    {/* MEMORY.md dynamic index card + budget meter */}
                    <button
                      type="button"
                      onClick={() => onOpenMemoryIndex(memories, memStats?.indexPreview)}
                      className="w-full px-3 py-2.5 rounded-[9px] border border-[#232a34] bg-[#12161c] hover:border-[#7aa7f7]/50 text-left transition-colors cursor-pointer space-y-1.5"
                    >
                      <div className="flex items-center justify-between gap-2">
                        <span
                          className={`text-[12px] font-mono font-medium ${
                            isStudio ? 'text-[#58c08d]' : 'text-[#7aa7f7]'
                          }`}
                        >
                          {isStudio ? 'GLOBAL_MEMORY.md' : 'MEMORY.md'}
                        </span>
                        <span className="text-[11px] font-mono text-[#8b95a6] tabular-nums">
                          {kbUsed} KB / {kbBudget} KB
                        </span>
                      </div>
                      <div className="h-1.5 w-full rounded-full bg-[#0c0f13] overflow-hidden border border-[#1d232c]">
                        <div
                          className={`h-full rounded-full transition-all ${barColor}`}
                          style={{ width: `${Math.max(4, pct)}%` }}
                        />
                      </div>
                      <div className="flex items-center justify-between text-[10.5px] text-[#8b95a6]">
                        <span>
                          常驻 {pinnedMems.length} · 主题 {topicMems.length}
                        </span>
                        {isStudio ? (
                          <span>仅人工/显式指令写入，自动归档不污染</span>
                        ) : memStats?.needsCurator ? (
                          <span className="text-[#e2b04a]">接近预算，将自动整理</span>
                        ) : (
                          <span>所有会话自动注入索引</span>
                        )}
                      </div>
                    </button>

                    {pinnedMems.length > 0 && (
                      <div className="space-y-1.5">
                        <div className="text-[10.5px] text-[#e2b04a]/90 flex items-center gap-1 px-0.5">
                          <Pin className="w-3 h-3" />
                          <span>全会话常驻（必读 · {pinnedMems.length}）</span>
                        </div>
                        {pinnedMems.map(renderMemRow)}
                      </div>
                    )}

                    {topicMems.length > 0 && (
                      <div className="space-y-1.5">
                        <div className="text-[10.5px] text-[#8b95a6] px-0.5">
                          主题记忆文件（按需加载 · {topicMems.length}）
                        </div>
                        {topicMems.map(renderMemRow)}
                      </div>
                    )}

                    {memChanges.length > 0 && (
                      <div className="pt-1">
                        <button
                          type="button"
                          onClick={() => setShowChanges((v) => !v)}
                          className="inline-flex items-center gap-1 text-[11px] text-[#8b95a6] hover:text-[#e6eaf0] cursor-pointer"
                        >
                          <RefreshCw className="w-3 h-3" />
                          <span>最近整理记录（{memChanges.length}）</span>
                          <ChevronRight className={`w-3 h-3 transition-transform ${showChanges ? 'rotate-90' : ''}`} />
                        </button>
                        {showChanges && (
                          <div className="mt-1.5 space-y-1">
                            {memChanges.slice(0, 4).map((c) => (
                              <div
                                key={c.id}
                                className="px-2.5 py-1.5 rounded-[7px] bg-[#12161c] border border-[#232a34] text-[11px] text-[#98a2b3]"
                              >
                                <div>{c.summary}</div>
                                <div className="text-[10px] text-[#8b95a6] mt-0.5 tabular-nums">
                                  {formatShortDate(c.createdAt)}
                                </div>
                              </div>
                            ))}
                          </div>
                        )}
                      </div>
                    )}
                  </div>
                );
              })()
            )}
          </div>

          {/* Project Docs */}
          <div className="space-y-2">
            <div className="flex items-center gap-1.5 text-[12px] font-medium text-[#e6eaf0]">
              <BookOpen className="w-3.5 h-3.5 text-[#7aa7f7]" />
              <span>项目文档</span>
              <span className="text-[#8b95a6] font-normal">({docs.length})</span>
            </div>
            {docs.length === 0 ? (
              <div className="text-[12px] text-[#8b95a6] px-3 py-2.5 rounded-[8px] border border-[#232a34] bg-[#12161c]">
                项目目录下暂无索引文档。
              </div>
            ) : (
              <div className="space-y-1">
                {docs.map((d) => (
                  <button
                    key={d.path}
                    type="button"
                    onClick={() => onOpenFile(d.path)}
                    className="w-full flex items-center gap-2 px-3 py-2 rounded-[8px] border border-[#232a34] bg-[#12161c] hover:border-[#7aa7f7]/45 text-left transition-colors cursor-pointer"
                  >
                    <FileText className="w-3.5 h-3.5 text-[#7aa7f7] shrink-0" />
                    <div className="min-w-0 flex-1">
                      <div className="text-[12.5px] text-[#e6eaf0] truncate">{d.title || d.path}</div>
                      <div className="text-[11px] font-mono text-[#8b95a6] truncate">{d.path}</div>
                    </div>
                  </button>
                ))}
              </div>
            )}
          </div>
        </div>
      )}
    </section>
  );
}
