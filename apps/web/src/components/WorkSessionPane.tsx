import { useEffect, useLayoutEffect, useRef, useState } from 'react';
import {
  AlertTriangle,
  ArrowDown,
  Check,
  ChevronLeft,
  ChevronRight,
  Clock,
  FileText,
  FolderGit2,
  GitBranch,
  Globe,
  Loader2,
  Maximize2,
  Minimize2,
  Play,
  RefreshCw,
  RotateCcw,
  ShieldCheck,
  Square,
  WifiOff,
  X,
} from 'lucide-react';
import type {
  Artifact,
  Attachment,
  DecisionOption,
  DiffFile,
  ModelOption,
  NodeInfo,
  Project,
  ProjectWebPage,
  RunHealth,
  SystemStatus,
  ThreadDetail,
  ThreadDiff,
} from '../types';
import { parseJSONSafe } from '../api';
import { getEffectiveThreadTarget, isProjectRootMapped } from '../nodes';
import { ActivityTimeline, formatActivityTitle } from './ActivityTimeline';
import { DecisionCard, PermissionCard, fmtTokens, statusMeta } from './ActionCards';
import { AttachmentList } from './AttachmentList';
import { Composer } from './Composer';
import { CopyButton } from './CopyButton';
import { Markdown } from './Markdown';
import { ModelPicker } from './ModelPicker';
import { NodeTargetPicker } from './NodeTargetPicker';

interface WorkSessionPaneProps {
  projectId: string;
  project?: Project | null;
  threadId: string;
  threadDetail: ThreadDetail | null;
  loadError?: string;
  threadDiff: ThreadDiff | null;
  diffLoading: boolean;
  previewPort: string;
  resolvePreviewUrl?: (relPath: string) => string;
  readOnly?: boolean;
  isAdmin?: boolean;
  nodes?: NodeInfo[];
  systemStatus?: SystemStatus;
  showActivityTrace?: boolean;
  loadingActivities?: boolean;
  onLoadMoreActivities?: () => Promise<void>;
  liveText?: string;
  liveThought?: string;
  liveFocus?: string;
  liveRunHealth?: RunHealth;
  engineLabel: string;
  enableSlashCommands?: boolean;
  expanded: boolean;
  embedded?: boolean;
  inViewer?: boolean;
  onToggleExpand: () => void;
  onClose: () => void;
  onReload: () => void;
  onOpenThread: (threadId: string) => void;
  onSwitchMode: (mode: 'work' | 'readonly') => Promise<void>;
  onSwitchTarget?: (target: { nodeId: string; engine: string }) => Promise<void>;
  onOpenNodeSettings?: () => void;
  onOpenProjectRoots?: () => void;
  models?: ModelOption[];
  defaultModel?: string;
  onSwitchModel?: (modelId: string) => Promise<void>;
  onSend: (content: string, attachmentIds: string[], interrupt?: boolean) => Promise<void>;
  onInterruptQueued: () => Promise<void>;
  onCancel: () => Promise<void>;
  onRetry: () => Promise<void>;
  onResolve: () => Promise<void>;
  onReopen: () => Promise<void>;
  onVerify: () => void;
  onRefreshDiff: () => void;
  onChooseDecision: (decisionId: string, optionId: string) => Promise<void>;
  onDecidePermission: (permissionId: string, optionId: string) => Promise<void>;
  onOpenFile: (path: string) => void;
  onOpenUrl: (url: string, title?: string, sameOrigin?: boolean) => void;
  onOpenArtifact: (artifact: Artifact) => void;
  onOpenArtifactById?: (artifactId: string) => void;
  webPages?: ProjectWebPage[];
  onOpenWebPage?: (page: ProjectWebPage) => void;
  onOpenDiffFile: (file: DiffFile) => void;
  onOpenImage: (url: string, name: string) => void;
  loadingOlder?: boolean;
  onLoadOlder?: (beforeApply?: () => void) => Promise<void>;
}

function formatDurationMs(ms?: number): string {
  if (!ms || ms < 0 || Number.isNaN(ms)) return '';
  const s = Math.max(1, Math.round(ms / 1000));
  if (s < 60) return `${s} 秒`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m} 分 ${String(s % 60).padStart(2, '0')} 秒`;
  const h = Math.floor(m / 60);
  return `${h} 小时 ${String(m % 60).padStart(2, '0')} 分`;
}

function formatElapsed(since?: string): string {
  if (!since) return '';
  const ms = Date.now() - new Date(since).getTime();
  if (ms < 0 || Number.isNaN(ms)) return '';
  const s = Math.floor(ms / 1000);
  if (s < 60) return `${s} 秒`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m} 分 ${String(s % 60).padStart(2, '0')} 秒`;
  const h = Math.floor(m / 60);
  return `${h} 小时 ${String(m % 60).padStart(2, '0')} 分`;
}

