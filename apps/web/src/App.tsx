import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { ArrowDown, Loader2, Menu, PanelRightOpen, Play, Settings } from 'lucide-react';
import type {
  Activity,
  Artifact,
  Attachment,
  AuthStatus,
  CoordinatorStatus,
  DiffFile,
  Memory,
  Message,
  ModelOption,
  NodeInfo,
  Project,
  ProjectDetail,
  ProjectWebPage,
  RunHealth,
  SSEEnvelope,
  StudioOverview,
  SystemStatus,
  Thread,
  ThreadDetail,
  ThreadDiff,
  ThreadStatus,
  Todo,
} from './types';
import {
  api,
  mergeMessagePages,
  newOpId,
  parseJSONSafe,
  setAllowedTokenOrigins,
  setUnauthorizedListener,
  withToken,
} from './api';
import { swrCache } from './cache';
import { clearAllDrafts } from './drafts';
import { initSoundUnlock, loadSoundSettings, playNotificationSound } from './sound';
import { Sidebar } from './components/Sidebar';
import { AttachmentList } from './components/AttachmentList';
import { Composer } from './components/Composer';
import { CopyButton } from './components/CopyButton';
import { Markdown } from './components/Markdown';
import { DispatchSessionCard } from './components/ActionCards';
import { WorkSessionPane } from './components/WorkSessionPane';
import { formatModelParts } from './components/ModelPicker';
import { RightWorkbenchPanel, type RightWorkbenchTab } from './components/RightWorkbenchPanel';
import { AuthGate } from './components/AuthGate';
import { SoundModal } from './components/SoundModal';
import { TeamModal } from './components/TeamModal';
import {
  ImageLightbox,
  LibraryModal,
  ProjectModal,
  SettingsModal,
  ViewerModal,
  type SettingsTab,
  type ViewerState,
} from './components/Modals';
import {
  engineDisplayName,
  getEffectiveThreadTarget,
  getModelsForTarget,
  sortNodes,
} from './nodes';
import { setAuthToken } from './api';

function mergeActivityLists(existing: Activity[], incoming: Activity[]): Activity[] {
  const byId = new Map<string, Activity>();
  const order: string[] = [];
  for (const a of existing) {
    if (!byId.has(a.id)) order.push(a.id);
    byId.set(a.id, a);
  }
  for (const a of incoming) {
    if (!byId.has(a.id)) order.push(a.id);
    byId.set(a.id, a);
  }
  return order.map((id) => byId.get(id)!);
}