export function WorkSessionPane({
  projectId,
  project,
  threadId,
  threadDetail,
  loadError,
  threadDiff,
  diffLoading,
  previewPort,
  resolvePreviewUrl,
  readOnly = false,
  isAdmin = false,
  nodes = [],
  systemStatus,
  showActivityTrace = false,
  loadingActivities = false,
  onLoadMoreActivities,
  liveText,
  liveThought,
  liveFocus,
  liveRunHealth,
  engineLabel,
  enableSlashCommands = false,
  expanded,
  embedded = false,
  inViewer = false,
  onToggleExpand,
  onClose,
  onReload,
  onOpenThread,
  onSwitchMode,
  onSwitchTarget,
  onOpenNodeSettings,
  onOpenProjectRoots,
  models = [],
  defaultModel = '',
  onSwitchModel,
  onSend,
  onInterruptQueued,
  onCancel,
  onRetry,
  onResolve,
  onReopen,
  onVerify,
  onRefreshDiff,
  onChooseDecision,
  onDecidePermission,
  onOpenFile,
  onOpenUrl,
  onOpenArtifact,
  onOpenArtifactById,
  webPages = [],
  onOpenWebPage,
  onOpenDiffFile,
  onOpenImage,
  loadingOlder = false,
  onLoadOlder,
}: WorkSessionPaneProps) {
  const bodyRef = useRef<HTMLDivElement>(null);
  const needsBottomScrollRef = useRef(true);
  const restoreScrollRef = useRef<{ prevHeight: number; prevTop: number; prevFirstId: string } | null>(null);
  const [elapsed, setElapsed] = useState('');
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [showDiffDrawer, setShowDiffDrawer] = useState(false);
  const [showInlineDiff, setShowInlineDiff] = useState(false);
  const [showDecisionHistory, setShowDecisionHistory] = useState(false);
  const [showAllTodos, setShowAllTodos] = useState(false);
  const [showScrollDown, setShowScrollDown] = useState(false);
  const [showDocsPopover, setShowDocsPopover] = useState(false);
  const [openCoordMsgs, setOpenCoordMsgs] = useState<Record<string, boolean>>({});

  const activeThread = threadDetail?.thread;
  const isRunning = activeThread?.status === 'running';

  // v1 ticking elapsed timer while running (uses real runningSince when provided by server)
  useEffect(() => {
    if (!isRunning || !activeThread) {
      setElapsed('');
      return;
    }
    const since = threadDetail?.runningSince || activeThread.updatedAt || activeThread.createdAt;
    const tick = () => {
      setNowMs(Date.now());
      setElapsed(formatElapsed(since));
    };
    tick();
    const timer = window.setInterval(tick, 1000);
    return () => window.clearInterval(timer);
  }, [isRunning, threadDetail?.runningSince, activeThread?.updatedAt, activeThread?.createdAt]);

  // Completed turn duration (prefers exact server-computed turns duration; falls back to message timestamps)
  const fallbackTurnMs = (() => {
    const msgs = threadDetail?.messages;
    if (!msgs || msgs.length === 0) return 0;
    let lastAsstIdx = -1;
    for (let i = msgs.length - 1; i >= 0; i--) {
      if (msgs[i].role === 'assistant') {
        lastAsstIdx = i;
        break;
      }
    }
    if (lastAsstIdx < 0) return 0;
    const endMs = new Date(msgs[lastAsstIdx].at).getTime();
    for (let i = lastAsstIdx - 1; i >= 0; i--) {
      if (msgs[i].role === 'user') {
        const startMs = new Date(msgs[i].at).getTime();
        if (!Number.isNaN(startMs) && !Number.isNaN(endMs) && endMs > startMs) {
          return endMs - startMs;
        }
        break;
      }
    }
    return 0;
  })();
  const finishedTurnMs =
    threadDetail?.lastTurnMs && threadDetail.lastTurnMs > 0 ? threadDetail.lastTurnMs : fallbackTurnMs;
  const durationLabel = isRunning ? elapsed : formatDurationMs(finishedTurnMs);
  const durationTitle = (() => {
    if (isRunning) return durationLabel ? `本轮已运行 ${durationLabel}` : undefined;
    if (!durationLabel) return undefined;
    const parts = [`本轮用时 ${durationLabel}`];
    if (threadDetail?.totalRunMs && threadDetail.totalRunMs > finishedTurnMs && (threadDetail.turnCount || 0) > 1) {
      parts.push(`累计执行 ${formatDurationMs(threadDetail.totalRunMs)}（共 ${threadDetail.turnCount} 轮）`);
    }
    return parts.join(' · ');
  })();

  useEffect(() => {
    needsBottomScrollRef.current = true;
    restoreScrollRef.current = null;
    setShowDiffDrawer(false);
    setShowInlineDiff(false);
    setShowDecisionHistory(false);
    setShowAllTodos(false);
    setShowScrollDown(false);
    setShowDocsPopover(false);
    setOpenCoordMsgs({});
  }, [threadId]);

  const loadedForThread = threadDetail?.thread.id === threadId;
  const msgCount = threadDetail?.messages.length || 0;
  const firstMsgId = threadDetail?.messages[0]?.id || '';
  const actCount = threadDetail?.activities.length || 0;
  const artSig = (threadDetail?.artifacts || [])
    .map((a) => `${a.id}:${a.currentVersion}:${a.updatedAt}`)
    .join('|');
  const liveLen = (liveText || '').length;

  useLayoutEffect(() => {
    const el = bodyRef.current;
    if (!el || !loadedForThread) return;
    if (restoreScrollRef.current) {
      if (firstMsgId && firstMsgId !== restoreScrollRef.current.prevFirstId) {
        const { prevHeight, prevTop } = restoreScrollRef.current;
        restoreScrollRef.current = null;
        el.scrollTop = prevTop + (el.scrollHeight - prevHeight);
      }
      return;
    }
    if (needsBottomScrollRef.current) {
      needsBottomScrollRef.current = false;
      el.scrollTop = el.scrollHeight;
      requestAnimationFrame(() => {
        if (bodyRef.current) {
          bodyRef.current.scrollTop = bodyRef.current.scrollHeight;
        }
      });
      return;
    }
    const nearBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 200;
    if (nearBottom) {
      el.scrollTop = el.scrollHeight;
    }
  }, [threadId, loadedForThread, msgCount, firstMsgId, actCount, artSig, liveLen]);

  const triggerLoadOlder = () => {
    if (!onLoadOlder || loadingOlder || !threadDetail?.hasMoreMessages) return;
    const prevFirstId = threadDetail.messages[0]?.id || '';
    void onLoadOlder(() => {
      const el = bodyRef.current;
      if (el) {
        restoreScrollRef.current = {
          prevHeight: el.scrollHeight,
          prevTop: el.scrollTop,
          prevFirstId,
        };
      }
    });
  };

  const pendingDecisions = (threadDetail?.decisions || []).filter((d) => d.status === 'pending');
  const pendingPermissions = (threadDetail?.permissions || []).filter((p) => p.status === 'pending');
  const diffFiles = threadDiff?.files || [];
  const previewUrl = threadDiff?.previewPath
    ? resolvePreviewUrl
      ? resolvePreviewUrl(threadDiff.previewPath)
      : previewPort
        ? `${window.location.protocol}//${window.location.hostname}:${previewPort}${threadDiff.previewPath}`
        : threadDiff.previewPath
    : null;

  const runningAct = [...(threadDetail?.activities || [])]
    .reverse()
    .find((a) => a.status === 'running');
  const activeTodo = (threadDetail?.todos || []).find((x) => x.status === 'active') ||
    (threadDetail?.todos || []).find((x) => x.status !== 'done');

  const serverHealth = threadDetail?.runHealth || undefined;
  const effectiveHealth: RunHealth | undefined = liveRunHealth
    ? {
        runningTool: liveRunHealth.runningTool,
        runningToolSince: liveRunHealth.runningToolSince,
        lastActivityAt:
          serverHealth?.lastActivityAt &&
          (!liveRunHealth.lastActivityAt ||
            new Date(serverHealth.lastActivityAt).getTime() > new Date(liveRunHealth.lastActivityAt).getTime())
            ? serverHealth.lastActivityAt
            : liveRunHealth.lastActivityAt,
      }
    : serverHealth;

  const runningToolTitle = (effectiveHealth?.runningTool || '').trim();
  const runningToolSinceMs = effectiveHealth?.runningToolSince
    ? new Date(effectiveHealth.runningToolSince).getTime()
    : NaN;
  const toolAgeSec =
    isRunning && runningToolTitle && !Number.isNaN(runningToolSinceMs)
      ? Math.max(0, Math.floor((nowMs - runningToolSinceMs) / 1000))
      : 0;

  const lastActRef =
    effectiveHealth?.lastActivityAt || threadDetail?.runningSince || activeThread?.updatedAt;
  const lastActMs = lastActRef ? new Date(lastActRef).getTime() : NaN;
  const quietSec =
    isRunning && !Number.isNaN(lastActMs)
      ? Math.max(0, Math.floor((nowMs - lastActMs) / 1000))
      : 0;

  const isCommandStuck = Boolean(runningToolTitle && toolAgeSec >= 120);
  const isSilentStuck = !isCommandStuck && quietSec >= 180;
  const showStuckAlert =
    isRunning &&
    pendingDecisions.length === 0 &&
    pendingPermissions.length === 0 &&
    (isCommandStuck || isSilentStuck);

  const runningStepText = liveFocus
    ? liveFocus
    : runningToolTitle && toolAgeSec >= 12
      ? `执行命令：${runningToolTitle}`
      : runningAct
        ? formatActivityTitle(runningAct, parseJSONSafe<string[]>(runningAct.locations, []))
        : activeTodo
          ? activeTodo.text
          : '正在思考与分析…';

  const st = activeThread ? statusMeta(activeThread.status, activeThread.resolution) : null;
  const resolvedTarget = getEffectiveThreadTarget(activeThread, nodes, systemStatus);
  const targetOffline = resolvedTarget.isRemote && !resolvedTarget.online;
  const targetUnmapped =
    resolvedTarget.isRemote &&
    project &&
    project.kind !== 'studio' &&
    project.id !== 'prj_studio_hq' &&
    !isProjectRootMapped(project, resolvedTarget.nodeId, nodes);

  return (
    <section
      className={`h-full flex flex-col min-w-0 min-h-0 bg-[#0c0f13] ${
        embedded ? 'flex-1 w-full' : expanded ? 'flex-1' : 'w-full border-l border-[#232a34]'
      }`}
    >
      {/* Session Header: compact `< 会话标题` sub-header when embedded inside RightWorkbenchPanel */}
      <header
        className={`${
          embedded ? 'h-[44px] px-3' : 'h-[54px] pl-[18px] pr-4'
        } shrink-0 flex items-center gap-2 border-b border-[#232a34] bg-[#0c0f13]`}
      >
        {embedded && !inViewer ? (
          <button
            type="button"
            onClick={onClose}
            title="返回讨论串列表"
            className="inline-flex items-center gap-1 min-w-0 max-w-[54%] text-left text-[13px] font-semibold text-[#e6eaf0] hover:text-[#7aa7f7] transition-colors cursor-pointer group"
          >
            <ChevronLeft className="w-4 h-4 text-[#8b95a6] group-hover:text-[#7aa7f7] shrink-0" />
            <span className="truncate">{activeThread?.title || '加载中…'}</span>
          </button>
        ) : inViewer ? (
          <span className="text-[12.5px] font-semibold text-[#e6eaf0] truncate max-w-[54%]">
            {activeThread?.title || '加载中…'}
          </span>
        ) : (
          <>
            <span className="hidden sm:inline text-[11.5px] text-[#8b95a6] whitespace-nowrap">
              讨论串 <span className="mx-1">›</span>
            </span>
            <span className="text-[13px] font-semibold text-[#e6eaf0] truncate max-w-[38%] sm:max-w-[44%]">
              {activeThread?.title || '加载中…'}
            </span>
          </>
        )}

        {st && (
          <span className={`text-[10.5px] px-2 py-0.5 rounded-full border font-medium whitespace-nowrap shrink-0 ${st.badge}`}>
            {st.label}
          </span>
        )}
        {activeThread?.mode === 'readonly' && !readOnly && (
          <button
            type="button"
            onClick={() => void onSwitchMode('work')}
            title="当前为只读模式，点击切换为可写模式以直接编码执行"
            className="inline-flex items-center text-[10.5px] px-2 py-0.5 rounded-full border border-[#e2b04a]/40 bg-[#e2b04a]/10 text-[#e2b04a] hover:bg-[#e2b04a]/20 whitespace-nowrap shrink-0 cursor-pointer"
          >
            只读 · 切为可写
          </button>
        )}
        {activeThread?.mode === 'readonly' && readOnly && (
          <span className="inline-flex items-center text-[10.5px] px-2 py-0.5 rounded-full border border-[#232a34] text-[#98a2b3] whitespace-nowrap shrink-0">
            只读调研
          </span>
        )}
        {activeThread?.mode === 'verify' && (
          <span className="hidden md:inline-flex items-center text-[10.5px] px-2 py-0.5 rounded-full border border-[#232a34] text-[#98a2b3] whitespace-nowrap shrink-0">
            验收
          </span>
        )}
        {activeThread?.parentId && (
          <button
            type="button"
            onClick={() => activeThread.parentId && onOpenThread(activeThread.parentId)}
            title="打开父会话"
            className="hidden sm:inline-flex items-center text-[10.5px] px-2 py-0.5 rounded-full border border-[#232a34] text-[#98a2b3] hover:text-[#e6eaf0] hover:border-[#7aa7f7]/50 whitespace-nowrap shrink-0 cursor-pointer"
          >
            父会话
          </button>
        )}
        {threadDetail && threadDetail.decisions.length > 0 && (
          <button
            type="button"
            onClick={() => setShowDecisionHistory(true)}
            title="查看本会话的全部决定记录"
            className="hidden sm:inline-flex items-center text-[10.5px] px-2 py-0.5 rounded-full border border-[#232a34] text-[#98a2b3] hover:text-[#e6eaf0] hover:border-[#7aa7f7]/50 whitespace-nowrap shrink-0 cursor-pointer"
          >
            决定 {threadDetail.decisions.length}
          </button>
        )}
        {durationLabel ? (
          <span
            title={durationTitle}
            className={`hidden sm:inline-flex items-center gap-1 text-[10.5px] tabular-nums whitespace-nowrap shrink-0 ${
              isRunning ? 'text-[#7aa7f7]' : 'text-[#8b95a6]'
            }`}
          >
            <Clock className="w-3 h-3 shrink-0" />
            <span>{isRunning ? durationLabel : `用时 ${durationLabel}`}</span>
          </span>
        ) : null}
        {threadDetail?.usage ? (
          <span className="hidden xl:inline text-[10.5px] text-[#8b95a6] whitespace-nowrap shrink-0">
            {fmtTokens(threadDetail.usage)}
          </span>
        ) : null}

        {/* Right icon actions (.th-actions) */}
        <div className="ml-auto flex items-center gap-1 shrink-0">
          {diffFiles.length > 0 && (
            <button
              type="button"
              onClick={() => {
                setShowDiffDrawer((v) => !v);
                onRefreshDiff();
              }}
              title="查看代码变更 Diff"
              className={`h-[26px] px-2 rounded-[6px] text-[11px] inline-flex items-center gap-1 border transition-colors cursor-pointer ${
                showDiffDrawer
                  ? 'bg-[#7aa7f7]/15 border-[#7aa7f7]/40 text-[#7aa7f7]'
                  : 'bg-[#171c23] border-[#232a34] text-[#98a2b3] hover:text-[#e6eaf0]'
              }`}
            >
              <GitBranch className="w-3 h-3" />
              <span>{diffFiles.length}</span>
            </button>
          )}

          {previewUrl && (
            <button
              type="button"
              onClick={() => onOpenUrl(previewUrl, `${activeThread?.title || '改动'} · 预览`, true)}
              title="在查看器中预览网页"
              className="w-[26px] h-[26px] rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23] cursor-pointer"
            >
              <Play className="w-3.5 h-3.5" />
            </button>
          )}

          {!readOnly &&
            activeThread &&
            (activeThread.status === 'completed' || activeThread.status === 'waiting_merge') &&
            activeThread.mode === 'work' && (
              <button
                type="button"
                onClick={onVerify}
                title="启动独立只读验收"
                className="w-[26px] h-[26px] rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#7aa7f7] hover:bg-[#171c23] cursor-pointer"
              >
                <ShieldCheck className="w-3.5 h-3.5" />
              </button>
            )}

          {!readOnly && activeThread && (activeThread.status === 'failed' || activeThread.status === 'cancelled') && (
            <button
              type="button"
              onClick={() => void onRetry()}
              title="重试"
              className="w-[26px] h-[26px] rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23] cursor-pointer"
            >
              <RotateCcw className="w-3.5 h-3.5" />
            </button>
          )}

          {!readOnly && activeThread && (activeThread.status === 'running' || activeThread.status === 'queued') && (
            <button
              type="button"
              onClick={() => {
                if (window.confirm('停止当前会话？正在执行的任务会中断。')) {
                  void onCancel();
                }
              }}
              title="停止执行"
              className="w-[26px] h-[26px] rounded-[6px] flex items-center justify-center text-[#ef7a7a] hover:bg-[#ef7a7a]/15 cursor-pointer"
            >
              <Square className="w-3 h-3 fill-current" />
            </button>
          )}

          {!readOnly && activeThread && (
            activeThread.resolution === 'resolved' ? (
              <button
                type="button"
                onClick={() => void onReopen()}
                title="恢复会话"
                className="w-[26px] h-[26px] rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23] cursor-pointer"
              >
                <RotateCcw className="w-3.5 h-3.5" />
              </button>
            ) : (
              <button
                type="button"
                onClick={() => void onResolve()}
                title="标记已解决"
                className="w-[26px] h-[26px] rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#58c08d] hover:bg-[#171c23] cursor-pointer"
              >
                <Check className="w-3.5 h-3.5" />
              </button>
            )
          )}

          {/* Expand / Restore Split & Close pane (hidden when embedded; RightWorkbenchPanel top bar owns them) */}
          {!embedded && (
            <>
              <button
                type="button"
                onClick={onToggleExpand}
                title={expanded ? '恢复右侧分屏' : '展开全屏查看'}
                className="h-[26px] px-2 rounded-[6px] text-[11.5px] text-[#98a2b3] hover:text-[#e6eaf0] hover:bg-[#171c23] inline-flex items-center gap-1 transition-colors cursor-pointer"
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

              <button
                type="button"
                onClick={onClose}
                title="关闭会话"
                className="w-[26px] h-[26px] rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23] cursor-pointer"
              >
                <X className="w-4 h-4" />
              </button>
            </>
          )}
        </div>
      </header>

      {/* Session Execution Target Header Bar: Node + Engine selector right next to ModelPicker */}
      {activeThread && (
        <div className="shrink-0 px-3 py-1.5 border-b border-[#232a34] bg-[#0e1218] flex items-center gap-2 flex-wrap">
          <NodeTargetPicker
            nodeId={resolvedTarget.nodeId}
            engine={resolvedTarget.engine}
            nodes={nodes}
            systemStatus={systemStatus}
            project={project}
            disabled={readOnly || !onSwitchTarget}
            compact
            onChange={async (next) => {
              if (onSwitchTarget) await onSwitchTarget(next);
            }}
            onManageNodes={isAdmin ? onOpenNodeSettings : undefined}
          />
          {onSwitchModel && (
            <>
              <span className="h-3.5 w-[1px] bg-[#232a34] shrink-0" />
              <ModelPicker
                value={activeThread.model && activeThread.model !== 'agy-default' ? activeThread.model : ''}
                defaultModel={defaultModel}
                models={models}
                disabled={readOnly}
                onChange={onSwitchModel}
              />
            </>
          )}
          <div className="ml-auto flex items-center gap-1.5 shrink-0">
            {targetOffline && (
              <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-[5px] bg-[#ef7a7a]/10 border border-[#ef7a7a]/35 text-[10.5px] text-[#ef7a7a]">
                <WifiOff className="w-3 h-3 shrink-0" />
                <span>节点离线</span>
              </span>
            )}
            {targetUnmapped && (
              <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-[5px] bg-[#e2b04a]/10 border border-[#e2b04a]/35 text-[10.5px] text-[#e2b04a]">
                <FolderGit2 className="w-3 h-3 shrink-0" />
                <span>未映射目录</span>
                {isAdmin && onOpenProjectRoots && (
                  <button
                    type="button"
                    onClick={onOpenProjectRoots}
                    className="ml-0.5 underline hover:text-[#f7d484] cursor-pointer"
                  >
                    去配置
                  </button>
                )}
              </span>
            )}
          </div>
        </div>
      )}

      {/* Collapsible Diff strip if toggled from header */}
      {showDiffDrawer && (
        <div className="px-5 py-3 border-b border-[#232a34] bg-[#12161c] shrink-0">
          <div className="max-w-[720px] mx-auto space-y-2">
            <div className="flex items-center justify-between text-[12px]">
              <span className="text-[#98a2b3]">
                共 {diffFiles.length} 个变更文件
                {threadDiff ? (
                  <span className="ml-2 font-mono">
                    <span className="text-[#58c08d]">+{threadDiff.additions}</span>{' '}
                    <span className="text-[#ef7a7a]">-{threadDiff.deletions}</span>
                  </span>
                ) : null}
              </span>
              <button
                type="button"
                onClick={onRefreshDiff}
                className="inline-flex items-center gap-1 text-[11px] text-[#8b95a6] hover:text-[#e6eaf0] cursor-pointer"
              >
                <RefreshCw className={`w-3 h-3 ${diffLoading ? 'animate-spin' : ''}`} /> 刷新
              </button>
            </div>
            <div className="space-y-1 max-h-40 overflow-y-auto">
              {diffFiles.map((f) => (
                <button
                  key={f.path}
                  type="button"
                  onClick={() => onOpenDiffFile(f)}
                  className="w-full flex items-center gap-2 px-2.5 py-1.5 rounded-[7px] bg-[#0c0f13] hover:bg-[#171c23] border border-[#232a34] text-left cursor-pointer"
                >
                  <span className="text-[10.5px] font-mono text-[#7aa7f7] w-4">{f.status}</span>
                  <span className="text-[12px] font-mono text-[#e6eaf0] truncate flex-1">{f.path}</span>
                  <span className="text-[11px] font-mono shrink-0">
                    <span className="text-[#58c08d]">+{f.additions}</span>{' '}
                    <span className="text-[#ef7a7a]">-{f.deletions}</span>
                  </span>
                </button>
              ))}
            </div>
          </div>
        </div>
      )}

      {/* Calm Narrative Body (.pane-body > .column max-w-[720px]) with reverse pagination & bottom anchor */}
      <div className="relative flex-1 min-h-0 flex flex-col">
        <div
          ref={bodyRef}
          onScroll={(e) => {
            const el = e.currentTarget;
            const distBottom = el.scrollHeight - el.scrollTop - el.clientHeight;
            setShowScrollDown(distBottom > 240);
            if (el.scrollTop < 120 && threadDetail?.hasMoreMessages && !loadingOlder && onLoadOlder) {
              triggerLoadOlder();
            }
          }}
          className="flex-1 overflow-y-auto px-5 sm:px-[26px] pt-5 pb-14 min-h-0"
        >
          <div className="max-w-[720px] mx-auto">
            {threadDetail?.hasMoreMessages && (
              <div className="mb-4 flex justify-center">
                <button
                  type="button"
                  disabled={loadingOlder}
                  onClick={triggerLoadOlder}
                  className="inline-flex items-center gap-1.5 px-3 py-1 rounded-full text-[11.5px] text-[#8b95a6] hover:text-[#e6eaf0] bg-[#12161c] border border-[#232a34] cursor-pointer disabled:opacity-60"
                >
                  {loadingOlder ? (
                    <>
                      <Loader2 className="w-3 h-3 animate-spin text-[#7aa7f7]" />
                      <span>正在加载更早记录…</span>
                    </>
                  ) : (
                    <span>↑ 加载更早的对话记录</span>
                  )}
                </button>
              </div>
            )}
          {!threadDetail ? (
            loadError ? (
              <div className="my-6 max-w-[560px] mx-auto p-4 rounded-[10px] border border-[#ef7a7a]/35 bg-[#ef7a7a]/10 text-[13px] text-[#e6eaf0] leading-[1.7]">
                <div>这个会话没能加载出来：{loadError}</div>
                <button
                  type="button"
                  onClick={onReload}
                  className="mt-2.5 px-3 py-1 rounded-[7px] text-[12px] bg-[#171c23] border border-[#232a34] hover:border-[#8b95a6] cursor-pointer"
                >
                  重试
                </button>
              </div>
            ) : (
              <div className="py-16 flex items-center justify-center gap-2 text-[13px] text-[#8b95a6]">
                <Loader2 className="w-4 h-4 animate-spin text-[#7aa7f7]" /> 正在加载会话…
              </div>
            )
          ) : (
            (() => {
              // Keep decision messages in their exact chronological position in the conversation.
              // When a turn emits 1+ decision cards via agu_ask_user right before its own closing
              // assistant summary, place that summary immediately above those decision cards so the
              // user reads "explanation -> decision card(s) -> user choice -> next turn" naturally.
              const rawMsgs = [...threadDetail.messages];
              const msgs: ThreadDetail['messages'] = [];
              for (let i = 0; i < rawMsgs.length; ) {
                if (rawMsgs[i].kind === 'decision') {
                  let j = i;
                  while (j < rawMsgs.length && rawMsgs[j].kind === 'decision') j++;
                  if (j < rawMsgs.length && rawMsgs[j].role === 'assistant' && rawMsgs[j].kind !== 'decision') {
                    msgs.push(rawMsgs[j]);
                    for (let k = i; k < j; k++) msgs.push(rawMsgs[k]);
                    i = j + 1;
                    continue;
                  }
                }
                msgs.push(rawMsgs[i]);
                i++;
              }

              const decisionMap = new Map(threadDetail.decisions.map((d) => [d.id, d]));
              const inlineDecisionIds = new Set<string>();
              for (const m of msgs) {
                if (m.kind === 'decision') {
                  const did = parseJSONSafe<string[]>(m.refs, [])[0];
                  if (did && decisionMap.has(did)) inlineDecisionIds.add(did);
                }
              }
              const oldestLoadedMs =
                msgs.length > 0 ? Date.parse(msgs[0].at) : Number.NaN;
              // Decisions whose anchor `kind='decision'` message lives in an unloaded older page
              // must NOT fall back to the bottom as orphans — they appear in place once scrolled up.
              const orphanDecisions = threadDetail.decisions.filter((d) => {
                if (inlineDecisionIds.has(d.id)) return false;
                if (threadDetail.hasMoreMessages && d.status !== 'pending') return false;
                return true;
              });
              const visiblePermissions = threadDetail.permissions.filter((p) => {
                if (p.status === 'pending') return true;
                if (
                  threadDetail.hasMoreMessages &&
                  !Number.isNaN(oldestLoadedMs) &&
                  Date.parse(p.createdAt) < oldestLoadedMs
                ) {
                  return false;
                }
                return true;
              });

              const todos = threadDetail.todos || [];
              const doneTodos = todos.filter((td) => td.status === 'done').length;
              const hasActiveTodo = todos.some((td) => td.status === 'active');
              const firstOpenTodo = todos.findIndex((td) => td.status !== 'done');

              // Anchor the todo checklist chronologically right after the user message that
              // started the turn in which these todos were created/updated (never pinned to top).
              let todoAnchorIdx = -1;
              let hideOldDoneTodos = false;
              if (todos.length > 0) {
                const todoTimes = todos
                  .map((td) => Date.parse(td.updatedAt))
                  .filter((ms) => !Number.isNaN(ms));
                const todoRefMs = todoTimes.length > 0 ? Math.min(...todoTimes) + 1000 : Infinity;
                if (
                  threadDetail.hasMoreMessages &&
                  doneTodos === todos.length &&
                  !Number.isNaN(oldestLoadedMs) &&
                  todoRefMs < oldestLoadedMs
                ) {
                  hideOldDoneTodos = true;
                } else {
                  for (let i = 0; i < msgs.length; i++) {
                    if (msgs[i].role === 'user') {
                      const mt = Date.parse(msgs[i].at);
                      if (Number.isNaN(mt) || mt <= todoRefMs) {
                        todoAnchorIdx = i;
                      }
                    }
                  }
                  if (todoAnchorIdx < 0) {
                    todoAnchorIdx = msgs.findIndex((m) => m.role === 'user');
                  }
                }
              }

              const lastMsgIdx = msgs.length - 1;
              const lastMsg = lastMsgIdx >= 0 ? msgs[lastMsgIdx] : undefined;
              const placeTimelineBeforeLastAssistant =
                !isRunning &&
                lastMsg !== undefined &&
                lastMsg.role === 'assistant' &&
                lastMsg.kind !== 'decision';

              const todoChecklistNode =
                todos.length > 0 && !hideOldDoneTodos
                  ? (() => {
                      const visibleTodos = showAllTodos || todos.length <= 5 ? todos : todos.slice(0, 5);
                      const hiddenCount = todos.length - visibleTodos.length;
                      return (
                        <div className="my-4 rounded-[12px] border border-[#232a34] bg-[#12161c] py-1">
                          <div className="text-[10.5px] uppercase tracking-[0.08em] text-[#8b95a6] px-4 pt-2 pb-1">
                            计划
                          </div>
                          {visibleTodos.map((td, idx) => {
                            const isDone = td.status === 'done';
                            const isActive =
                              isRunning && (td.status === 'active' || (!hasActiveTodo && idx === firstOpenTodo));
                            return (
                              <div
                                key={td.id}
                                className={`flex items-start gap-2.5 px-4 py-1 text-[13px] leading-[1.6] ${
                                  isDone ? 'text-[#98a2b3]' : isActive ? 'text-[#e6eaf0]' : 'text-[#8b95a6]'
                                }`}
                              >
                                <span className="w-3.5 pt-1 shrink-0 flex items-center justify-center text-[11px]">
                                  {isDone ? (
                                    <span className="text-[#58c08d]">✓</span>
                                  ) : isActive ? (
                                    <Loader2 className="w-3 h-3 text-[#7aa7f7] animate-spin" />
                                  ) : (
                                    <span className="text-[#8b95a6]">○</span>
                                  )}
                                </span>
                                <span className={isDone ? 'line-through text-[#8b95a6]' : ''}>{td.text}</span>
                              </div>
                            );
                          })}
                          <div className="flex items-center justify-between text-[11px] text-[#8b95a6] px-4 pt-1 pb-2">
                            <span>
                              {doneTodos}/{todos.length} 已完成
                            </span>
                            {todos.length > 5 && (
                              <button
                                type="button"
                                onClick={() => setShowAllTodos((v) => !v)}
                                className="text-[11.5px] text-[#98a2b3] hover:text-[#e6eaf0] cursor-pointer"
                              >
                                {hiddenCount > 0 ? `显示另外 ${hiddenCount} 项` : '收起部分待办'}
                              </button>
                            )}
                          </div>
                        </div>
                      );
                    })()
                  : null;

              const timelineNode = showActivityTrace ? (
                <ActivityTimeline
                  threadId={threadId}
                  activities={threadDetail.activities}
                  activitySummary={threadDetail.activitySummary}
                  activitiesLoaded={threadDetail.activitiesLoaded}
                  loadingActivities={loadingActivities}
                  onLoadMoreActivities={onLoadMoreActivities}
                  liveThought={liveThought}
                  isRunning={isRunning}
                  threadStatus={activeThread?.status}
                  durationLabel={durationLabel}
                  engineLabel={engineLabel}
                  onOpenFile={onOpenFile}
                />
              ) : null;

              const renderMessage = (m: ThreadDetail['messages'][number]) => {
                const atts = parseJSONSafe<Attachment[]>(m.attachments, []);
                const refs = parseJSONSafe<string[]>(m.refs, []);
                if (m.kind === 'decision') {
                  const did = refs[0];
                  const dec = did ? decisionMap.get(did) : undefined;
                  if (!dec) return null;
                  return <DecisionCard key={m.id} decision={dec} readOnly={readOnly} onChoose={onChooseDecision} />;
                }
                if (m.role === 'user') {
                  // Subtle collapsible coordinator-forwarded message (Claude Projects style: "1 条来自协调者的消息 >")
                  if (refs.includes('coordinator')) {
                    const isOpen = Boolean(openCoordMsgs[m.id]);
                    return (
                      <div key={m.id} className="my-3">
                        <button
                          type="button"
                          onClick={() =>
                            setOpenCoordMsgs((prev) => ({ ...prev, [m.id]: !prev[m.id] }))
                          }
                          className="inline-flex items-center gap-1 text-[12px] text-[#8b95a6] hover:text-[#e6eaf0] transition-colors cursor-pointer"
                        >
                          <span>1 条来自协调者的消息</span>
                          <ChevronRight
                            className={`w-3.5 h-3.5 transition-transform ${isOpen ? 'rotate-90' : ''}`}
                          />
                        </button>
                        {isOpen && (
                          <div className="mt-2 px-3 py-2.5 rounded-[10px] border border-[#232a34] bg-[#12161c]">
                            {atts.length > 0 && (
                              <AttachmentList
                                attachments={atts}
                                onOpenImage={onOpenImage}
                                align="start"
                                className="mb-2"
                              />
                            )}
                            {m.body.trim() && (
                              <Markdown
                                content={m.body}
                                projectId={projectId}
                                threadId={threadId}
                                artifacts={threadDetail.artifacts}
                                onOpenFile={onOpenFile}
                                onOpenImage={onOpenImage}
                                onOpenUrl={(u, title) => onOpenUrl(u, title)}
                                onOpenArtifactById={onOpenArtifactById}
                              />
                            )}
                          </div>
                        )}
                      </div>
                    );
                  }
                  return (
                    <div key={m.id} className="group my-[18px] flex flex-col items-end">
                      {m.authorName && (
                        <div className="text-[10.5px] text-[#8b95a6] mb-1 pr-1">{m.authorName}</div>
                      )}
                      {atts.length > 0 && (
                        <AttachmentList
                          attachments={atts}
                          onOpenImage={onOpenImage}
                          align="end"
                        />
                      )}
                      {m.body.trim() && (
                        <>
                          <div className="bg-[#171c23] border border-[#232a34] rounded-[12px] px-3.5 py-2.5 max-w-[84%] text-[14px] leading-[1.65] text-[#e6eaf0] whitespace-pre-wrap break-words">
                            {m.body}
                          </div>
                          <div className="mt-1 flex justify-end opacity-65 sm:opacity-0 sm:group-hover:opacity-100 focus-within:opacity-100 transition-opacity">
                            <CopyButton text={m.body} title="复制消息" />
                          </div>
                        </>
                      )}
                    </div>
                  );
                }
                if (m.role === 'system') {
                  return (
                    <div
                      key={m.id}
                      className="my-3 text-[12.5px] text-[#98a2b3] px-3.5 py-2.5 rounded-[9px] bg-[#12161c] border border-[#232a34]"
                    >
                      {m.body}
                    </div>
                  );
                }
                if ((m.kind as string) === 'executor') {
                  return (
                    <div
                      key={m.id}
                      className="my-2 text-[12px] text-[#8b95a6] px-3 py-1.5 rounded-[8px] bg-[#12161c]/70 border border-[#232a34]/70"
                    >
                      {m.body}
                    </div>
                  );
                }
                if (m.kind === 'report') {
                  const replyDur = formatDurationMs(m.durationMs);
                  return (
                    <div key={m.id} className="my-5 pt-3.5 border-t border-[#232a34]">
                      <div className="flex items-center gap-2 mb-1.5">
                        {replyDur ? (
                          <span className="text-[11.5px] text-[#8b95a6] tabular-nums">
                            用时 {replyDur}
                          </span>
                        ) : null}
                        <span className="text-[10.5px] uppercase tracking-[0.08em] text-[#58c08d]">
                          报告
                        </span>
                      </div>
                      <Markdown
                        content={m.body}
                        className="agu-report-prose"
                        projectId={projectId}
                        threadId={threadId}
                        artifacts={threadDetail.artifacts}
                        onOpenFile={onOpenFile}
                        onOpenImage={onOpenImage}
                        onOpenUrl={(u, title) => onOpenUrl(u, title)}
                        onOpenArtifactById={onOpenArtifactById}
                      />
                      {m.body.trim() && (
                        <div className="mt-1.5 flex items-center gap-1">
                          <CopyButton text={m.body} label="复制" title="复制完整 Markdown 内容" />
                        </div>
                      )}
                    </div>
                  );
                }
                const replyDur = m.role === 'assistant' ? formatDurationMs(m.durationMs) : '';
                return (
                  <div key={m.id} className="my-5">
                    {replyDur ? (
                      <div className="text-[11.5px] text-[#8b95a6] tabular-nums mb-1.5">
                        用时 {replyDur}
                      </div>
                    ) : null}
                    <Markdown
                      content={m.body}
                      projectId={projectId}
                      threadId={threadId}
                      artifacts={threadDetail.artifacts}
                      onOpenFile={onOpenFile}
                      onOpenImage={onOpenImage}
                      onOpenUrl={(u, title) => onOpenUrl(u, title)}
                      onOpenArtifactById={onOpenArtifactById}
                    />
                    {m.body.trim() && (
                      <div className="mt-1.5 flex items-center gap-1">
                        <CopyButton text={m.body} label="复制" title="复制完整 Markdown 内容" />
                      </div>
                    )}
                  </div>
                );
              };

              return (
                <>
                  {/* Status banner (.now-strip) when action is needed */}
                  {targetOffline && (
                    <div className="flex items-center gap-2.5 px-3.5 py-2.5 rounded-[9px] border border-[#ef7a7a]/35 bg-[#ef7a7a]/[0.07] mb-4 text-[12.5px]">
                      <WifiOff className="w-4 h-4 text-[#ef7a7a] shrink-0" />
                      <span className="text-[#e6eaf0] flex-1">
                        远程节点「{resolvedTarget.nodeName}」当前离线，请确认目标电脑已运行{' '}
                        <code className="px-1 py-0.5 rounded bg-[#0c0f13] text-[11.5px] font-mono text-[#cfd6e2]">
                          agu agent
                        </code>
                        ，或在上方切换执行节点。
                      </span>
                    </div>
                  )}
                  {targetUnmapped && (
                    <div className="flex items-center gap-2.5 px-3.5 py-2.5 rounded-[9px] border border-[#e2b04a]/35 bg-[#e2b04a]/[0.07] mb-4 text-[12.5px]">
                      <FolderGit2 className="w-4 h-4 text-[#e2b04a] shrink-0" />
                      <span className="text-[#e6eaf0] flex-1">
                        项目「{project?.name}」尚未在远程节点「{resolvedTarget.nodeName}」配置本地目录映射，派发任务前请先填写路径。
                      </span>
                      {isAdmin && onOpenProjectRoots && (
                        <button
                          type="button"
                          onClick={onOpenProjectRoots}
                          className="shrink-0 px-2.5 py-1 rounded-[6px] text-[11.5px] font-medium bg-[#e2b04a]/15 hover:bg-[#e2b04a]/25 border border-[#e2b04a]/40 text-[#f2c86b] cursor-pointer"
                        >
                          配置目录映射
                        </button>
                      )}
                    </div>
                  )}
                  {activeThread?.status === 'waiting_decision' && (
                    <div className="flex items-center gap-2.5 px-3.5 py-2.5 rounded-[9px] border border-[#232a34] bg-[#7aa7f7]/[0.04] mb-4 text-[12.5px] text-[#98a2b3]">
                      <span className="w-[6.5px] h-[6.5px] rounded-full bg-[#e2b04a] shrink-0" />
                      <span className="text-[#e6eaf0]">等你选一个方向</span>
                    </div>
                  )}
                  {activeThread?.status === 'waiting_permission' && (
                    <div className="flex items-center gap-2.5 px-3.5 py-2.5 rounded-[9px] border border-[#e2b04a]/35 bg-[#e2b04a]/[0.06] mb-4 text-[12.5px]">
                      <span className="w-[6.5px] h-[6.5px] rounded-full bg-[#e2b04a] shrink-0" />
                      <span className="text-[#e6eaf0]">高风险操作等待你授权</span>
                    </div>
                  )}

                  {/* 1. Chronological messages with anchored Todo Checklist & ActivityTimeline */}
                  {todoAnchorIdx < 0 && todoChecklistNode}
                  {msgs.map((m, idx) => (
                    <div key={m.id}>
                      {placeTimelineBeforeLastAssistant && idx === lastMsgIdx && timelineNode}
                      {renderMessage(m)}
                      {todoAnchorIdx === idx && todoChecklistNode}
                    </div>
                  ))}
                  {!placeTimelineBeforeLastAssistant && timelineNode}

                  {/* 4. Live streaming prose with v1 blinking ▍ cursor */}
                  {liveText && (
                    <div className="my-5">
                      <Markdown
                        content={liveText}
                        live={true}
                        projectId={projectId}
                        threadId={threadId}
                        artifacts={threadDetail.artifacts}
                        onOpenFile={onOpenFile}
                        onOpenImage={onOpenImage}
                        onOpenUrl={(u, title) => onOpenUrl(u, title)}
                        onOpenArtifactById={onOpenArtifactById}
                      />
                    </div>
                  )}

                  {/* 5. Fallback for legacy/orphan Decision cards without a message anchor + Permission cards */}
                  {orphanDecisions.map((d) => (
                    <DecisionCard key={d.id} decision={d} readOnly={readOnly} onChoose={onChooseDecision} />
                  ))}
                  {visiblePermissions.map((p) => (
                    <PermissionCard key={p.id} permission={p} readOnly={readOnly} onDecide={onDecidePermission} />
                  ))}

                  {/* 6. v1 Live .run-indicator with ticking elapsed timer & actual engine/model */}
                  {isRunning && pendingDecisions.length === 0 && pendingPermissions.length === 0 && (
                    <div className="pt-3.5 pb-1">
                      <div className="flex items-center gap-2.5 text-[12.5px] text-[#98a2b3]">
                        <Loader2 className="w-3.5 h-3.5 text-[#7aa7f7] animate-spin shrink-0" />
                        <span className="text-[#e6eaf0] truncate">
                          {engineLabel} · {runningStepText}
                        </span>
                        {elapsed && (
                          <span className="ml-auto text-[#8b95a6] tabular-nums shrink-0">
                            {elapsed}
                          </span>
                        )}
                      </div>
                      {showStuckAlert && (
                        <div className="mt-2.5 flex flex-wrap items-center gap-2.5 px-3 py-2.5 rounded-[10px] border border-[#e2b04a]/35 bg-[#e2b04a]/[0.07] text-[12px] text-[#e6eaf0]">
                          <AlertTriangle className="w-4 h-4 text-[#e2b04a] shrink-0" />
                          <div className="min-w-0 flex-1 leading-[1.45]">
                            {isCommandStuck ? (
                              <>
                                <span className="font-medium text-[#f2c86b]">命令耗时较长</span>
                                <span className="text-[#cfd6e2]">
                                  ：已执行 {formatDurationMs(toolAgeSec * 1000)} 尚未返回（
                                  <span className="font-mono text-[11.5px]">{runningToolTitle}</span>
                                  ），可能在等待交互或已卡住。
                                </span>
                              </>
                            ) : (
                              <>
                                <span className="font-medium text-[#f2c86b]">长时间无新进展</span>
                                <span className="text-[#cfd6e2]">
                                  ：已连续 {formatDurationMs(quietSec * 1000)} 无工具或文本输出，可能正在等待外部响应或已卡住。
                                </span>
                              </>
                            )}
                          </div>
                          {!readOnly && (
                            <button
                              type="button"
                              onClick={() => {
                                if (window.confirm('停止本轮执行？正在等待的命令会被中止，之后可随时继续发送指令。')) {
                                  void onCancel();
                                }
                              }}
                              className="inline-flex items-center gap-1 px-2.5 py-1 rounded-[7px] bg-[#ef7a7a]/15 hover:bg-[#ef7a7a]/25 border border-[#ef7a7a]/35 text-[#ef7a7a] font-medium text-[11.5px] shrink-0 transition-colors cursor-pointer"
                            >
                              <Square className="w-2.5 h-2.5 fill-current" />
                              <span>停止本轮</span>
                            </button>
                          )}
                        </div>
                      )}
                    </div>
                  )}

                  {/* 6.5 Auto-surface latest turn's newly published / updated board artifact cards */}
                  {(() => {
                    const arts = threadDetail.artifacts || [];
                    if (arts.length === 0) return null;
                    let lastUserIdx = -1;
                    for (let i = msgs.length - 1; i >= 0; i--) {
                      if (msgs[i].role === 'user') {
                        lastUserIdx = i;
                        break;
                      }
                    }
                    const turnStartMs =
                      lastUserIdx >= 0
                        ? new Date(msgs[lastUserIdx].at).getTime() - 2000
                        : msgs.length > 0
                          ? new Date(msgs[0].at).getTime() - 2000
                          : 0;
                    if (!Number.isFinite(turnStartMs) || turnStartMs <= 0) return null;
                    const recentArts = arts
                      .filter((a) => {
                        const ts = new Date(a.updatedAt || a.createdAt).getTime();
                        return Number.isFinite(ts) && ts >= turnStartMs;
                      })
                      .sort(
                        (a, b) =>
                          new Date(b.updatedAt || b.createdAt).getTime() -
                          new Date(a.updatedAt || a.createdAt).getTime(),
                      )
                      .slice(0, 3);
                    if (recentArts.length === 0) return null;
                    return (
                      <div className="mt-4 pt-3 border-t border-[#232a34]/70">
                        <div className="text-[11px] text-[#8b95a6] mb-2 flex items-center gap-1.5">
                          <FileText className="w-3 h-3 text-[#7aa7f7] shrink-0" />
                          <span>本轮最新看板</span>
                        </div>
                        <div className="flex flex-wrap gap-2.5">
                          {recentArts.map((art) => {
                            const isHtml = art.kind === 'html';
                            return (
                              <button
                                key={art.id}
                                type="button"
                                onClick={() => onOpenArtifact(art)}
                                title={`点击预览 ${art.name}（v${art.currentVersion}）`}
                                className="w-full sm:w-[228px] rounded-[10px] border border-[#232a34] hover:border-[#7aa7f7]/55 bg-[#12161c] hover:bg-[#171c23] p-2.5 text-left transition-colors cursor-pointer group flex flex-col"
                              >
                                <div className="h-[64px] rounded-[7px] bg-[#0c0f13] border border-[#1d232c] px-2.5 py-2 mb-2 overflow-hidden flex flex-col justify-between">
                                  <div className="flex items-center justify-between gap-1.5">
                                    <span
                                      className={`inline-flex items-center gap-1 text-[9.5px] uppercase tracking-[0.06em] font-medium ${
                                        isHtml ? 'text-[#58c08d]' : 'text-[#7aa7f7]'
                                      }`}
                                    >
                                      {isHtml ? (
                                        <Globe className="w-3 h-3 shrink-0" />
                                      ) : (
                                        <FileText className="w-3 h-3 shrink-0" />
                                      )}
                                      {isHtml ? 'HTML 看板' : art.kind === 'markdown' ? 'MD 看板' : art.kind.toUpperCase()}
                                    </span>
                                    <span className="text-[9.5px] text-[#8b95a6] tabular-nums">
                                      v{art.currentVersion}
                                    </span>
                                  </div>
                                  <div className="text-[10.5px] leading-[1.35] text-[#8b95a6] line-clamp-2 whitespace-pre-line">
                                    {art.preview || '点击在工作台分屏打开预览'}
                                  </div>
                                </div>
                                <div className="flex items-center gap-1.5 min-w-0">
                                  <span
                                    className={`text-[12px] font-medium text-[#e6eaf0] truncate flex-1 ${
                                      isHtml ? 'group-hover:text-[#58c08d]' : 'group-hover:text-[#7aa7f7]'
                                    }`}
                                  >
                                    {art.name}
                                  </span>
                                  <ChevronRight className="w-3.5 h-3.5 text-[#8b95a6] group-hover:text-[#e6eaf0] shrink-0" />
                                </div>
                              </button>
                            );
                          })}
                        </div>
                      </div>
                    );
                  })()}

                  {/* 7. Compact collapsible Diff toggle (collapsed by default to keep conversation calm) */}
                  {diffFiles.length > 0 && !showDiffDrawer && (
                    <div className="mt-3">
                      <button
                        type="button"
                        onClick={() => setShowInlineDiff((v) => !v)}
                        className="inline-flex items-center gap-2 px-2.5 py-1 rounded-[8px] border border-[#232a34] bg-[#12161c]/70 hover:bg-[#171c23] text-[11.5px] text-[#8b95a6] hover:text-[#e6eaf0] transition-colors cursor-pointer"
                      >
                        <GitBranch className="w-3 h-3 text-[#7aa7f7] shrink-0" />
                        <span>变更 {diffFiles.length} 个文件</span>
                        {threadDiff && (
                          <span className="font-mono text-[11px]">
                            <span className="text-[#58c08d]">+{threadDiff.additions}</span>{' '}
                            <span className="text-[#ef7a7a]">-{threadDiff.deletions}</span>
                          </span>
                        )}
                        <ChevronRight
                          className={`w-3 h-3 transition-transform ${showInlineDiff ? 'rotate-90' : ''}`}
                        />
                      </button>

                      {showInlineDiff && (
                        <div className="mt-2 rounded-[10px] border border-[#232a34] bg-[#12161c] p-2.5 space-y-1 max-h-60 overflow-y-auto">
                          {diffFiles.map((f) => (
                            <button
                              key={f.path}
                              type="button"
                              onClick={() => onOpenDiffFile(f)}
                              className="w-full flex items-center gap-2 px-2.5 py-1.5 rounded-[7px] bg-[#0c0f13] hover:bg-[#171c23] border border-[#232a34] text-left cursor-pointer"
                            >
                              <span className="text-[10.5px] font-mono text-[#7aa7f7] w-4">{f.status}</span>
                              <span className="text-[12px] font-mono text-[#e6eaf0] truncate flex-1">
                                {f.path}
                              </span>
                              <span className="text-[11px] font-mono shrink-0">
                                <span className="text-[#58c08d]">+{f.additions}</span>{' '}
                                <span className="text-[#ef7a7a]">-{f.deletions}</span>
                              </span>
                            </button>
                          ))}
                        </div>
                      )}
                    </div>
                  )}
                </>
              );
            })()
          )}
          </div>
        </div>

        {showScrollDown && (
          <button
            type="button"
            title="回到底部"
            onClick={() => {
              const el = bodyRef.current;
              if (el) el.scrollTo({ top: el.scrollHeight, behavior: 'smooth' });
            }}
            className="absolute bottom-3 left-1/2 -translate-x-1/2 z-10 w-8 h-8 rounded-full bg-[#171c23] hover:bg-[#1e2630] border border-[#2f3a48] text-[#e6eaf0] shadow-lg flex items-center justify-center cursor-pointer"
          >
            <ArrowDown className="w-4 h-4" />
          </button>
        )}

        {/* Compact floating 看板 pill (web pages + session docs) */}
        {(() => {
          const arts = threadDetail?.artifacts || [];
          const htmlArtNames = new Set(arts.filter((a) => a.kind === 'html').map((a) => a.name.toLowerCase()));
          const boardWebPages = webPages.filter((wp) => !htmlArtNames.has(wp.name.toLowerCase()));
          const totalItems = boardWebPages.length + arts.length;
          if (totalItems === 0) return null;
          return (
            <>
              {showDocsPopover && (
                <div
                  className="fixed inset-0 z-20"
                  onClick={() => setShowDocsPopover(false)}
                />
              )}
              <div className="absolute bottom-3 right-3.5 z-30 flex flex-col items-end">
                {showDocsPopover && (
                  <div className="mb-2 w-[276px] max-w-[calc(100vw-32px)] max-h-[290px] overflow-y-auto rounded-[12px] border border-[#2a3340] bg-[#12161c]/98 backdrop-blur-md shadow-2xl p-1.5 space-y-0.5">
                    <div className="px-2 py-1 text-[10.5px] text-[#8b95a6] flex items-center justify-between">
                      <span>看板（{totalItems}）</span>
                      <button
                        type="button"
                        onClick={() => setShowDocsPopover(false)}
                        className="text-[#8b95a6] hover:text-[#e6eaf0] cursor-pointer"
                      >
                        <X className="w-3.5 h-3.5" />
                      </button>
                    </div>
                    {boardWebPages.length > 0 && (
                      <>
                        <div className="px-2 pt-1 pb-0.5 text-[10px] text-[#58c08d]/90">网页</div>
                        {boardWebPages.map((wp) => (
                          <button
                            key={`web:${wp.path}`}
                            type="button"
                            onClick={() => {
                              setShowDocsPopover(false);
                              if (onOpenWebPage) onOpenWebPage(wp);
                              else onOpenFile(wp.path);
                            }}
                            title={wp.path}
                            className="w-full flex items-center gap-2 px-2 py-1.5 rounded-[8px] hover:bg-[#171c23] text-left transition-colors cursor-pointer group"
                          >
                            <Globe className="w-3.5 h-3.5 text-[#58c08d] shrink-0" />
                            <div className="min-w-0 flex-1">
                              <div className="text-[12px] text-[#cfd6e2] group-hover:text-[#58c08d] truncate">
                                {wp.name}
                              </div>
                              {wp.title && wp.title !== wp.name && (
                                <div className="text-[10px] text-[#8b95a6] truncate">{wp.title}</div>
                              )}
                            </div>
                          </button>
                        ))}
                      </>
                    )}
                    {arts.length > 0 && (
                      <>
                        {boardWebPages.length > 0 && (
                          <div className="px-2 pt-1.5 pb-0.5 text-[10px] text-[#7aa7f7]/90">本会话文档</div>
                        )}
                        {arts.map((art) => (
                          <button
                            key={art.id}
                            type="button"
                            onClick={() => {
                              setShowDocsPopover(false);
                              onOpenArtifact(art);
                            }}
                            className="w-full flex items-center gap-2 px-2 py-1.5 rounded-[8px] hover:bg-[#171c23] text-left transition-colors cursor-pointer group"
                          >
                            {art.kind === 'html' ? (
                              <Globe className="w-3.5 h-3.5 text-[#58c08d] shrink-0" />
                            ) : (
                              <FileText className="w-3.5 h-3.5 text-[#7aa7f7] shrink-0" />
                            )}
                            <span className="text-[12px] text-[#cfd6e2] group-hover:text-[#e6eaf0] truncate flex-1">
                              {art.name}
                            </span>
                            <span className="text-[10px] text-[#8b95a6] shrink-0">v{art.currentVersion}</span>
                          </button>
                        ))}
                      </>
                    )}
                  </div>
                )}
                <button
                  type="button"
                  title={`打开看板（${totalItems} 项）`}
                  onClick={() => setShowDocsPopover((v) => !v)}
                  className={`inline-flex items-center gap-1.5 h-8 px-2.5 rounded-full border shadow-lg text-[11.5px] transition-colors cursor-pointer ${
                    showDocsPopover
                      ? 'bg-[#1e2630] border-[#7aa7f7]/70 text-[#e6eaf0]'
                      : 'bg-[#171c23]/95 hover:bg-[#1e2630] border-[#2f3a48] text-[#cfd6e2] hover:text-[#e6eaf0]'
                  }`}
                >
                  {boardWebPages.length > 0 ? (
                    <Globe className="w-3.5 h-3.5 text-[#58c08d] shrink-0" />
                  ) : (
                    <FileText className="w-3.5 h-3.5 text-[#7aa7f7] shrink-0" />
                  )}
                  <span>看板</span>
                  <span className="tabular-nums text-[#8b95a6]">{totalItems}</span>
                </button>
              </div>
            </>
          );
        })()}
      </div>

      {/* v1 Bottom Composer (hidden for read-only Viewers) */}
      {readOnly ? (
        <div className="shrink-0 px-4 py-2.5 border-t border-[#232a34] bg-[#0c0f13] text-center text-[12px] text-[#8b95a6]">
          当前为只读权限（Viewer），可查看对话、文件、记忆与网页预览
        </div>
      ) : (() => {
        const runningSinceMs = threadDetail?.runningSince ? new Date(threadDetail.runningSince).getTime() : 0;
        const queuedCount =
          isRunning && runningSinceMs > 0
            ? (threadDetail?.messages || []).filter(
                (m) => m.role === 'user' && new Date(m.at).getTime() > runningSinceMs,
              ).length
            : 0;
        const scrollToBottomSoon = () => {
          requestAnimationFrame(() => {
            if (bodyRef.current) {
              bodyRef.current.scrollTop = bodyRef.current.scrollHeight;
            }
          });
        };
        return (
          <Composer
            projectId={projectId}
            draftKey={`thread:${threadId}`}
            placeholder={
              isRunning
                ? '运行中：发消息可排队，或点「打断发」立刻改方向…'
                : enableSlashCommands
                  ? '补充要求、纠正或追问（输入 / 可用 /goal、/boost、/compact 等原生命令）…'
                  : '补充要求、纠正或追问…'
            }
            hint={activeThread ? engineLabel : undefined}
            enableSlashCommands={enableSlashCommands}
            isWorkSession
            isRunning={isRunning}
            queuedNotice={queuedCount > 0 ? `已排队 ${queuedCount} 条消息（本轮完成后自动执行）` : undefined}
            onInterruptQueued={queuedCount > 0 ? onInterruptQueued : undefined}
            onCancel={onCancel}
            onSend={async (content, attIds) => {
              await onSend(content, attIds, false);
              scrollToBottomSoon();
            }}
            onInterruptSend={async (content, attIds) => {
              await onSend(content, attIds, true);
              scrollToBottomSoon();
            }}
          />
        );
      })()}

      {/* v1 Decision History Modal (from header `决定 N` pill) */}
      {showDecisionHistory && threadDetail && (
        <div
          className="fixed inset-0 z-50 bg-[#030508]/72 backdrop-blur-[3px] flex items-center justify-center p-4"
          onClick={() => setShowDecisionHistory(false)}
        >
          <div
            onClick={(e) => e.stopPropagation()}
            className="w-full max-w-[600px] max-h-[80vh] flex flex-col rounded-[14px] bg-[#12161c] border border-[#232a34] overflow-hidden shadow-2xl"
          >
            <div className="px-4 py-3 border-b border-[#232a34] flex items-center justify-between">
              <h3 className="text-[13.5px] font-semibold text-[#e6eaf0]">决定记录</h3>
              <button
                type="button"
                onClick={() => setShowDecisionHistory(false)}
                className="w-7 h-7 rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23] cursor-pointer"
              >
                <X className="w-4 h-4" />
              </button>
            </div>
            <div className="flex-1 overflow-y-auto p-4 space-y-2.5">
              {threadDetail.decisions.map((dec) => {
                const opts = parseJSONSafe<DecisionOption[]>(dec.options, []);
                const chosen = opts.find((o) => o.id === dec.chosen);
                const stateText =
                  dec.status === 'pending'
                    ? '待选择'
                    : chosen
                      ? `已选：${chosen.label}`
                      : dec.status === 'superseded'
                        ? '已作废'
                        : dec.status;
                return (
                  <div
                    key={dec.id}
                    className="rounded-[10px] border border-[#232a34] bg-[#0c0f13] px-3 py-2.5"
                  >
                    <div className="text-[13px] text-[#e6eaf0] mb-1">{dec.question}</div>
                    <div
                      className={`text-[11.5px] mb-2 ${
                        dec.status === 'pending' ? 'text-[#e2b04a]' : 'text-[#58c08d]'
                      }`}
                    >
                      {stateText}
                    </div>
                    <div className="flex flex-wrap gap-1.5">
                      {opts.map((o) => (
                        <span
                          key={o.id}
                          className={`text-[11.5px] px-2 py-0.5 rounded-full border ${
                            o.id === dec.chosen
                              ? 'text-[#58c08d] border-[#58c08d]'
                              : 'text-[#8b95a6] border-[#232a34]'
                          }`}
                        >
                          {o.label}
                        </span>
                      ))}
                    </div>
                  </div>
                );
              })}
            </div>
          </div>
        </div>
      )}
    </section>
  );
}