function ViewerCoordinatorSidePane({
  project,
  projectDetail,
  threadMap,
  activeThreadId,
  sourceThread,
  nodes,
  systemStatus,
  coordStatus,
  coordElapsed,
  liveCoordText,
  coordLoadingOlder,
  composerHint,
  enableSlashCommands = false,
  readOnly = false,
  onLoadOlder,
  onSend,
  onOpenThread,
  onOpenFile,
  onOpenImage,
  onOpenUrl,
  onOpenArtifactById,
  onVerify,
}: {
  project: Project;
  projectDetail: ProjectDetail;
  threadMap: Map<string, Thread>;
  activeThreadId: string | null;
  sourceThread?: Thread;
  nodes: NodeInfo[];
  systemStatus?: SystemStatus;
  coordStatus: CoordinatorStatus | null;
  coordElapsed: string;
  liveCoordText: string;
  coordLoadingOlder: boolean;
  composerHint: string;
  enableSlashCommands?: boolean;
  readOnly?: boolean;
  onLoadOlder: (beforeApply?: () => void) => Promise<void>;
  onSend: (content: string, attIds: string[]) => Promise<void>;
  onOpenThread: (id: string) => void;
  onOpenFile: (path: string) => void;
  onOpenImage: (url: string, name: string) => void;
  onOpenUrl: (url: string, title?: string) => void;
  onOpenArtifactById: (id: string) => void;
  onVerify: (id: string) => void;
}) {
  const bodyRef = useRef<HTMLDivElement>(null);
  const needsBottomRef = useRef(true);
  const restoreScrollRef = useRef<{ prevHeight: number; prevTop: number; prevFirstId: string } | null>(null);
  const [showScrollDown, setShowScrollDown] = useState(false);

  const msgCount = projectDetail.coordinatorMessages.length;
  const firstMsgId = projectDetail.coordinatorMessages[0]?.id || '';
  useLayoutEffect(() => {
    const el = bodyRef.current;
    if (!el) return;
    if (restoreScrollRef.current) {
      if (firstMsgId && firstMsgId !== restoreScrollRef.current.prevFirstId) {
        const { prevHeight, prevTop } = restoreScrollRef.current;
        restoreScrollRef.current = null;
        el.scrollTop = prevTop + (el.scrollHeight - prevHeight);
      }
      return;
    }
    if (needsBottomRef.current) {
      needsBottomRef.current = false;
      el.scrollTop = el.scrollHeight;
      requestAnimationFrame(() => {
        if (bodyRef.current) bodyRef.current.scrollTop = bodyRef.current.scrollHeight;
      });
      return;
    }
    if (el.scrollHeight - el.scrollTop - el.clientHeight < 220) {
      el.scrollTop = el.scrollHeight;
    }
  }, [project.id, msgCount, firstMsgId, coordStatus?.busy, liveCoordText.length]);

  const triggerLoadOlder = () => {
    if (!projectDetail.coordinatorHasMore || coordLoadingOlder) return;
    const prevFirstId = projectDetail.coordinatorMessages[0]?.id || '';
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

  return (
    <section className="h-full flex flex-col min-w-0 min-h-0 bg-[#0c0f13]">
      <header className="h-[44px] shrink-0 px-3 border-b border-[#232a34] flex items-center gap-2 bg-[#0c0f13]">
        <span className="text-[12.5px] font-semibold text-[#e6eaf0] truncate">
          协调管家 · {project.name}
        </span>
        {sourceThread && (
          <button
            type="button"
            onClick={() => onOpenThread(sourceThread.id)}
            title={`切换到该文档的来源会话：${sourceThread.title}`}
            className="ml-auto inline-flex items-center gap-1 px-2 py-0.5 rounded-[6px] text-[11px] bg-[#171c23] hover:bg-[#1e2630] border border-[#232a34] hover:border-[#7aa7f7]/50 text-[#98a2b3] hover:text-[#e6eaf0] shrink-0 max-w-[46%] cursor-pointer transition-colors"
          >
            <span className="truncate">切到来源会话</span>
          </button>
        )}
        {coordStatus?.busy && (
          <Loader2
            className={`w-3.5 h-3.5 text-[#7aa7f7] animate-spin shrink-0 ${sourceThread ? '' : 'ml-auto'}`}
          />
        )}
      </header>
      <div className="relative flex-1 min-h-0 flex flex-col">
        <div
          ref={bodyRef}
          onScroll={(e) => {
            const el = e.currentTarget;
            setShowScrollDown(el.scrollHeight - el.scrollTop - el.clientHeight > 240);
            if (el.scrollTop < 120 && projectDetail.coordinatorHasMore && !coordLoadingOlder) {
              triggerLoadOlder();
            }
          }}
          className="flex-1 overflow-y-auto px-4 pt-4 pb-8 min-h-0"
        >
          {projectDetail.coordinatorHasMore && (
            <div className="mb-3 flex justify-center">
              <button
                type="button"
                disabled={coordLoadingOlder}
                onClick={triggerLoadOlder}
                className="inline-flex items-center gap-1.5 px-3 py-1 rounded-full text-[11.5px] text-[#8b95a6] hover:text-[#e6eaf0] bg-[#12161c] border border-[#232a34] cursor-pointer disabled:opacity-60"
              >
                {coordLoadingOlder ? (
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
          {projectDetail.coordinatorMessages.length === 0 ? (
            <div className="py-4 text-[12.5px] text-[#8b95a6] leading-[1.7] space-y-2">
              <p>
                {readOnly
                  ? '该项目尚未产生协调对话记录。'
                  : '可以直接在这里边看文档边向协调管家提出修改意见或安排下一步。'}
              </p>
              {sourceThread && (
                <button
                  type="button"
                  onClick={() => onOpenThread(sourceThread.id)}
                  className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-[7px] text-[12px] bg-[#171c23] hover:bg-[#1e2630] border border-[#232a34] hover:border-[#7aa7f7]/50 text-[#e6eaf0] cursor-pointer"
                >
                  <span>切换到来源会话：{sourceThread.title}</span>
                </button>
              )}
            </div>
          ) : (
            projectDetail.coordinatorMessages.map((m) => {
            const atts = parseJSONSafe<Attachment[]>(m.attachments, []);
            if (m.role === 'user') {
              return (
                <div key={m.id} className="group my-4 flex flex-col items-end">
                  {m.authorName && (
                    <div className="text-[10.5px] text-[#8b95a6] mb-1 pr-1">{m.authorName}</div>
                  )}
                  {atts.length > 0 && (
                    <AttachmentList
                      attachments={atts}
                      onOpenImage={onOpenImage}
                      align="end"
                      compact
                    />
                  )}
                  {m.body.trim() && (
                    <>
                      <div className="bg-[#171c23] border border-[#232a34] rounded-[12px] px-3 py-2 max-w-[85%] text-[13.5px] leading-[1.6] text-[#e6eaf0] whitespace-pre-wrap break-words">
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
            if (m.kind === 'dispatch') {
              const refs = parseJSONSafe<string[]>(m.refs, []);
              const tid = refs[0];
              return (
                <div key={m.id}>
                  <DispatchSessionCard
                    thread={tid ? threadMap.get(tid) : undefined}
                    pulse={tid ? projectDetail.pulse[tid] : undefined}
                    note={m.body}
                    active={Boolean(tid && activeThreadId === tid)}
                    readOnly={readOnly}
                    threads={projectDetail.threads}
                    artifacts={projectDetail.artifacts}
                    nodes={nodes}
                    systemStatus={systemStatus}
                    project={project}
                    onOpen={onOpenThread}
                    onOpenFile={onOpenFile}
                    onOpenUrl={onOpenUrl}
                    onOpenArtifactById={onOpenArtifactById}
                    onVerify={onVerify}
                  />
                </div>
              );
            }
            if (m.role === 'system') {
              return (
                <div
                  key={m.id}
                  className="my-3 text-[12px] text-[#8b95a6] px-3 py-2 rounded-[8px] bg-[#12161c] border border-[#232a34]"
                >
                  {m.body}
                </div>
              );
            }
            return (
              <div key={m.id} className="my-4">
                <Markdown
                  content={m.body}
                  projectId={project.id}
                  threads={projectDetail.threads}
                  artifacts={projectDetail.artifacts}
                  onOpenThread={onOpenThread}
                  onOpenFile={onOpenFile}
                  onOpenImage={onOpenImage}
                  onOpenUrl={onOpenUrl}
                  onOpenArtifactById={onOpenArtifactById}
                />
                {m.body.trim() && (
                  <div className="mt-1.5 flex items-center gap-1">
                    <CopyButton text={m.body} label="复制" title="复制完整 Markdown 内容" />
                  </div>
                )}
              </div>
            );
          })
          )}
          {liveCoordText && (
            <div className="my-4">
              <Markdown
                content={liveCoordText}
                live={true}
                projectId={project.id}
                threads={projectDetail.threads}
                artifacts={projectDetail.artifacts}
                onOpenThread={onOpenThread}
                onOpenFile={onOpenFile}
                onOpenImage={onOpenImage}
                onOpenUrl={onOpenUrl}
                onOpenArtifactById={onOpenArtifactById}
              />
            </div>
          )}
          {coordStatus?.busy && (
            <div className="my-3 flex items-center gap-2 px-3 py-2 rounded-[9px] border border-[#232a34] bg-[#12161c]/80 text-[12px] text-[#98a2b3]">
              <Loader2 className="w-3.5 h-3.5 text-[#7aa7f7] animate-spin shrink-0" />
              <span className="text-[#e6eaf0] truncate">
                {liveCoordText ? '管家正在输出进展汇报…' : coordStatus.label || '管家正在思考与安排…'}
              </span>
              {coordElapsed && (
                <span className="ml-auto text-[11px] text-[#8b95a6] tabular-nums shrink-0">{coordElapsed}</span>
              )}
            </div>
          )}
        </div>
        {showScrollDown && (
          <button
            type="button"
            title="回到底部"
            onClick={() => {
              if (bodyRef.current) bodyRef.current.scrollTo({ top: bodyRef.current.scrollHeight, behavior: 'smooth' });
            }}
            className="absolute bottom-3 left-1/2 -translate-x-1/2 z-10 w-8 h-8 rounded-full bg-[#171c23] hover:bg-[#1e2630] border border-[#2f3a48] text-[#e6eaf0] shadow-lg flex items-center justify-center cursor-pointer"
          >
            <ArrowDown className="w-4 h-4" />
          </button>
        )}
      </div>
      {readOnly ? (
        <div className="shrink-0 px-4 py-2.5 border-t border-[#232a34] bg-[#0c0f13] text-center text-[11.5px] text-[#8b95a6]">
          当前为只读权限（Viewer），仅可查看对话与预览
        </div>
      ) : (
        <Composer
          projectId={project.id}
          draftKey={`coord:${project.id}`}
          placeholder={
            enableSlashCommands
              ? '跟管家交代任务、输入 /goal 彻底跑完或安排下一步…'
              : '跟管家交代任务、追问进度或安排下一步…'
          }
          hint={composerHint}
          enableSlashCommands={enableSlashCommands}
          onSend={async (content, attIds) => {
            await onSend(content, attIds);
            requestAnimationFrame(() => {
              if (bodyRef.current) bodyRef.current.scrollTop = bodyRef.current.scrollHeight;
            });
          }}
        />
      )}
    </section>
  );
}

export default function App() {
  const [authStatus, setAuthStatus] = useState<AuthStatus | null>(null);
  const [authChecking, setAuthChecking] = useState(true);
  const [inviteToken, setInviteToken] = useState<string>(() => {
    if (typeof window === 'undefined') return '';
    try {
      return new URLSearchParams(window.location.search).get('invite') || '';
    } catch {
      return '';
    }
  });

  const [projects, setProjects] = useState<Project[]>([]);
  const [studioOverview, setStudioOverview] = useState<StudioOverview | null>(null);
  const [currentProjectId, setCurrentProjectId] = useState<string | null>(null);
  const [projectDetail, setProjectDetail] = useState<ProjectDetail | null>(null);
  const [activeThreadId, setActiveThreadId] = useState<string | null>(null);
  const [threadDetail, setThreadDetail] = useState<ThreadDetail | null>(null);
  const [threadError, setThreadError] = useState<string>('');
  const [threadDiff, setThreadDiff] = useState<ThreadDiff | null>(null);
  const [diffLoading, setDiffLoading] = useState(false);

  const [systemStatus, setSystemStatus] = useState<SystemStatus | undefined>();
  const [nodes, setNodes] = useState<NodeInfo[]>([]);
  const [models, setModels] = useState<ModelOption[]>(() => {
    if (typeof window === 'undefined') return [];
    try {
      const raw = localStorage.getItem('agu.models.v1');
      if (!raw) return [];
      const parsed = JSON.parse(raw);
      return Array.isArray(parsed) ? (parsed as ModelOption[]) : [];
    } catch {
      return [];
    }
  });
  const persistModels = useCallback((list: ModelOption[]) => {
    if (!Array.isArray(list) || list.length === 0) return;
    setModels(list);
    try {
      localStorage.setItem('agu.models.v1', JSON.stringify(list));
    } catch {
      // ignore
    }
  }, []);
  const [previewPort, setPreviewPort] = useState<string>('');
  const [previewOrigin, setPreviewOrigin] = useState<string>('');
  const [connected, setConnected] = useState(false);

  // Ephemeral live streaming buffers (text, thought, focus & run-health deltas per thread, plus butler status)
  const [liveText, setLiveText] = useState<Record<string, string>>({});
  const [liveThought, setLiveThought] = useState<Record<string, string>>({});
  const [liveFocus, setLiveFocus] = useState<Record<string, string>>({});
  const [liveRunHealth, setLiveRunHealth] = useState<Record<string, RunHealth>>({});
  const [coordStatus, setCoordStatus] = useState<CoordinatorStatus | null>(null);
  const [coordElapsed, setCoordElapsed] = useState<string>('');

  // UI chrome state (Claude-Projects 3-column layout: right workbench panel open by default on desktop)
  const [mobileNavOpen, setMobileNavOpen] = useState(false);
  const [rightOpen, setRightOpen] = useState<boolean>(() =>
    typeof window !== 'undefined' ? window.innerWidth >= 1024 : true,
  );
  const [rightTab, setRightTab] = useState<RightWorkbenchTab>('threads');
  const [contextRefreshTick, setContextRefreshTick] = useState(0);
  const [sessionExpanded, setSessionExpanded] = useState(false);
  const [rightWidthPct, setRightWidthPct] = useState<number>(() => {
    if (typeof window === 'undefined') return 44;
    const saved = Number(localStorage.getItem('agu.rightSplitPct'));
    return Number.isFinite(saved) && saved >= 22 && saved <= 78 ? saved : 44;
  });
  const [splitSnapHint, setSplitSnapHint] = useState<'none' | 'coord-only' | 'right-only' | null>(null);
  const stageRef = useRef<HTMLElement>(null);
  const [modal, setModal] = useState<null | 'new-project' | 'library' | 'settings' | 'team' | 'sound'>(null);
  const [settingsTab, setSettingsTab] = useState<SettingsTab>('engine');
  const openSettings = useCallback((tab: SettingsTab = 'engine') => {
    setSettingsTab(tab);
    setModal('settings');
  }, []);
  const [soundEnabled, setSoundEnabled] = useState<boolean>(() => loadSoundSettings().enabled);
  const [viewer, setViewer] = useState<ViewerState | null>(null);
  const [lightboxImage, setLightboxImage] = useState<{ url: string; name: string } | null>(null);
  const [toast, setToast] = useState<string | null>(null);
  const [coordLoadingOlder, setCoordLoadingOlder] = useState(false);
  const [threadLoadingOlder, setThreadLoadingOlder] = useState(false);
  const [activitiesLoading, setActivitiesLoading] = useState(false);
  const [showCoordScrollDown, setShowCoordScrollDown] = useState(false);

  const projectBodyRef = useRef<HTMLDivElement>(null);
  const needsCoordBottomRef = useRef(true);
  const restoreCoordScrollRef = useRef<{ prevHeight: number; prevTop: number; prevFirstId: string } | null>(null);
  const activeThreadRef = useRef<string | null>(null);
  activeThreadRef.current = activeThreadId;
  const currentProjectIdRef = useRef<string | null>(null);
  currentProjectIdRef.current = currentProjectId;
  const viewerReqIdRef = useRef(0);
  const splitDragCleanupRef = useRef<(() => void) | null>(null);

  useEffect(() => {
    return () => {
      splitDragCleanupRef.current?.();
    };
  }, []);

  const showToast = useCallback((msg: string) => {
    setToast(msg);
    setTimeout(() => setToast((cur) => (cur === msg ? null : cur)), 3400);
  }, []);

  const clearInviteParam = useCallback(() => {
    setInviteToken('');
    try {
      const u = new URL(window.location.href);
      if (u.searchParams.has('invite')) {
        u.searchParams.delete('invite');
        window.history.replaceState({}, '', u.pathname + (u.search ? u.search : '') + u.hash);
      }
    } catch {
      // ignore
    }
  }, []);

  useEffect(() => {
    initSoundUnlock();
  }, []);

  const refreshAuth = useCallback(async () => {
    try {
      const me = await api.authMe();
      setAuthStatus(me);
      setPreviewPort(me.previewPort || '');
      setPreviewOrigin(me.previewOrigin || '');
      const trustedOrigins: string[] = [];
      if (me.previewOrigin) trustedOrigins.push(me.previewOrigin);
      if (me.previewPort) {
        trustedOrigins.push(`${window.location.protocol}//${window.location.hostname}:${me.previewPort}`);
      }
      setAllowedTokenOrigins(trustedOrigins);
      if (!me.authenticated) {
        swrCache.clearAll();
        clearAllDrafts();
        setProjects([]);
        setCurrentProjectId(null);
        setProjectDetail(null);
        setActiveThreadId(null);
        setThreadDetail(null);
        setAuthToken('');
        try {
          localStorage.removeItem('agu.settings.cache.v1');
          localStorage.removeItem('agu.project');
        } catch {
          // ignore
        }
        viewerReqIdRef.current += 1;
        setViewer(null);
        setLightboxImage(null);
        setModal(null);
        setStudioOverview(null);
        setSystemStatus(undefined);
        setNodes([]);
        setCoordStatus(null);
        setLiveText({});
        setLiveThought({});
        setLiveFocus({});
        setLiveRunHealth({});
        setThreadDiff(null);
        setThreadError('');
      } else {
        const scope = me.user?.id || me.user?.username || 'local';
        swrCache.setScope(scope);
        const cachedProjs = swrCache.getProjects();
        if (cachedProjs && cachedProjs.length > 0) {
          setProjects((prev) => (prev.length > 0 ? prev : cachedProjs));
          const savedId = localStorage.getItem('agu.project');
          const pickedId =
            (savedId && cachedProjs.some((p) => p.id === savedId) ? savedId : cachedProjs[0]?.id) || null;
          if (pickedId) {
            setCurrentProjectId((prev) => prev ?? pickedId);
            const cachedPd = swrCache.getProjectDetail(pickedId);
            if (cachedPd) {
              setProjectDetail((prev) => prev ?? cachedPd);
            }
          }
        }
      }
    } catch {
      // keep previous auth state on transient network drop
    } finally {
      setAuthChecking(false);
    }
  }, []);

  useEffect(() => {
    void refreshAuth();
    setUnauthorizedListener(() => {
      void refreshAuth();
    });
    return () => setUnauthorizedListener(null);
  }, [refreshAuth]);

  const refreshSystem = useCallback(async () => {
    try {
      const [st, h] = await Promise.all([api.systemStatus(), api.health()]);
      setSystemStatus(st);
      setPreviewPort(h.previewPort || '');
      setPreviewOrigin(h.previewOrigin || '');
    } catch {
      // ignore initial race
    }
    // Warm model list asynchronously so Settings & per-session ModelPicker open instantly
    void api
      .systemModels()
      .then(persistModels)
      .catch(() => {});
  }, [persistModels]);

  const loadNodes = useCallback(async () => {
    try {
      const list = await api.listNodes();
      setNodes(sortNodes(list));
    } catch {
      // ignore transient network errors
    }
  }, []);

  const loadStudio = useCallback(async () => {
    try {
      const ov = await api.getStudio();
      setStudioOverview(ov);
    } catch {
      // non-admin users or initial race: ignore
    }
  }, []);

  const loadProjects = useCallback(async (preferId?: string) => {
    const list = await api.listProjects();
    swrCache.setProjects(list);
    setProjects(list);
    let activePid: string | null = null;
    setCurrentProjectId((prev) => {
      if (preferId === 'prj_studio_hq') {
        activePid = preferId;
        return preferId;
      }
      if (preferId && list.some((p) => p.id === preferId)) {
        activePid = preferId;
        return preferId;
      }
      if (prev === 'prj_studio_hq') {
        activePid = prev;
        return prev;
      }
      if (prev && list.some((p) => p.id === prev)) {
        activePid = prev;
        return prev;
      }
      const saved = localStorage.getItem('agu.project');
      if (saved === 'prj_studio_hq') {
        activePid = saved;
        return saved;
      }
      if (saved && list.some((p) => p.id === saved)) {
        activePid = saved;
        return saved;
      }
      activePid = list[0]?.id ?? null;
      return activePid;
    });
    // Quietly warm up other projects in the sidebar so switching projects is 0ms instant.
    const others = list.filter((p) => p.id !== activePid).slice(0, 3);
    others.forEach((p, idx) => {
      window.setTimeout(() => swrCache.prefetchProject(p.id), 450 + idx * 250);
    });
  }, []);

  const loadProjectDetail = useCallback(async (projectId: string) => {
    const d = await api.getProject(projectId);
    const cachedPrev = swrCache.getProjectDetail(projectId);
    let merged: ProjectDetail = d;
    if (cachedPrev && cachedPrev.coordinatorMessages.length > 0) {
      const prevOldest = cachedPrev.coordinatorOldestRowId || 0;
      const nextOldest = d.coordinatorOldestRowId || 0;
      if (prevOldest > 0 && nextOldest > 0 && prevOldest < nextOldest) {
        merged = {
          ...d,
          coordinatorMessages: mergeMessagePages(cachedPrev.coordinatorMessages, d.coordinatorMessages),
          coordinatorHasMore: cachedPrev.coordinatorHasMore,
          coordinatorOldestRowId: cachedPrev.coordinatorOldestRowId,
        };
      }
    }
    swrCache.setProjectDetail(projectId, merged);
    if (currentProjectIdRef.current !== projectId) return;
    setProjectDetail(merged);
    if (d.coordinatorStatus) {
      setCoordStatus(d.coordinatorStatus.busy ? d.coordinatorStatus : null);
      if (!d.coordinatorStatus.busy && d.coordinatorId) {
        const cid = d.coordinatorId;
        setLiveText((prev) => {
          if (!prev[cid]) return prev;
          const next = { ...prev };
          delete next[cid];
          return next;
        });
      }
    }
    swrCache.prefetchTopThreads(d.threads, 3);
  }, []);

  const loadThreadDetail = useCallback(async (threadId: string) => {
    try {
      const d = await api.getThread(threadId);
      const cachedPrev = swrCache.getThreadDetail(threadId);
      let nextMsgs = d.messages;
      let nextHasMore = d.hasMoreMessages;
      let nextOldest = d.oldestMessageRowId;
      if (cachedPrev && cachedPrev.messages.length > 0) {
        const prevOldest = cachedPrev.oldestMessageRowId || 0;
        const incomingOldest = d.oldestMessageRowId || 0;
        if (prevOldest > 0 && incomingOldest > 0 && prevOldest < incomingOldest) {
          nextMsgs = mergeMessagePages(cachedPrev.messages, d.messages);
          nextHasMore = cachedPrev.hasMoreMessages;
          nextOldest = cachedPrev.oldestMessageRowId;
        }
      }
      // Preserve already lazy-loaded historical activities across SSE refreshes while updating live ones.
      // Any cached activity still marked 'running' that is no longer reported running by the server
      // (or belongs to a finished thread) must be settled so the timeline never spins forever.
      let nextActs = d.activities;
      let nextActsLoaded = d.activitiesLoaded;
      if (cachedPrev && (cachedPrev.activitiesLoaded || cachedPrev.activities.length > d.activities.length)) {
        const threadStillActive =
          d.thread.status === 'running' ||
          d.thread.status === 'queued' ||
          d.thread.status === 'waiting_permission';
        const serverRunningIds = new Set(
          d.activities.filter((a) => a.status === 'running').map((a) => a.id),
        );
        const settledStatus: Activity['status'] =
          d.thread.status === 'failed' || d.thread.status === 'cancelled' ? 'error' : 'done';
        const sanitizedCached = cachedPrev.activities.map((a) =>
          a.status === 'running' && (!threadStillActive || !serverRunningIds.has(a.id))
            ? { ...a, status: settledStatus }
            : a,
        );
        nextActs = mergeActivityLists(sanitizedCached, d.activities);
        const total = Math.max(d.activitySummary?.total || 0, nextActs.length);
        nextActsLoaded = Boolean(d.activitiesLoaded || (cachedPrev.activitiesLoaded && nextActs.length >= total));
      }
      const merged: ThreadDetail = {
        ...d,
        messages: nextMsgs,
        hasMoreMessages: nextHasMore,
        oldestMessageRowId: nextOldest,
        activities: nextActs,
        activitiesLoaded: nextActsLoaded,
      };
      swrCache.setThreadDetail(threadId, merged);
      if (activeThreadRef.current !== threadId) return;
      setThreadError('');
      setThreadDetail(merged);
      if (d.thread.status !== 'running') {
        setLiveText((prev) => {
          if (!prev[threadId]) return prev;
          const next = { ...prev };
          delete next[threadId];
          return next;
        });
        setLiveThought((prev) => {
          if (!prev[threadId]) return prev;
          const next = { ...prev };
          delete next[threadId];
          return next;
        });
        setLiveFocus((prev) => {
          if (!prev[threadId]) return prev;
          const next = { ...prev };
          delete next[threadId];
          return next;
        });
        setLiveRunHealth((prev) => {
          if (!(threadId in prev)) return prev;
          const next = { ...prev };
          delete next[threadId];
          return next;
        });
      } else if (d.runHealth) {
        const srv = d.runHealth;
        setLiveRunHealth((prev) => {
          const cur = prev[threadId];
          const srvTs = srv.lastActivityAt ? new Date(srv.lastActivityAt).getTime() : 0;
          const curTs = cur?.lastActivityAt ? new Date(cur.lastActivityAt).getTime() : 0;
          if (!cur || srvTs >= curTs) {
            return { ...prev, [threadId]: srv };
          }
          return prev;
        });
      }
    } catch (err) {
      if (activeThreadRef.current === threadId && !swrCache.getThreadDetail(threadId)) {
        setThreadError(err instanceof Error ? err.message : '加载会话失败');
      }
    }
  }, []);

  const handleLoadMoreActivities = useCallback(async () => {
    if (!activeThreadId || !threadDetail || threadDetail.thread.id !== activeThreadId || activitiesLoading) {
      return;
    }
    const targetTid = activeThreadId;
    const onlyRunningLoaded =
      !threadDetail.activitiesLoaded &&
      threadDetail.activities.every((a) => a.status === 'running');
    const offset = onlyRunningLoaded ? 0 : threadDetail.activities.length;
    setActivitiesLoading(true);
    try {
      const page = await api.listThreadActivities(targetTid, offset, 60);
      if (activeThreadRef.current !== targetTid) return;
      setThreadDetail((prev) => {
        if (!prev || prev.thread.id !== targetTid) return prev;
        const base = onlyRunningLoaded ? page.activities : mergeActivityLists(prev.activities, page.activities);
        const merged = mergeActivityLists(base, prev.activities.filter((a) => a.status === 'running'));
        const next: ThreadDetail = {
          ...prev,
          activities: merged,
          activitiesLoaded: !page.hasMore,
        };
        swrCache.setThreadDetail(targetTid, next);
        return next;
      });
    } catch (err) {
      showToast(err instanceof Error ? err.message : '加载执行步骤失败');
    } finally {
      setActivitiesLoading(false);
    }
  }, [activeThreadId, threadDetail, activitiesLoading, showToast]);

  const loadThreadDiff = useCallback(async (threadId: string) => {
    setDiffLoading(true);
    try {
      const d = await api.threadDiff(threadId);
      swrCache.setThreadDiff(threadId, d);
      if (activeThreadRef.current === threadId) {
        setThreadDiff(d);
      }
    } catch {
      if (activeThreadRef.current === threadId && !swrCache.getThreadDiff(threadId)) {
        setThreadDiff(null);
      }
    } finally {
      setDiffLoading(false);
    }
  }, []);

  useEffect(() => {
    if (!authStatus?.authenticated) return;
    void refreshSystem();
    void loadNodes();
    void loadProjects();
    void loadStudio();
  }, [authStatus?.authenticated, authStatus?.user?.id, refreshSystem, loadNodes, loadProjects, loadStudio]);

  // Periodic & window-focus refresh for multi-node live online status
  useEffect(() => {
    if (!authStatus?.authenticated) return;
    const timer = window.setInterval(() => {
      if (document.visibilityState === 'visible') {
        void loadNodes();
      }
    }, 30_000);
    const onWakeNodes = () => {
      if (document.visibilityState === 'visible') {
        void loadNodes();
      }
    };
    window.addEventListener('focus', onWakeNodes);
    window.addEventListener('online', onWakeNodes);
    document.addEventListener('visibilitychange', onWakeNodes);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener('focus', onWakeNodes);
      window.removeEventListener('online', onWakeNodes);
      document.removeEventListener('visibilitychange', onWakeNodes);
    };
  }, [authStatus?.authenticated, loadNodes]);

  useEffect(() => {
    viewerReqIdRef.current += 1;
    setViewer(null);
    setLightboxImage(null);
    if (!currentProjectId) {
      setProjectDetail(null);
      setActiveThreadId(null);
      setSessionExpanded(false);
      setThreadDetail(null);
      return;
    }
    localStorage.setItem('agu.project', currentProjectId);
    needsCoordBottomRef.current = true;
    restoreCoordScrollRef.current = null;
    setShowCoordScrollDown(false);
    setCoordLoadingOlder(false);
    setActiveThreadId(null);
    setSessionExpanded(false);
    setRightTab('threads');
    setThreadDetail(null);
    setThreadDiff(null);

    // SWR instant-open: paint cached project immediately (0ms), then silently revalidate in background.
    const cached = swrCache.getProjectDetail(currentProjectId);
    if (cached) {
      setProjectDetail(cached);
      setCoordStatus(cached.coordinatorStatus?.busy ? cached.coordinatorStatus : null);
      swrCache.prefetchTopThreads(cached.threads, 3);
    } else {
      setCoordStatus(null);
    }
    void loadProjectDetail(currentProjectId);
    if (currentProjectId === 'prj_studio_hq') {
      void loadStudio();
    }
  }, [currentProjectId, loadProjectDetail, loadStudio]);

  const handleLoadOlderCoordinator = useCallback(async (beforeApply?: () => void) => {
    if (
      !projectDetail?.coordinatorId ||
      !projectDetail.coordinatorHasMore ||
      !projectDetail.coordinatorOldestRowId ||
      coordLoadingOlder
    ) {
      return;
    }
    const targetProjectId = projectDetail.project.id;
    const prevFirstId = projectDetail.coordinatorMessages[0]?.id || '';
    setCoordLoadingOlder(true);
    try {
      const page = await api.listThreadMessages(
        projectDetail.coordinatorId,
        projectDetail.coordinatorOldestRowId,
        20,
      );
      if (currentProjectIdRef.current !== targetProjectId) return;
      if (page.messages.length > 0) {
        if (beforeApply) {
          beforeApply();
        } else {
          const el = projectBodyRef.current;
          if (el) {
            restoreCoordScrollRef.current = {
              prevHeight: el.scrollHeight,
              prevTop: el.scrollTop,
              prevFirstId,
            };
          }
        }
      }
      setProjectDetail((prev) => {
        if (!prev || prev.project.id !== targetProjectId) return prev;
        const next: ProjectDetail = {
          ...prev,
          coordinatorMessages: mergeMessagePages(page.messages, prev.coordinatorMessages),
          coordinatorHasMore: page.hasMore,
          coordinatorOldestRowId: page.oldestRowId || prev.coordinatorOldestRowId,
        };
        swrCache.setProjectDetail(targetProjectId, next);
        return next;
      });
    } catch (err) {
      if (currentProjectIdRef.current === targetProjectId) {
        showToast(err instanceof Error ? err.message : '加载历史消息失败');
      }
    } finally {
      setCoordLoadingOlder(false);
    }
  }, [projectDetail, coordLoadingOlder, showToast]);

  const handleLoadOlderThread = useCallback(async (beforeApply?: () => void) => {
    if (
      !activeThreadId ||
      !threadDetail ||
      threadDetail.thread.id !== activeThreadId ||
      !threadDetail.hasMoreMessages ||
      !threadDetail.oldestMessageRowId ||
      threadLoadingOlder
    ) {
      return;
    }
    const targetTid = activeThreadId;
    setThreadLoadingOlder(true);
    try {
      const page = await api.listThreadMessages(targetTid, threadDetail.oldestMessageRowId, 20);
      if (activeThreadRef.current !== targetTid) return;
      if (page.messages.length > 0) {
        beforeApply?.();
      }
      setThreadDetail((prev) => {
        if (!prev || prev.thread.id !== targetTid) return prev;
        const next: ThreadDetail = {
          ...prev,
          messages: mergeMessagePages(page.messages, prev.messages),
          hasMoreMessages: page.hasMore,
          oldestMessageRowId: page.oldestRowId || prev.oldestMessageRowId,
        };
        swrCache.setThreadDetail(targetTid, next);
        return next;
      });
    } finally {
      setThreadLoadingOlder(false);
    }
  }, [activeThreadId, threadDetail, threadLoadingOlder]);

  const openSession = useCallback((threadId: string) => {
    setRightTab('threads');
    setRightOpen(true);
    setActiveThreadId((prev) => {
      if (prev === null) {
        setSessionExpanded(false);
      }
      return threadId;
    });
  }, []);

  const closeSession = useCallback(() => {
    setActiveThreadId(null);
    setSessionExpanded(false);
  }, []);

  useEffect(() => {
    if (!activeThreadId) {
      setThreadDetail(null);
      setThreadDiff(null);
      return;
    }
    // SWR instant-open: show cached conversation immediately in 0ms without wiping to a loading spinner!
    const cached = swrCache.getThreadDetail(activeThreadId);
    if (cached) {
      setThreadError('');
      setThreadDetail(cached);
    } else {
      setThreadDetail((prev) => (prev?.thread.id === activeThreadId ? prev : null));
    }
    const cachedDiff = swrCache.getThreadDiff(activeThreadId);
    setThreadDiff(cachedDiff || null);

    void loadThreadDetail(activeThreadId);
    const shouldRefreshDiff =
      !cachedDiff ||
      !swrCache.isDiffFresh(activeThreadId) ||
      cached?.thread.status === 'running' ||
      cached?.thread.status === 'waiting_merge';
    if (shouldRefreshDiff) {
      void loadThreadDiff(activeThreadId);
    }
  }, [activeThreadId, loadThreadDetail, loadThreadDiff]);

  // Real-time SSE stream per project with 0ms optimistic message apply, heartbeat watchdog & wake sync
  useEffect(() => {
    if (!currentProjectId) {
      setConnected(false);
      return;
    }
    const cachedProj = swrCache.getProjectDetail(currentProjectId);
    let lastSeq = cachedProj?.project.lastSeq || 0;
    let es: EventSource | null = null;
    let disposed = false;
    let sseOpen = false;
    let lastStreamAt = Date.now();
    let refreshTimer: number | null = null;
    let pendingThreadRefresh = false;

    const flushRefresh = () => {
      refreshTimer = null;
      if (disposed) return;
      void loadProjectDetail(currentProjectId);
      const latestTid = activeThreadRef.current;
      if (latestTid && pendingThreadRefresh) {
        pendingThreadRefresh = false;
        void loadThreadDetail(latestTid);
      }
    };

    // Non-starving throttle: guarantees refresh fires within 350ms even during heavy activity bursts.
    const scheduleRefresh = (tid?: string) => {
      const curTid = activeThreadRef.current;
      if (curTid && (!tid || tid === curTid)) {
        pendingThreadRefresh = true;
      }
      if (refreshTimer === null) {
        refreshTimer = window.setTimeout(flushRefresh, 350);
      }
    };

    const syncNow = () => {
      if (disposed) return;
      void loadProjectDetail(currentProjectId);
      const latestTid = activeThreadRef.current;
      if (latestTid) {
        void loadThreadDetail(latestTid);
      }
    };

    const handlePing = (ev: MessageEvent, source: EventSource) => {
      if (disposed || es !== source) return;
      lastStreamAt = Date.now();
      sseOpen = true;
      setConnected(true);
      try {
        const p = JSON.parse(ev.data) as { seq?: number };
        if (typeof p?.seq === 'number' && p.seq > lastSeq) {
          lastSeq = p.seq;
        }
      } catch {
        // ignore malformed ping
      }
    };

    const handleEnv = (ev: MessageEvent, source: EventSource) => {
      if (disposed || es !== source) return;
      lastStreamAt = Date.now();
      try {
        const env = JSON.parse(ev.data) as SSEEnvelope;
        if (!env.ephemeral && env.seq > lastSeq) {
          lastSeq = env.seq;
        }
        if (env.type === 'coordinator.status') {
          const st = env.payload as CoordinatorStatus | undefined;
          if (st?.busy) {
            setCoordStatus(st);
          } else {
            setCoordStatus(null);
            scheduleRefresh();
          }
          return;
        }
        const touchRunHealth = (tid: string) => {
          const nowMs = Date.now();
          const nowIso = new Date(nowMs).toISOString();
          setLiveRunHealth((prev) => {
            const cur = prev[tid];
            if (cur?.lastActivityAt && nowMs - new Date(cur.lastActivityAt).getTime() < 3000) {
              return prev;
            }
            return { ...prev, [tid]: { ...cur, lastActivityAt: nowIso } };
          });
        };
        if (env.type === 'turn.started' && env.threadId) {
          setLiveRunHealth((prev) => ({
            ...prev,
            [env.threadId!]: {
              runningTool: undefined,
              runningToolSince: undefined,
              lastActivityAt: new Date().toISOString(),
            },
          }));
        }
        if (env.type === 'turn.delta' && env.threadId) {
          const p = env.payload as { kind?: string; text?: string; title?: string; since?: string } | undefined;
          if (p?.kind === 'running_tool') {
            setLiveRunHealth((prev) => ({
              ...prev,
              [env.threadId!]: {
                runningTool: (p.title || '').trim() || undefined,
                runningToolSince: (p.since || '').trim() || undefined,
                lastActivityAt: new Date().toISOString(),
              },
            }));
            return;
          }
          touchRunHealth(env.threadId);
          if (p?.kind === 'text_reset') {
            setLiveText((prev) => {
              if (!(env.threadId! in prev)) return prev;
              const next = { ...prev };
              delete next[env.threadId!];
              return next;
            });
          } else if (p?.kind === 'text' && p.text) {
            setLiveText((prev) => ({ ...prev, [env.threadId!]: (prev[env.threadId!] || '') + p.text }));
          } else if (p?.kind === 'thought' && p.text) {
            setLiveThought((prev) => ({
              ...prev,
              [env.threadId!]: ((prev[env.threadId!] || '') + p.text).slice(-1600),
            }));
          } else if (p?.kind === 'focus') {
            setLiveFocus((prev) => {
              const txt = (p.text || '').trim();
              if (!txt) {
                if (!(env.threadId! in prev)) return prev;
                const next = { ...prev };
                delete next[env.threadId!];
                return next;
              }
              return { ...prev, [env.threadId!]: txt };
            });
          }
          return;
        }
        if (
          env.threadId &&
          (env.type === 'message.added' ||
            env.type === 'todos.updated' ||
            env.type === 'activity.upsert')
        ) {
          touchRunHealth(env.threadId);
        }
        // 0ms direct optimistic apply for new messages from collaborators or assistant
        if (env.type === 'message.added' && env.payload) {
          const msg = env.payload as Message;
          if (msg?.id && msg.threadId) {
            if (msg.role === 'assistant' && (msg.kind === 'chat' || msg.kind === 'report')) {
              setLiveText((prev) => {
                if (!(msg.threadId in prev)) return prev;
                const next = { ...prev };
                delete next[msg.threadId];
                return next;
              });
            }
            if (activeThreadRef.current === msg.threadId) {
              setThreadDetail((prev) => {
                if (!prev || prev.thread.id !== msg.threadId) return prev;
                if (prev.messages.some((m) => m.id === msg.id)) return prev;
                const next: ThreadDetail = { ...prev, messages: [...prev.messages, msg] };
                swrCache.setThreadDetail(msg.threadId, next);
                return next;
              });
            } else {
              const cachedTh = swrCache.getThreadDetail(msg.threadId);
              if (cachedTh && !cachedTh.messages.some((m) => m.id === msg.id)) {
                swrCache.setThreadDetail(msg.threadId, { ...cachedTh, messages: [...cachedTh.messages, msg] });
              }
            }
            setProjectDetail((prev) => {
              if (!prev || prev.project.id !== currentProjectId || prev.coordinatorId !== msg.threadId) {
                return prev;
              }
              if (prev.coordinatorMessages.some((m) => m.id === msg.id)) return prev;
              const next: ProjectDetail = {
                ...prev,
                coordinatorMessages: [...prev.coordinatorMessages, msg],
              };
              swrCache.setProjectDetail(currentProjectId, next);
              return next;
            });
          }
        }
        // 0ms direct status badge update so teammates immediately see "运行中" / "已完成"
        if (env.type === 'thread.status_changed' && env.threadId && env.payload) {
          const payload = env.payload as { from?: ThreadStatus; to?: ThreadStatus };
          const st = payload.to;
          if (st) {
            const cachedProj = swrCache.getProjectDetail(currentProjectId);
            const matchedThread = cachedProj?.threads.find((t) => t.id === env.threadId);
            const isCoordinatorThread = cachedProj?.coordinatorId === env.threadId;
            if (!isCoordinatorThread && payload.from !== st) {
              const label = matchedThread?.title ? `「${matchedThread.title}」` : '工作会话';
              if (st === 'completed') {
                playNotificationSound('completed');
                showToast(`${label}已完成`);
              } else if (st === 'waiting_decision') {
                playNotificationSound('attention');
                showToast(`${label}等待你拍板`);
              } else if (st === 'waiting_permission') {
                playNotificationSound('attention');
                showToast(`${label}等待你授权`);
              } else if (st === 'failed') {
                playNotificationSound('error');
                showToast(`${label}执行异常`);
              }
            }
            setProjectDetail((prev) => {
              if (!prev || prev.project.id !== currentProjectId) return prev;
              const next: ProjectDetail = {
                ...prev,
                threads: prev.threads.map((t) => (t.id === env.threadId ? { ...t, status: st } : t)),
              };
              swrCache.setProjectDetail(currentProjectId, next);
              return next;
            });
            if (activeThreadRef.current === env.threadId) {
              setThreadDetail((prev) => {
                if (!prev || prev.thread.id !== env.threadId) return prev;
                const next: ThreadDetail = { ...prev, thread: { ...prev.thread, status: st } };
                swrCache.setThreadDetail(env.threadId!, next);
                return next;
              });
            }
          }
        }
        if (env.type === 'todos.updated' && env.threadId && activeThreadRef.current === env.threadId && Array.isArray(env.payload)) {
          const todos = env.payload as Todo[];
          setThreadDetail((prev) => {
            if (!prev || prev.thread.id !== env.threadId) return prev;
            const next: ThreadDetail = { ...prev, todos };
            swrCache.setThreadDetail(env.threadId!, next);
            return next;
          });
        }
        if (env.type === 'activity.upsert') {
          if (env.threadId && activeThreadRef.current === env.threadId && env.payload) {
            const act = env.payload as Activity;
            if (act?.id) {
              setThreadDetail((prev) => {
                if (!prev || prev.thread.id !== env.threadId) return prev;
                const merged = mergeActivityLists(prev.activities, [act]);
                const next: ThreadDetail = { ...prev, activities: merged };
                swrCache.setThreadDetail(env.threadId!, next);
                return next;
              });
            }
          }
          // Already merged optimistically; never trigger full REST refresh per tool step.
          return;
        }
        if (env.type === 'turn.ended' && env.threadId) {
          setLiveText((prev) => {
            const next = { ...prev };
            delete next[env.threadId!];
            return next;
          });
          setLiveThought((prev) => {
            const next = { ...prev };
            delete next[env.threadId!];
            return next;
          });
          setLiveFocus((prev) => {
            if (!(env.threadId! in prev)) return prev;
            const next = { ...prev };
            delete next[env.threadId!];
            return next;
          });
          setLiveRunHealth((prev) => {
            if (!(env.threadId! in prev)) return prev;
            const next = { ...prev };
            delete next[env.threadId!];
            return next;
          });
          // Settle any cached 'running' activities immediately when a turn finishes.
          const cached = swrCache.getThreadDetail(env.threadId);
          if (cached && cached.activities.some((a) => a.status === 'running')) {
            const settled: ThreadDetail = {
              ...cached,
              activities: cached.activities.map((a) =>
                a.status === 'running' ? { ...a, status: 'done' as const } : a,
              ),
            };
            swrCache.setThreadDetail(env.threadId, settled);
            if (activeThreadRef.current === env.threadId) {
              setThreadDetail((prev) =>
                prev && prev.thread.id === env.threadId
                  ? {
                      ...prev,
                      activities: prev.activities.map((a) =>
                        a.status === 'running' ? { ...a, status: 'done' as const } : a,
                      ),
                    }
                  : prev,
              );
            }
          }
          if (activeThreadRef.current === env.threadId) {
            void loadThreadDiff(env.threadId);
          }
        }
        if (env.type === 'node.updated') {
          void loadNodes();
          return;
        }
        if (
          env.type === 'memory.committed' ||
          env.type === 'memory.consolidated' ||
          env.type === 'project.updated'
        ) {
          setContextRefreshTick((n) => n + 1);
          if (env.type === 'project.updated' && currentProjectId === 'prj_studio_hq') {
            void loadProjects();
          }
          void loadStudio();
        }
        scheduleRefresh(env.threadId);
      } catch {
        // ignore malformed frame
      }
    };

    const eventTypes = [
      'project.updated',
      'node.updated',
      'coordinator.status',
      'thread.created',
      'thread.status_changed',
      'thread.resolution_changed',
      'message.added',
      'turn.started',
      'turn.delta',
      'turn.ended',
      'activity.upsert',
      'todos.updated',
      'todos.completed',
      'decision.requested',
      'decision.chosen',
      'decision.superseded',
      'permission.requested',
      'permission.decided',
      'artifact.published',
      'memory.committed',
      'memory.consolidated',
    ];

    const connect = () => {
      if (disposed) return;
      if (es) {
        es.close();
        es = null;
      }
      const streamPath =
        lastSeq > 0
          ? `/api/projects/${currentProjectId}/stream?after=${lastSeq}`
          : `/api/projects/${currentProjectId}/stream`;
      const nextEs = new EventSource(withToken(streamPath));
      es = nextEs;
      lastStreamAt = Date.now();
      nextEs.onopen = () => {
        if (disposed || es !== nextEs) return;
        sseOpen = true;
        lastStreamAt = Date.now();
        setConnected(true);
        scheduleRefresh();
      };
      nextEs.onerror = () => {
        if (disposed || es !== nextEs) return;
        sseOpen = false;
        setConnected(false);
      };
      nextEs.addEventListener('ping', (ev) => handlePing(ev as MessageEvent, nextEs));
      for (const et of eventTypes) {
        nextEs.addEventListener(et, (ev) => handleEnv(ev as MessageEvent, nextEs));
      }
    };

    connect();

    // Heartbeat watchdog + lightweight ETag-304 safety sync (prevents zombie streams on public WAN / Edge sleeping tabs)
    const watchdog = window.setInterval(() => {
      if (disposed || document.visibilityState !== 'visible') return;
      const idleMs = Date.now() - lastStreamAt;
      if (idleMs > 38_000) {
        sseOpen = false;
        setConnected(false);
        connect();
        syncNow();
        return;
      }
      // Lightweight fallback poll when SSE is disconnected or viewing an open conversation (returns 0-byte 304 if unchanged)
      if (!sseOpen || activeThreadRef.current) {
        syncNow();
      }
    }, 12_000);

    const handleWake = () => {
      if (disposed || document.visibilityState !== 'visible') return;
      if (Date.now() - lastStreamAt > 25_000 || !sseOpen) {
        connect();
      }
      syncNow();
    };
    window.addEventListener('focus', handleWake);
    window.addEventListener('online', handleWake);
    document.addEventListener('visibilitychange', handleWake);

    return () => {
      disposed = true;
      window.clearInterval(watchdog);
      window.removeEventListener('focus', handleWake);
      window.removeEventListener('online', handleWake);
      document.removeEventListener('visibilitychange', handleWake);
      if (refreshTimer !== null) window.clearTimeout(refreshTimer);
      if (es) es.close();
      setConnected(false);
    };
  }, [currentProjectId, loadProjectDetail, loadThreadDetail, loadThreadDiff, loadNodes]);

  // Ticking elapsed timer while the butler coordinator is thinking or compiling a report
  useEffect(() => {
    if (!coordStatus?.busy) {
      setCoordElapsed('');
      return;
    }
    const parsed = coordStatus.since ? new Date(coordStatus.since).getTime() : NaN;
    const startMs = Number.isNaN(parsed) ? Date.now() : parsed;
    const tick = () => {
      const sec = Math.max(0, Math.floor((Date.now() - startMs) / 1000));
      if (sec < 60) {
        setCoordElapsed(`${sec} 秒`);
      } else {
        setCoordElapsed(`${Math.floor(sec / 60)} 分 ${String(sec % 60).padStart(2, '0')} 秒`);
      }
    };
    tick();
    const timer = window.setInterval(tick, 1000);
    return () => window.clearInterval(timer);
  }, [coordStatus?.busy, coordStatus?.since]);

  // Preserve exact viewport position when prepending older coordinator messages,
  // land at the bottom on initial project open or returning from expanded session,
  // and follow new messages when near bottom.
  const coordVisible = Boolean(currentProjectId) && !(Boolean(projectDetail) && sessionExpanded);
  const coordMsgCount = projectDetail?.coordinatorMessages.length || 0;
  const firstCoordId = projectDetail?.coordinatorMessages[0]?.id || '';
  const liveCoordText = projectDetail?.coordinatorId ? liveText[projectDetail.coordinatorId] || '' : '';
  useLayoutEffect(() => {
    if (!coordVisible) {
      needsCoordBottomRef.current = true;
      return;
    }
    const el = projectBodyRef.current;
    if (!el) return;
    if (restoreCoordScrollRef.current) {
      if (firstCoordId && firstCoordId !== restoreCoordScrollRef.current.prevFirstId) {
        const { prevHeight, prevTop } = restoreCoordScrollRef.current;
        restoreCoordScrollRef.current = null;
        el.scrollTop = prevTop + (el.scrollHeight - prevHeight);
      }
      return;
    }
    if (needsCoordBottomRef.current && projectDetail?.project.id === currentProjectId) {
      needsCoordBottomRef.current = false;
      el.scrollTop = el.scrollHeight;
      requestAnimationFrame(() => {
        if (projectBodyRef.current) {
          projectBodyRef.current.scrollTop = projectBodyRef.current.scrollHeight;
        }
      });
      return;
    }
    if (el.scrollHeight - el.scrollTop - el.clientHeight < 220) {
      el.scrollTop = el.scrollHeight;
    }
  }, [coordVisible, currentProjectId, projectDetail?.project.id, coordMsgCount, firstCoordId, coordStatus?.busy, liveCoordText.length]);

  const threadMap = useMemo(() => {
    const m = new Map<string, ProjectDetail['threads'][number]>();
    for (const t of projectDetail?.threads || []) {
      m.set(t.id, t);
    }
    return m;
  }, [projectDetail]);

  const activeThreadsCount = useMemo(() => {
    return (projectDetail?.threads || []).filter(
      (t) =>
        t.resolution === 'open' &&
        ['running', 'queued', 'waiting_decision', 'waiting_permission', 'waiting_merge', 'blocked'].includes(
          t.status,
        ),
    ).length;
  }, [projectDetail]);

  const resolvePreviewUrl = useCallback(
    (relPath: string): string => {
      const normalized = relPath.startsWith('/') ? relPath : `/${relPath}`;
      if (previewOrigin) {
        return `${previewOrigin}${normalized}`;
      }
      const isStandardPort =
        window.location.protocol === 'https:' ||
        window.location.port === '' ||
        window.location.port === '80' ||
        window.location.port === '443';
      if (isStandardPort || !previewPort) {
        return normalized;
      }
      return `${window.location.protocol}//${window.location.hostname}:${previewPort}${normalized}`;
    },
    [previewOrigin, previewPort],
  );

  const handleOpenFile = async (path: string) => {
    if (!currentProjectId) return;
    const targetPid = currentProjectId;
    const targetTid = activeThreadId || undefined;
    const cleanTarget = path.trim().replace(/[?#].*$/, '');
    if (/\.(png|jpe?g|webp|gif|svg|bmp|ico|avif)$/i.test(cleanTarget)) {
      const q = new URLSearchParams({ path: cleanTarget });
      if (targetTid) q.set('thread', targetTid);
      if (viewer?.kind === 'file' && viewer.path) q.set('from', viewer.path);
      q.set('_ts', String(Date.now()));
      const rawUrl = withToken(`/api/projects/${targetPid}/file/raw?${q.toString()}`);
      const baseName = cleanTarget.split(/[/\\]/).pop() || cleanTarget;
      setLightboxImage({ url: rawUrl, name: baseName });
      return;
    }

    const reqId = ++viewerReqIdRef.current;
    const fileCacheKey = `file:${targetPid}:${targetTid || ''}:${path}`;
    const buildFilePreview = (resPath: string, resPreviewPath?: string): string | undefined => {
      if (!/\.(html|htm)$/i.test(resPath)) return undefined;
      if (resPreviewPath) {
        const encodedPreview = resPreviewPath
          .split('/')
          .map((seg, i) => (i <= 2 ? seg : encodeURIComponent(seg)))
          .join('/');
        return resolvePreviewUrl(encodedPreview);
      }
      const encodedPath = resPath
        .split('/')
        .map((seg) => encodeURIComponent(seg))
        .join('/');
      return resolvePreviewUrl(`/p/${targetPid}/${encodedPath}`);
    };

    const cachedFile = swrCache.getFileView(fileCacheKey);
    if (cachedFile && cachedFile.kind !== 'image') {
      setViewer({
        kind: 'file',
        path: cachedFile.path,
        body: cachedFile.body,
        previewUrl: buildFilePreview(cachedFile.path, cachedFile.previewPath),
      });
    }

    try {
      const res = await api.getProjectFile(targetPid, path, targetTid);
      if (viewerReqIdRef.current !== reqId || currentProjectIdRef.current !== targetPid) return;
      if ((res as { kind?: string }).kind === 'image') {
        const q = new URLSearchParams({ path: res.path });
        if (targetTid) q.set('thread', targetTid);
        q.set('_ts', String(Date.now()));
        const rawUrl = withToken(`/api/projects/${targetPid}/file/raw?${q.toString()}`);
        setLightboxImage({ url: rawUrl, name: res.path.split(/[/\\]/).pop() || res.path });
        return;
      }
      swrCache.setFileView(fileCacheKey, {
        path: res.path,
        body: res.body,
        kind: res.kind,
        previewPath: res.previewPath,
      });
      const filePreviewUrl = buildFilePreview(res.path, res.previewPath);
      setViewer((cur) => {
        // Avoid hijacking if user closed or switched viewer while revalidating a cached file
        if (cachedFile && (!cur || cur.kind !== 'file' || cur.path !== cachedFile.path)) {
          return cur;
        }
        return { kind: 'file', path: res.path, body: res.body, previewUrl: filePreviewUrl };
      });
    } catch (err) {
      if (viewerReqIdRef.current !== reqId || currentProjectIdRef.current !== targetPid) return;
      if (cachedFile) return;
      // Fallback: if the clicked filename is actually a published Artifact (e.g. a plan doc not written to disk yet)
      const targetName = path.split(/[/\\]/).pop() || path;
      const localArt = (threadDetail?.artifacts || []).find(
        (a) => a.name === path || a.name === targetName,
      );
      if (localArt) {
        void handleOpenArtifact(localArt);
        return;
      }
      try {
        const allArts = await api.listArtifacts(targetPid);
        if (viewerReqIdRef.current !== reqId || currentProjectIdRef.current !== targetPid) return;
        const matched = allArts.find((a) => a.name === path || a.name === targetName);
        if (matched) {
          void handleOpenArtifact(matched);
          return;
        }
        // Second fallback: check project memory path (e.g. decisions/calibrated-math-model.md)
        const memRes = await api.getMemoryBody(targetPid, path);
        if (viewerReqIdRef.current !== reqId || currentProjectIdRef.current !== targetPid) return;
        if (memRes?.memory) {
          setViewer({
            kind: 'file',
            path: memRes.memory.path.endsWith('.md') ? memRes.memory.path : `${memRes.memory.path}.md`,
            body: memRes.body,
            sources: memRes.sources || [],
            noSources: !memRes.sources || memRes.sources.length === 0,
            memoryMeta: memRes.memory,
          });
          return;
        }
      } catch {
        // fall through to toast
      }
      if (viewerReqIdRef.current === reqId && currentProjectIdRef.current === targetPid) {
        showToast(err instanceof Error ? err.message : '打开文件失败');
      }
    }
  };

  const handleOpenUrl = useCallback(
    (url: string, title?: string, sameOrigin?: boolean) => {
      viewerReqIdRef.current += 1;
      let resolved = url.trim();
      let allowSameOrigin = Boolean(sameOrigin);
      if (resolved.startsWith('/p/') || resolved.startsWith('/w/') || resolved.startsWith('/b/') || resolved.startsWith('/g/')) {
        resolved = resolvePreviewUrl(resolved);
        allowSameOrigin = true;
      } else if (
        (previewOrigin && resolved.startsWith(`${previewOrigin}/`)) ||
        (previewPort &&
          resolved.startsWith(`${window.location.protocol}//${window.location.hostname}:${previewPort}/`))
      ) {
        allowSameOrigin = true;
      }
      setViewer({ kind: 'url', url: resolved, title: title || resolved, sameOrigin: allowSameOrigin });
    },
    [previewOrigin, previewPort, resolvePreviewUrl],
  );

  const handleOpenWebPage = useCallback(
    (wp: ProjectWebPage) => {
      if (!currentProjectId) return;
      const encodedPath = wp.path
        .split('/')
        .map((seg) => encodeURIComponent(seg))
        .join('/');
      handleOpenUrl(`/p/${currentProjectId}/${encodedPath}`, wp.title || wp.name, true);
    },
    [currentProjectId, handleOpenUrl],
  );

  const handlePreviewProject = () => {
    if (!currentProjectId) return;
    handleOpenUrl(`/p/${currentProjectId}/index.html`, `${currentProject?.name || '项目'} · 网页预览`, true);
  };

  const handleOpenMemory = async (path: string, startEditing = false) => {
    if (!currentProjectId) return;
    const targetPid = currentProjectId;
    const reqId = ++viewerReqIdRef.current;
    const memKey = `mem:${targetPid}:${path}`;
    const cached = swrCache.getFileView(memKey);
    if (cached) {
      setViewer({
        kind: 'file',
        path: cached.path,
        body: cached.body,
        sources: cached.sources || [],
        noSources: cached.noSources,
        memoryMeta: cached.memoryMeta,
        startEditing,
      });
    }
    try {
      const res = await api.getMemoryBody(targetPid, path);
      const dispPath = res.memory.path.endsWith('.md') ? res.memory.path : `${res.memory.path}.md`;
      const entry = {
        path: dispPath,
        body: res.body,
        sources: res.sources || [],
        noSources: !res.sources || res.sources.length === 0,
        memoryMeta: res.memory,
      };
      swrCache.setFileView(memKey, entry);
      if (viewerReqIdRef.current !== reqId || currentProjectIdRef.current !== targetPid) return;
      setViewer((cur) => {
        if (cached && (!cur || cur.kind !== 'file' || cur.path !== cached.path)) return cur;
        return { kind: 'file', ...entry, startEditing };
      });
    } catch (err) {
      if (!cached && viewerReqIdRef.current === reqId && currentProjectIdRef.current === targetPid) {
        showToast(err instanceof Error ? err.message : '打开记忆失败');
      }
    }
  };

  const handleSaveMemory = async (input: {
    path: string;
    title: string;
    appliesWhen: string;
    body: string;
    pinned: boolean;
  }) => {
    const targetPid = (viewer?.kind === 'file' && viewer.memoryMeta?.projectId) || currentProjectId;
    if (!targetPid) return;
    const saved = await api.writeMemory(targetPid, {
      path: input.path,
      title: input.title,
      appliesWhen: input.appliesWhen,
      body: input.body,
      pinned: input.pinned,
    });
    const memKey = `mem:${targetPid}:${input.path}`;
    const dispPath = saved.path.endsWith('.md') ? saved.path : `${saved.path}.md`;
    const prevCached = swrCache.getFileView(memKey);
    const entry = {
      path: dispPath,
      body: input.body,
      sources: prevCached?.sources || [],
      noSources: prevCached?.noSources ?? true,
      memoryMeta: saved,
    };
    swrCache.setFileView(memKey, entry);
    if (currentProjectIdRef.current === targetPid) {
      setViewer((cur) =>
        cur && cur.kind === 'file' ? { kind: 'file', ...entry, startEditing: false } : cur,
      );
      setContextRefreshTick((n) => n + 1);
    }
    showToast(`已保存记忆「${saved.title || saved.path}」`);
  };

  const handleOpenMemoryIndex = (mems: Memory[], indexPreview?: string) => {
    viewerReqIdRef.current += 1;
    const md =
      indexPreview && indexPreview.trim()
        ? `# MEMORY.md\n\n${indexPreview}`
        : '# MEMORY.md\n\n' +
          mems.map((m) => `- **${m.title || m.path}** (\`${m.path}\`) — ${m.summary || m.appliesWhen || ''}`).join('\n');
    setViewer({ kind: 'file', path: 'MEMORY.md', body: md });
  };

  const handleOpenArtifactById = useCallback(
    async (artifactId: string) => {
      const cached = swrCache.getArtifact(artifactId);
      if (cached) {
        setViewer({ kind: 'artifact', artifact: cached.artifact, content: cached.content, mime: cached.mime });
      }
      try {
        const res = await api.getArtifact(artifactId);
        swrCache.setArtifact(artifactId, res);
        setViewer((cur) => {
          if (cached && (!cur || cur.kind !== 'artifact' || cur.artifact.id !== artifactId)) return cur;
          return { kind: 'artifact', artifact: res.artifact, content: res.content, mime: res.mime };
        });
      } catch (err) {
        if (!cached) {
          showToast(err instanceof Error ? err.message : '加载成果失败');
        }
      }
    },
    [showToast],
  );

  const handleOpenArtifact = async (art: Artifact) => {
    await handleOpenArtifactById(art.id);
  };

  const handleVerify = async (threadId: string) => {
    try {
      const vth = await api.verifyThread(threadId);
      showToast(`已启动独立验收「${vth.title}」`);
      if (currentProjectId) void loadProjectDetail(currentProjectId);
      openSession(vth.id);
    } catch (err) {
      showToast(err instanceof Error ? err.message : '拉起验收失败');
    }
  };

  const handleProjectRootsSaved = useCallback(
    (projectId: string, roots: Record<string, string>) => {
      setProjects((prev) => {
        const next = prev.map((p) => (p.id === projectId ? { ...p, nodeRoots: roots } : p));
        swrCache.setProjects(next);
        return next;
      });
      setProjectDetail((prev) => {
        if (!prev || prev.project.id !== projectId) return prev;
        const next: ProjectDetail = {
          ...prev,
          project: { ...prev.project, nodeRoots: roots },
        };
        swrCache.setProjectDetail(projectId, next);
        return next;
      });
      void loadProjectDetail(projectId);
    },
    [loadProjectDetail],
  );

  const handleDeleteProject = async (proj: Project) => {
    const ok = window.confirm(
      `确定删除项目「${proj.name}」吗？\n\n仅移除工作台内的会话记录、成果文档和记忆，不会删除本地目录（${proj.root}）中的任何文件。`,
    );
    if (!ok) return;
    try {
      await api.deleteProject(proj.id);
      if (localStorage.getItem('agu.project') === proj.id) {
        localStorage.removeItem('agu.project');
      }
      if (currentProjectId === proj.id) {
        setActiveThreadId(null);
        setSessionExpanded(false);
        setViewer(null);
        setCoordStatus(null);
        setProjectDetail(null);
      }
      setModal((cur) => (cur === 'settings' || cur === 'library' ? null : cur));
      await loadProjects();
      showToast(`已删除项目「${proj.name}」`);
    } catch (err) {
      showToast(err instanceof Error ? err.message : '删除项目失败');
    }
  };

  const currentProject = projectDetail?.project;
  const activeThread = threadDetail?.thread;
  const isAdmin = Boolean(authStatus?.user?.isAdmin);
  const isReadOnly =
    currentProject?.myRole === 'viewer' || projectDetail?.myRole === 'viewer';

  if (authChecking) {
    return (
      <div className="h-full w-full flex items-center justify-center bg-[#0c0f13] text-[#8b95a6]">
        <Loader2 className="w-5 h-5 animate-spin text-[#7aa7f7]" />
      </div>
    );
  }

  if (!authStatus?.authenticated || inviteToken) {
    return (
      <AuthGate
        authStatus={
          authStatus || {
            authEnabled: false,
            tokenRequired: false,
            authenticated: false,
            samePortPreview: true,
          }
        }
        inviteToken={inviteToken || undefined}
        onClearInvite={clearInviteParam}
        onAuthenticated={async () => {
          await refreshAuth();
        }}
      />
    );
  }

  const activeTarget = getEffectiveThreadTarget(activeThread, nodes, systemStatus);
  const activeThreadModels = getModelsForTarget(
    nodes,
    activeTarget.nodeId,
    activeTarget.engine,
    models,
    systemStatus,
  );
  const defaultEngineBase =
    systemStatus?.provider === 'mock'
      ? 'Mock ACP'
      : engineDisplayName(systemStatus?.cliEngine || 'agy');
  const sessionEngineBase =
    systemStatus?.provider === 'mock'
      ? 'Mock ACP'
      : activeTarget.isRemote
        ? `${activeTarget.nodeName} · ${engineDisplayName(activeTarget.engine)}`
        : engineDisplayName(activeTarget.engine);
  const activeDefaultModel =
    activeTarget.engine === (systemStatus?.cliEngine || 'agy')
      ? systemStatus?.cliModel || ''
      : activeThreadModels[0]?.id || '';
  const sessionModelName =
    activeThread?.model && activeThread.model !== 'agy-default'
      ? activeThread.model
      : activeDefaultModel;
  const sessionEngineWithModel = sessionModelName
    ? `${sessionEngineBase} (${sessionModelName})`
    : sessionEngineBase;

  const renderSessionPane = (inViewer: boolean) =>
    currentProject && activeThreadId ? (
      <WorkSessionPane
        projectId={currentProject.id}
        project={currentProject}
        threadId={activeThreadId}
        threadDetail={threadDetail}
        loadError={threadError}
        threadDiff={threadDiff}
        diffLoading={diffLoading}
        previewPort={previewPort}
        resolvePreviewUrl={resolvePreviewUrl}
        readOnly={isReadOnly}
        isAdmin={isAdmin}
        nodes={nodes}
        systemStatus={systemStatus}
        showActivityTrace={Boolean(systemStatus?.showActivityTrace)}
        loadingActivities={activitiesLoading}
        onLoadMoreActivities={handleLoadMoreActivities}
        liveText={liveText[activeThreadId]}
        liveThought={liveThought[activeThreadId]}
        liveFocus={liveFocus[activeThreadId]}
        liveRunHealth={liveRunHealth[activeThreadId]}
        engineLabel={sessionEngineWithModel}
        enableSlashCommands={activeTarget.engine === 'agy'}
        expanded={sessionExpanded}
        embedded={true}
        inViewer={inViewer}
        onToggleExpand={() => setSessionExpanded((v) => !v)}
        onClose={inViewer ? () => setViewer(null) : closeSession}
        onReload={() => {
          setThreadError('');
          void loadThreadDetail(activeThreadId);
        }}
        onOpenThread={(id) => openSession(id)}
        onSwitchMode={async (mode) => {
          await api.setThreadMode(activeThreadId, mode);
          showToast(mode === 'work' ? '已切换为可写工作模式，可直接继续编码执行' : '已切换为只读模式');
          if (currentProjectId) void loadProjectDetail(currentProjectId);
          void loadThreadDetail(activeThreadId);
        }}
        onSwitchTarget={async ({ nodeId, engine }) => {
          const targetTid = activeThreadId;
          const prevEngine = activeTarget.engine;
          const nextModels = getModelsForTarget(nodes, nodeId, engine, models, systemStatus);
          const curModel = activeThread?.model || '';
          const shouldResetModel =
            engine !== prevEngine && Boolean(curModel) && !nextModels.some((m) => m.id === curModel);
          try {
            const updated = await api.setThreadTarget(targetTid, {
              nodeId,
              engine,
              ...(shouldResetModel ? { model: '' } : {}),
            });
            setThreadDetail((prev) => {
              if (!prev || prev.thread.id !== targetTid) return prev;
              const next: ThreadDetail = {
                ...prev,
                thread: {
                  ...prev.thread,
                  nodeId: updated.nodeId,
                  engine: updated.engine,
                  model: updated.model,
                },
              };
              swrCache.setThreadDetail(targetTid, next);
              return next;
            });
            setProjectDetail((prev) => {
              if (!prev) return prev;
              const next: ProjectDetail = {
                ...prev,
                threads: prev.threads.map((t) =>
                  t.id === targetTid
                    ? { ...t, nodeId: updated.nodeId, engine: updated.engine, model: updated.model }
                    : t,
                ),
              };
              swrCache.setProjectDetail(prev.project.id, next);
              return next;
            });
            const resolved = getEffectiveThreadTarget(updated, nodes, systemStatus);
            showToast(`已切换本会话目标为 ${resolved.nodeName} · ${resolved.engine}`);
          } catch (err) {
            showToast(err instanceof Error ? err.message : '切换执行节点与引擎失败');
          }
        }}
        onOpenNodeSettings={() => openSettings('nodes')}
        onOpenProjectRoots={() => openSettings('general')}
        models={activeThreadModels}
        defaultModel={activeDefaultModel}
        onSwitchModel={async (modelId) => {
          const targetTid = activeThreadId;
          try {
            const updated = await api.setThreadModel(targetTid, modelId);
            setThreadDetail((prev) => {
              if (!prev || prev.thread.id !== targetTid) return prev;
              const next: ThreadDetail = { ...prev, thread: { ...prev.thread, model: updated.model } };
              swrCache.setThreadDetail(targetTid, next);
              return next;
            });
            setProjectDetail((prev) => {
              if (!prev) return prev;
              const next: ProjectDetail = {
                ...prev,
                threads: prev.threads.map((t) =>
                  t.id === targetTid ? { ...t, model: updated.model } : t,
                ),
              };
              swrCache.setProjectDetail(prev.project.id, next);
              return next;
            });
            if (modelId) {
              const parts = formatModelParts(modelId, activeThreadModels);
              showToast(
                `已切换本会话模型为 ${parts.family}${parts.tierLabel ? ` (${parts.tierLabel})` : ''}`,
              );
            } else {
              showToast('已恢复跟随引擎默认模型');
            }
          } catch (err) {
            showToast(err instanceof Error ? err.message : '切换模型失败');
          }
        }}
        onSend={async (content, attIds, interrupt = false) => {
          const targetTid = activeThreadId;
          const wasRunning =
            threadDetail?.thread.id === targetTid &&
            (threadDetail.thread.status === 'running' || threadDetail.thread.status === 'queued');
          try {
            const created = await api.sendThreadMessage(targetTid, content, attIds, newOpId(), interrupt);
            if (created?.id) {
              setThreadDetail((prev) => {
                if (!prev || prev.thread.id !== targetTid) return prev;
                if (prev.messages.some((m) => m.id === created.id)) return prev;
                const next: ThreadDetail = { ...prev, messages: [...prev.messages, created] };
                swrCache.setThreadDetail(targetTid, next);
                return next;
              });
            }
            if (interrupt) {
              showToast('已打断当前轮次，正在按新指令执行');
            } else if (wasRunning) {
              showToast('消息已排队，本轮完成后将自动执行');
            }
            void loadThreadDetail(targetTid);
          } catch (err) {
            showToast(err instanceof Error ? err.message : '发送消息失败');
            throw err;
          }
        }}
        onInterruptQueued={async () => {
          await api.cancelThread(activeThreadId, true);
          showToast('已打断当前轮次，立即执行排队消息');
          void loadThreadDetail(activeThreadId);
        }}
        onCancel={async () => {
          await api.cancelThread(activeThreadId);
          void loadThreadDetail(activeThreadId);
        }}
        onRetry={async () => {
          await api.retryThread(activeThreadId);
          void loadThreadDetail(activeThreadId);
        }}
        onResolve={async () => {
          await api.resolveThread(activeThreadId);
          showToast('已标记为已解决');
          if (currentProjectId) void loadProjectDetail(currentProjectId);
          void loadThreadDetail(activeThreadId);
        }}
        onReopen={async () => {
          await api.reopenThread(activeThreadId);
          if (currentProjectId) void loadProjectDetail(currentProjectId);
          void loadThreadDetail(activeThreadId);
        }}
        onVerify={() => void handleVerify(activeThreadId)}
        onRefreshDiff={() => void loadThreadDiff(activeThreadId)}
        onChooseDecision={async (did, oid) => {
          const targetTid = activeThreadId;
          try {
            await api.chooseDecision(did, oid);
            await loadThreadDetail(targetTid);
          } catch (err) {
            showToast(err instanceof Error ? err.message : '提交选择失败');
          }
        }}
        onDecidePermission={async (pid, oid) => {
          const targetTid = activeThreadId;
          try {
            await api.decidePermission(pid, oid);
            await loadThreadDetail(targetTid);
          } catch (err) {
            showToast(err instanceof Error ? err.message : '提交授权失败');
          }
        }}
        onOpenFile={(p) => void handleOpenFile(p)}
        onOpenUrl={handleOpenUrl}
        onOpenArtifact={(a) => void handleOpenArtifact(a)}
        onOpenArtifactById={(id) => void handleOpenArtifactById(id)}
        webPages={projectDetail?.webPages || []}
        onOpenWebPage={handleOpenWebPage}
        onOpenDiffFile={(f: DiffFile) => setViewer({ kind: 'diff', file: f })}
        onOpenImage={(url, name) => setLightboxImage({ url, name })}
        loadingOlder={threadLoadingOlder}
        onLoadOlder={handleLoadOlderThread}
      />
    ) : null;

  const sessionPaneNode = renderSessionPane(false);
  const coordComposerHint = `协调管家：${
    systemStatus?.provider === 'agy'
      ? `Antigravity (${systemStatus.coordinatorModel})`
      : systemStatus?.provider === 'claude'
        ? `Claude Code (${systemStatus.coordinatorModel || 'claude'})`
        : systemStatus?.provider === 'gemini-cli'
          ? 'Gemini CLI (OAuth)'
          : systemStatus?.provider === 'gemini'
            ? `${systemStatus.coordinatorModel} (SDK)`
            : 'Mock'
  } · 默认引擎：${
    systemStatus?.cliEngine === 'claude'
      ? 'claude -p'
      : systemStatus?.cliEngine === 'gemini-cli'
        ? 'gemini --acp'
        : 'agy acp'
  }`;

  const handleSendCoordinatorMessage = async (content: string, attIds: string[]) => {
    if (!currentProject) return;
    const targetPid = currentProject.id;
    setCoordStatus({
      busy: true,
      phase: 'thinking',
      label: '管家正在理解你的需求…',
      since: new Date().toISOString(),
    });
    try {
      const created = await api.sendProjectMessage(targetPid, content, attIds, newOpId());
      if (created?.id) {
        setProjectDetail((prev) => {
          if (!prev || prev.project.id !== targetPid) return prev;
          if (prev.coordinatorMessages.some((m) => m.id === created.id)) return prev;
          const next: ProjectDetail = {
            ...prev,
            coordinatorMessages: [...prev.coordinatorMessages, created],
          };
          swrCache.setProjectDetail(targetPid, next);
          return next;
        });
      }
      void loadProjectDetail(targetPid);
      requestAnimationFrame(() => {
        if (projectBodyRef.current) {
          projectBodyRef.current.scrollTop = projectBodyRef.current.scrollHeight;
        }
      });
    } catch (err) {
      setCoordStatus(null);
      showToast(err instanceof Error ? err.message : '发送消息失败');
      throw err;
    }
  };

  const viewerSourceThread = (() => {
    if (!viewer) return undefined;
    if (viewer.kind === 'artifact' && viewer.artifact.threadId) {
      return threadMap.get(viewer.artifact.threadId);
    }
    let rawName = '';
    if (viewer.kind === 'file') {
      rawName = viewer.path.split(/[/\\]/).pop() || '';
    } else if (viewer.kind === 'url') {
      const seg = viewer.url.split(/[?#]/)[0].split('/').pop() || '';
      try {
        rawName = decodeURIComponent(seg);
      } catch {
        rawName = seg;
      }
    }
    if (!rawName || !projectDetail?.artifacts?.length) return undefined;
    const hit = projectDetail.artifacts.find(
      (a) => a.threadId && a.name.toLowerCase() === rawName.toLowerCase(),
    );
    return hit?.threadId ? threadMap.get(hit.threadId) : undefined;
  })();

  const viewerSidePane =
    activeThreadId && currentProject
      ? renderSessionPane(true)
      : currentProject && projectDetail
        ? (
            <ViewerCoordinatorSidePane
              project={currentProject}
              projectDetail={projectDetail}
              threadMap={threadMap}
              activeThreadId={activeThreadId}
              sourceThread={viewerSourceThread}
              nodes={nodes}
              systemStatus={systemStatus}
              coordStatus={coordStatus}
              coordElapsed={coordElapsed}
              liveCoordText={liveCoordText}
              coordLoadingOlder={coordLoadingOlder}
              composerHint={coordComposerHint}
              enableSlashCommands={!systemStatus || systemStatus.cliEngine === 'agy'}
              readOnly={isReadOnly}
              onLoadOlder={handleLoadOlderCoordinator}
              onSend={handleSendCoordinatorMessage}
              onOpenThread={(id) => openSession(id)}
              onOpenFile={(p) => void handleOpenFile(p)}
              onOpenImage={(url, name) => setLightboxImage({ url, name })}
              onOpenUrl={handleOpenUrl}
              onOpenArtifactById={(id) => void handleOpenArtifactById(id)}
              onVerify={(id) => void handleVerify(id)}
            />
          )
        : null;

  const startSplitDrag =
    (mode: 'center' | 'from-left-edge' | 'from-right-edge') => (e: React.PointerEvent<HTMLDivElement>) => {
      if (e.button !== 0) return;
      const stage = stageRef.current;
      if (!stage) return;
      e.preventDefault();
      const rect = stage.getBoundingClientRect();
      if (rect.width <= 0) return;

      let latestSnap: 'none' | 'coord-only' | 'right-only' = 'none';
      let latestPct = rightWidthPct;
      let moved = false;
      const startX = e.clientX;
      setSplitSnapHint('none');

      splitDragCleanupRef.current?.();

      const prevCursor = document.body.style.cursor;
      const prevUserSelect = document.body.style.userSelect;
      document.body.style.cursor = 'col-resize';
      document.body.style.userSelect = 'none';

      const onMove = (ev: PointerEvent) => {
        if (Math.abs(ev.clientX - startX) > 4) {
          moved = true;
        }
        const leftPx = ev.clientX - rect.left;
        const rightPx = rect.right - ev.clientX;
        const rawPct = (rightPx / rect.width) * 100;

        if (rightPx < 220 || rawPct < 18) {
          latestSnap = 'coord-only';
          setSplitSnapHint('coord-only');
        } else if (leftPx < 220 || rawPct > 82) {
          latestSnap = 'right-only';
          setSplitSnapHint('right-only');
        } else {
          latestSnap = 'none';
          latestPct = Math.round(Math.min(78, Math.max(22, rawPct)) * 10) / 10;
          setSplitSnapHint('none');
          if (mode === 'from-left-edge') {
            setSessionExpanded(false);
            setRightOpen(true);
          } else if (mode === 'from-right-edge') {
            setRightOpen(true);
            setSessionExpanded(false);
          }
          setRightWidthPct(latestPct);
        }
      };

      const cleanup = () => {
        window.removeEventListener('pointermove', onMove);
        window.removeEventListener('pointerup', onUp);
        window.removeEventListener('pointercancel', onUp);
        document.body.style.cursor = prevCursor;
        document.body.style.userSelect = prevUserSelect;
        if (splitDragCleanupRef.current === cleanup) {
          splitDragCleanupRef.current = null;
        }
      };

      const onUp = () => {
        cleanup();
        setSplitSnapHint(null);
        if (!moved) return;

        if (latestSnap === 'coord-only') {
          setSessionExpanded(false);
          setRightOpen(false);
        } else if (latestSnap === 'right-only') {
          setRightOpen(true);
          setSessionExpanded(true);
        } else {
          setRightOpen(true);
          setSessionExpanded(false);
          localStorage.setItem('agu.rightSplitPct', String(latestPct));
        }
      };

      splitDragCleanupRef.current = cleanup;
      window.addEventListener('pointermove', onMove);
      window.addEventListener('pointerup', onUp);
      window.addEventListener('pointercancel', onUp);
    };

  const resetSplitWidth = () => {
    setRightWidthPct(44);
    setRightOpen(true);
    setSessionExpanded(false);
    localStorage.setItem('agu.rightSplitPct', '44');
  };

  const rightPanelNode =
    currentProject && projectDetail ? (
      <RightWorkbenchPanel
        project={currentProject}
        threads={projectDetail.threads}
        pulse={projectDetail.pulse}
        artifacts={projectDetail.artifacts || []}
        webPages={projectDetail.webPages || []}
        studioOverview={studioOverview}
        nodes={nodes}
        systemStatus={systemStatus}
        models={models}
        activeThreadId={activeThreadId}
        activeTab={rightTab}
        expanded={sessionExpanded}
        contextRefreshTick={contextRefreshTick}
        readOnly={isReadOnly}
        isAdmin={isAdmin}
        onTabChange={(tab) => {
          setRightTab(tab);
          setRightOpen(true);
          if (tab === 'context') {
            setSessionExpanded(false);
          }
        }}
        onSelectProject={(pid) => setCurrentProjectId(pid)}
        onOpenStudioGlobalMemory={() => {
          setCurrentProjectId('prj_studio_hq');
          window.setTimeout(() => {
            setRightTab('context');
            setRightOpen(true);
          }, 0);
        }}
        onSelectThread={(id) => openSession(id)}
        onThreadCreated={(th) => {
          void loadProjectDetail(currentProject.id);
          openSession(th.id);
        }}
        onPrefetchThread={(id) => swrCache.prefetchThread(id)}
        onBackToList={closeSession}
        onToggleExpand={() => setSessionExpanded((v) => !v)}
        onCollapse={() => {
          setSessionExpanded(false);
          setRightOpen(false);
        }}
        onOpenArtifact={(a) => void handleOpenArtifact(a)}
        onOpenWebPage={handleOpenWebPage}
        onOpenFile={(p) => void handleOpenFile(p)}
        onOpenMemory={(path, edit) => void handleOpenMemory(path, Boolean(edit))}
        onOpenMemoryIndex={handleOpenMemoryIndex}
        onProjectSaved={(p) => {
          void loadProjects();
          void loadProjectDetail(p.id);
          void loadStudio();
        }}
        onOpenNodeSettings={() => openSettings('nodes')}
        onOpenProjectRoots={() => openSettings('general')}
        onToast={showToast}
        sessionPane={sessionPaneNode}
      />
    ) : null;

  return (
    <div className="h-full w-full flex bg-[#0c0f13] text-[#e6eaf0] overflow-hidden">
      <Sidebar
        projects={projects}
        currentProject={currentProject}
        studioOverview={studioOverview}
        nodes={nodes}
        connected={connected}
        systemStatus={systemStatus}
        authStatus={authStatus}
        mobileOpen={mobileNavOpen}
        onCloseMobile={() => setMobileNavOpen(false)}
        onSelectProject={(id) => setCurrentProjectId(id)}
        onPrefetchProject={(id) => swrCache.prefetchProject(id)}
        onNewProject={() => setModal('new-project')}
        onDeleteProject={(p) => void handleDeleteProject(p)}
        onOpenLibrary={() => setModal('library')}
        onOpenSettings={(tab) => openSettings(tab || 'engine')}
        onOpenTeam={() => setModal('team')}
        soundEnabled={soundEnabled}
        onOpenSound={() => setModal('sound')}
      />

      <main ref={stageRef} className="flex-1 min-w-0 min-h-0 flex relative overflow-hidden">
        {splitSnapHint && splitSnapHint !== 'none' && (
          <div className="pointer-events-none hidden lg:flex fixed top-3 left-1/2 -translate-x-1/2 z-50 px-3 py-1.5 rounded-full bg-[#12161c]/95 border border-[#7aa7f7]/60 text-[12px] text-[#e6eaf0] shadow-lg">
            {splitSnapHint === 'coord-only' ? '松开仅显示协调器' : '松开仅显示右侧会话'}
          </div>
        )}
        {!currentProject ? (
          <div className="flex-1 flex flex-col">
            <header className="h-[54px] px-4 border-b border-[#232a34] flex items-center justify-between lg:hidden">
              <button
                type="button"
                onClick={() => setMobileNavOpen(true)}
                className="w-8 h-8 rounded-[6px] flex items-center justify-center text-[#98a2b3] hover:bg-[#171c23]"
              >
                <Menu className="w-5 h-5" />
              </button>
              <span className="text-[13.5px] font-semibold">AGU</span>
              {isAdmin ? (
                <button
                  type="button"
                  onClick={() => openSettings('engine')}
                  className="w-8 h-8 rounded-[6px] flex items-center justify-center text-[#98a2b3] hover:bg-[#171c23]"
                >
                  <Settings className="w-4 h-4" />
                </button>
              ) : (
                <span className="w-8 h-8" />
              )}
            </header>
            <div className="flex-1 flex items-center justify-center p-6">
              <div className="text-center max-w-md space-y-4">
                <h2 className="text-[16px] font-medium text-[#98a2b3]">
                  {isAdmin ? '还没有项目' : '暂未分配可访问的项目'}
                </h2>
                <p className="text-[13px] text-[#8b95a6]">
                  {isAdmin
                    ? '创建一个项目，指向你要让它工作的本地目录即可开始协作。'
                    : '请联系管理员在「账号与权限」中为你授予至少一个项目的访问权限。'}
                </p>
                {isAdmin && (
                  <div className="flex items-center justify-center gap-2.5 pt-1">
                    <button
                      type="button"
                      onClick={() => setModal('new-project')}
                      className="px-4 py-2 rounded-[7px] text-[12.5px] font-semibold bg-[#7aa7f7] hover:brightness-105 text-[#07101c] cursor-pointer"
                    >
                      新建项目
                    </button>
                    <button
                      type="button"
                      onClick={() => openSettings('engine')}
                      className="px-3.5 py-2 rounded-[7px] text-[12.5px] bg-[#171c23] border border-[#232a34] hover:border-[#8b95a6] text-[#e6eaf0] cursor-pointer"
                    >
                      引擎与节点设置
                    </button>
                  </div>
                )}
              </div>
            </div>
          </div>
        ) : rightPanelNode && sessionExpanded ? (
          /* Expanded Full-Stage RightWorkbenchPanel (drag from left edge or click ↙ 分屏 to restore) */
          <>
            <div
              onPointerDown={startSplitDrag('from-left-edge')}
              onDoubleClick={resetSplitWidth}
              title="向右拖动恢复协调器分屏（双击还原）"
              className="hidden lg:flex w-[7px] h-full shrink-0 cursor-col-resize items-center justify-center group bg-[#0c0f13] hover:bg-[#7aa7f7]/15 transition-colors select-none"
            >
              <div className="w-[2px] h-10 rounded-full bg-[#2b3442] group-hover:bg-[#7aa7f7] transition-colors" />
            </div>
            <div className="flex-1 min-w-0 h-full flex">{rightPanelNode}</div>
          </>
        ) : (
          /* Claude-Projects 3-Column Stage: Left Projects Sidebar + Center Butler Chat + Right Persistent 讨论串/上下文 Panel */
          <>
            <section className="flex-1 min-w-0 lg:min-w-[240px] h-full flex flex-col min-h-0">
              {/* 54px Project Butler Header */}
              <header className="h-[54px] shrink-0 flex items-center gap-2.5 px-4 sm:px-[22px] border-b border-[#232a34] bg-[#0c0f13]">
                <button
                  type="button"
                  onClick={() => setMobileNavOpen(true)}
                  className="lg:hidden w-8 h-8 rounded-[6px] flex items-center justify-center text-[#98a2b3] hover:bg-[#171c23] shrink-0"
                >
                  <Menu className="w-5 h-5" />
                </button>
                <div className="text-[14px] font-semibold text-[#e6eaf0] shrink-0">
                  {currentProject.name}
                </div>
                {isReadOnly && (
                  <span className="text-[10.5px] px-2 py-0.5 rounded-full border border-[#232a34] bg-[#12161c] text-[#98a2b3] shrink-0">
                    只读
                  </span>
                )}
                <div className="text-[11.5px] text-[#8b95a6] truncate hidden sm:block">
                  {currentProject.goal || currentProject.root}
                </div>
                <div className="ml-auto flex items-center gap-1.5 text-[11.5px] text-[#8b95a6] shrink-0">
                  {coordStatus?.busy ? (
                    <span className="hidden sm:inline-flex items-center gap-1.5 mr-1 text-[#7aa7f7]">
                      <Loader2 className="w-3 h-3 animate-spin" />
                      <span>{coordStatus.phase === 'reporting' ? '整理汇报中' : '管家思考中'}</span>
                    </span>
                  ) : (
                    <span className="hidden sm:inline mr-1">
                      {activeThreadsCount > 0 ? `${activeThreadsCount} 个进行中` : '空闲'}
                    </span>
                  )}
                  <button
                    type="button"
                    onClick={handlePreviewProject}
                    title="预览项目网页 (index.html)"
                    className="w-[26px] h-[26px] rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23] cursor-pointer"
                  >
                    <Play className="w-3.5 h-3.5" />
                  </button>
                  {isAdmin && (
                    <button
                      type="button"
                      onClick={() => openSettings('engine')}
                      title="引擎、节点、模型与项目设置"
                      className="w-[26px] h-[26px] rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23] cursor-pointer"
                    >
                      <Settings className="w-3.5 h-3.5" />
                    </button>
                  )}
                  <button
                    type="button"
                    onClick={() => setRightOpen(true)}
                    title="打开右侧讨论串与上下文面板"
                    className={`${
                      rightOpen ? 'lg:hidden' : ''
                    } h-[28px] px-2 rounded-[6px] text-[12px] text-[#98a2b3] hover:text-[#e6eaf0] bg-[#171c23] border border-[#232a34] inline-flex items-center gap-1.5 cursor-pointer`}
                  >
                    <PanelRightOpen className="w-3.5 h-3.5 text-[#7aa7f7]" />
                    <span>讨论串</span>
                    {activeThreadsCount > 0 && (
                      <span className="min-w-[16px] h-[16px] px-1 rounded-full text-[10px] font-semibold bg-[#7aa7f7] text-[#07101c] inline-flex items-center justify-center">
                        {activeThreadsCount}
                      </span>
                    )}
                  </button>
                </div>
              </header>

              {/* Butler Coordinator Narrative Stream */}
              <div className="relative flex-1 min-h-0 flex flex-col">
                <div
                  ref={projectBodyRef}
                  onScroll={(e) => {
                    const el = e.currentTarget;
                    const distBottom = el.scrollHeight - el.scrollTop - el.clientHeight;
                    setShowCoordScrollDown(distBottom > 240);
                    if (
                      el.scrollTop < 120 &&
                      projectDetail?.coordinatorHasMore &&
                      !coordLoadingOlder
                    ) {
                      void handleLoadOlderCoordinator();
                    }
                  }}
                  className="flex-1 overflow-y-auto px-4 sm:px-[26px] pt-5 pb-10 min-h-0"
                >
                  <div className="max-w-[700px] mx-auto">
                    {projectDetail.coordinatorHasMore && (
                      <div className="mb-4 flex justify-center">
                        <button
                          type="button"
                          disabled={coordLoadingOlder}
                          onClick={() => void handleLoadOlderCoordinator()}
                          className="inline-flex items-center gap-1.5 px-3 py-1 rounded-full text-[11.5px] text-[#8b95a6] hover:text-[#e6eaf0] bg-[#12161c] border border-[#232a34] cursor-pointer disabled:opacity-60"
                        >
                          {coordLoadingOlder ? (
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
                  {projectDetail.coordinatorMessages.length === 0 ? (
                    <div className="pt-1 pb-6 space-y-5">
                      <p className="text-[13.5px] text-[#8b95a6] leading-[1.7]">
                        {isReadOnly
                          ? '该项目尚未产生协调对话记录。你可以点击右侧「讨论串」或「上下文」浏览已有记录、文档与网页预览。'
                          : currentProject.kind === 'studio' || currentProject.id === 'prj_studio_hq'
                            ? '这里是工作室总控（Studio HQ）。你可以让我一眼盘点全部游戏进度、克隆已有项目底座初始化新游戏，或提炼/维护供全工作室共享的全局公共记忆。'
                            : `直接告诉我你想做什么。我会像贴身管家一样把具体开发与调研安排给右侧的 ${defaultEngineBase} 讨论串（也可指定任意在线远程节点与引擎），做完或需要你拍板时第一时间在这里向你汇报；点击任意讨论串名字即可在右侧查看细节。`}
                      </p>
                      {!isReadOnly && (
                        <div className="flex flex-wrap gap-2">
                          {(currentProject.kind === 'studio' || currentProject.id === 'prj_studio_hq'
                            ? [
                                '帮我盘点一下当前所有游戏项目的最新进展和待处理事项',
                                '把某个现有项目的踩坑经验提炼成工作室全局公共记忆',
                                '我想基于旧游戏底座复制初始化一个新项目，先聊聊方案',
                              ]
                            : [
                                '看一下本地情况',
                                '梳理一下这个仓库的整体架构和核心入口',
                                '帮我做界面选择方案（演示决定卡）',
                              ]
                          ).map((prompt) => (
                            <button
                              key={prompt}
                              type="button"
                              onClick={() => {
                                void handleSendCoordinatorMessage(prompt, []).catch(() => {});
                              }}
                              className="px-3 py-1.5 rounded-[8px] text-[12px] text-[#98a2b3] hover:text-[#e6eaf0] bg-[#12161c] hover:bg-[#171c23] border border-[#232a34] transition-colors cursor-pointer"
                            >
                              {prompt}
                            </button>
                          ))}
                        </div>
                      )}
                    </div>
                  ) : (
                    projectDetail.coordinatorMessages.map((m) => {
                      const atts = parseJSONSafe<Attachment[]>(m.attachments, []);
                      if (m.role === 'user') {
                        return (
                          <div key={m.id} className="group my-[18px] flex flex-col items-end">
                            {m.authorName && (
                              <div className="text-[10.5px] text-[#8b95a6] mb-1 pr-1">{m.authorName}</div>
                            )}
                            {atts.length > 0 && (
                              <AttachmentList
                                attachments={atts}
                                onOpenImage={(url, name) => setLightboxImage({ url, name })}
                                align="end"
                              />
                            )}
                            {m.body.trim() && (
                              <>
                                <div className="bg-[#171c23] border border-[#232a34] rounded-[12px] px-3.5 py-2.5 max-w-[82%] text-[14px] leading-[1.65] text-[#e6eaf0] whitespace-pre-wrap break-words">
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
                      if (m.kind === 'dispatch') {
                        const refs = parseJSONSafe<string[]>(m.refs, []);
                        const tid = refs[0];
                        return (
                          <div key={m.id}>
                            <DispatchSessionCard
                              thread={tid ? threadMap.get(tid) : undefined}
                              pulse={tid ? projectDetail.pulse[tid] : undefined}
                              note={m.body}
                              active={Boolean(tid && activeThreadId === tid)}
                              readOnly={isReadOnly}
                              threads={projectDetail.threads}
                              artifacts={projectDetail.artifacts}
                              nodes={nodes}
                              systemStatus={systemStatus}
                              project={currentProject}
                              onOpen={(id) => openSession(id)}
                              onOpenFile={(p) => void handleOpenFile(p)}
                              onOpenUrl={handleOpenUrl}
                              onOpenArtifactById={(id) => void handleOpenArtifactById(id)}
                              onVerify={(id) => void handleVerify(id)}
                            />
                          </div>
                        );
                      }
                      if (m.role === 'system') {
                        return (
                          <div
                            key={m.id}
                            className="my-3 text-[12px] text-[#8b95a6] px-3 py-2 rounded-[8px] bg-[#12161c] border border-[#232a34]"
                          >
                            {m.body}
                          </div>
                        );
                      }
                      return (
                        <div key={m.id} className="my-[18px]">
                          <Markdown
                            content={m.body}
                            projectId={currentProject.id}
                            threads={projectDetail.threads}
                            artifacts={projectDetail.artifacts}
                            onOpenThread={(id) => openSession(id)}
                            onOpenFile={(p) => void handleOpenFile(p)}
                            onOpenImage={(url, name) => setLightboxImage({ url, name })}
                            onOpenUrl={handleOpenUrl}
                            onOpenArtifactById={(id) => void handleOpenArtifactById(id)}
                          />
                          {m.body.trim() && (
                            <div className="mt-1.5 flex items-center gap-1">
                              <CopyButton text={m.body} label="复制" title="复制完整 Markdown 内容" />
                            </div>
                          )}
                        </div>
                      );
                    })
                  )}

                  {/* Live streaming butler report prose */}
                  {liveCoordText && (
                    <div className="my-[18px]">
                      <Markdown
                        content={liveCoordText}
                        live={true}
                        projectId={currentProject.id}
                        threads={projectDetail.threads}
                        artifacts={projectDetail.artifacts}
                        onOpenThread={(id) => openSession(id)}
                        onOpenFile={(p) => void handleOpenFile(p)}
                        onOpenImage={(url, name) => setLightboxImage({ url, name })}
                        onOpenUrl={handleOpenUrl}
                        onOpenArtifactById={(id) => void handleOpenArtifactById(id)}
                      />
                    </div>
                  )}

                  {/* Live butler working indicator with spinner & ticking elapsed timer */}
                  {coordStatus?.busy && (
                    <div className="my-4 flex items-center gap-2.5 px-3 py-2 rounded-[9px] border border-[#232a34] bg-[#12161c]/80 text-[12.5px] text-[#98a2b3]">
                      <Loader2 className="w-3.5 h-3.5 text-[#7aa7f7] animate-spin shrink-0" />
                      <span className="text-[#e6eaf0] truncate">
                        {liveCoordText
                          ? '管家正在输出进展汇报…'
                          : coordStatus.label || '管家正在思考与安排…'}
                      </span>
                      {coordElapsed && (
                        <span className="ml-auto text-[11.5px] text-[#8b95a6] tabular-nums shrink-0">
                          {coordElapsed}
                        </span>
                      )}
                    </div>
                  )}
                  </div>
                </div>

                {showCoordScrollDown && (
                  <button
                    type="button"
                    title="回到底部"
                    onClick={() => {
                      const el = projectBodyRef.current;
                      if (el) el.scrollTo({ top: el.scrollHeight, behavior: 'smooth' });
                    }}
                    className="absolute bottom-3 left-1/2 -translate-x-1/2 z-10 w-8 h-8 rounded-full bg-[#171c23] hover:bg-[#1e2630] border border-[#2f3a48] text-[#e6eaf0] shadow-lg flex items-center justify-center cursor-pointer"
                  >
                    <ArrowDown className="w-4 h-4" />
                  </button>
                )}
              </div>

              {/* Project Butler Composer (hidden for read-only Viewers) */}
              {isReadOnly ? (
                <div className="shrink-0 px-4 py-2.5 border-t border-[#232a34] bg-[#0c0f13] text-center text-[12px] text-[#8b95a6]">
                  当前账号对该项目为只读权限（Viewer），可浏览全部对话、文档与网页预览
                </div>
              ) : (
                <Composer
                  projectId={currentProject.id}
                  draftKey={`coord:${currentProject.id}`}
                  placeholder={
                    currentProject.kind === 'studio' || currentProject.id === 'prj_studio_hq'
                      ? '盘点全部项目进度、克隆/新建游戏项目，或维护全局公共记忆…'
                      : !systemStatus || systemStatus.cliEngine === 'agy'
                        ? '跟管家交代任务、输入 /goal 彻底跑完或安排下一步…'
                        : '跟管家交代任务、追问进度或安排下一步…'
                  }
                  hint={coordComposerHint}
                  enableSlashCommands={!systemStatus || systemStatus.cliEngine === 'agy'}
                  onSend={handleSendCoordinatorMessage}
                />
              )}
            </section>

            {/* Persistent Right Workbench Panel: 讨论串 / 上下文 / 会话详情 */}
            {rightPanelNode && rightOpen ? (
              <>
                <div
                  onPointerDown={startSplitDrag('center')}
                  onDoubleClick={resetSplitWidth}
                  title="左右拖动调整宽度，拖到边缘自动全屏（双击还原）"
                  className={`hidden lg:flex w-[7px] -mx-[3px] z-20 h-full shrink-0 cursor-col-resize items-center justify-center group select-none transition-colors ${
                    splitSnapHint !== null ? 'bg-[#7aa7f7]/20' : 'hover:bg-[#7aa7f7]/15'
                  }`}
                >
                  <div
                    className={`w-[2px] rounded-full transition-all ${
                      splitSnapHint !== null
                        ? 'h-16 bg-[#7aa7f7]'
                        : 'h-9 bg-transparent group-hover:bg-[#7aa7f7]'
                    }`}
                  />
                </div>
                <div
                  style={{ width: `${rightWidthPct}%` }}
                  className="hidden lg:flex min-w-[240px] h-full shrink-0"
                >
                  {rightPanelNode}
                </div>
                <div className="fixed inset-0 z-40 lg:hidden flex justify-end">
                  <div className="fixed inset-0 bg-[#030508]/60" onClick={() => setRightOpen(false)} />
                  <div className="relative z-10 w-full max-w-[560px] h-full flex">
                    {rightPanelNode}
                  </div>
                </div>
              </>
            ) : rightPanelNode && !rightOpen ? (
              <div
                onPointerDown={startSplitDrag('from-right-edge')}
                onDoubleClick={resetSplitWidth}
                title="向左拖动展开右侧会话面板（双击还原）"
                className="hidden lg:flex w-[7px] h-full shrink-0 cursor-col-resize items-center justify-center group bg-[#0c0f13] border-l border-[#232a34] hover:bg-[#7aa7f7]/15 transition-colors select-none"
              >
                <div className="w-[2px] h-10 rounded-full bg-[#2b3442] group-hover:bg-[#7aa7f7] transition-colors" />
              </div>
            ) : null}
          </>
        )}
      </main>

      {/* Modals */}
      {modal === 'new-project' && isAdmin && (
        <ProjectModal
          nodes={nodes}
          onClose={() => setModal(null)}
          onSaved={(p) => {
            showToast(`已创建项目「${p.name}」`);
            void loadProjects(p.id);
          }}
          onRootsSaved={handleProjectRootsSaved}
        />
      )}
      {modal === 'library' && currentProject && (
        <LibraryModal
          project={currentProject}
          webPages={projectDetail?.webPages || []}
          onClose={() => setModal(null)}
          onOpenArtifact={(a) => void handleOpenArtifact(a)}
          onOpenWebPage={handleOpenWebPage}
          onOpenDoc={(path) => void handleOpenFile(path)}
        />
      )}
      {modal === 'settings' && isAdmin && (
        <SettingsModal
          project={currentProject}
          initialTab={settingsTab}
          initialStatus={systemStatus ?? null}
          initialModels={models}
          nodes={nodes}
          onModelsLoaded={persistModels}
          onNodesChanged={(next) => setNodes(sortNodes(next))}
          onClose={() => setModal(null)}
          onUpdated={() => {
            void refreshSystem();
            void loadNodes();
            void refreshAuth();
            if (activeThreadId) void loadThreadDetail(activeThreadId);
          }}
          onProjectSaved={(p) => {
            void loadProjects();
            void loadProjectDetail(p.id);
          }}
          onProjectRootsSaved={handleProjectRootsSaved}
          onDeleteProject={(p) => void handleDeleteProject(p)}
          onOpenMemory={(path, edit) => void handleOpenMemory(path, Boolean(edit))}
          onOpenMemoryIndex={handleOpenMemoryIndex}
        />
      )}
      {modal === 'team' && authStatus && (
        <TeamModal
          authStatus={authStatus}
          projects={projects}
          onClose={() => setModal(null)}
          onAuthChanged={async () => {
            await refreshAuth();
          }}
          onToast={showToast}
        />
      )}
      {modal === 'sound' && (
        <SoundModal
          onClose={() => setModal(null)}
          onChange={(s) => setSoundEnabled(s.enabled)}
        />
      )}
      {viewer && (
        <ViewerModal
          state={viewer}
          projectId={currentProject?.id}
          threadId={activeThreadId || undefined}
          contextTitle={activeThread ? activeThread.title : currentProject?.name}
          contextMessages={
            activeThread && threadDetail
              ? threadDetail.messages
              : projectDetail?.coordinatorMessages || []
          }
          artifacts={projectDetail?.artifacts || []}
          sidePane={viewerSidePane}
          readOnly={isReadOnly}
          suppressEsc={Boolean(lightboxImage)}
          onOpenFile={(p) => void handleOpenFile(p)}
          onOpenImage={(url, name) => setLightboxImage({ url, name })}
          onOpenUrl={handleOpenUrl}
          onOpenThread={(id) => openSession(id)}
          onOpenArtifactById={(id) => void handleOpenArtifactById(id)}
          onSaveMemory={handleSaveMemory}
          onClose={() => setViewer(null)}
        />
      )}
      <ImageLightbox image={lightboxImage} onClose={() => setLightboxImage(null)} />

      {/* v1 toast */}
      {toast && (
        <div className="fixed bottom-6 left-1/2 -translate-x-1/2 z-[60] px-4 py-2 rounded-[9px] bg-[#222a35] border border-[#2f3a48] text-[13px] text-[#e7ebf1] shadow-[0_8px_30px_rgba(0,0,0,0.35)]">
          {toast}
        </div>
      )}
    </div>
  );
}
