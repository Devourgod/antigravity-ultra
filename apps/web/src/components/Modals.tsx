import { useEffect, useRef, useState } from 'react';
import {
  AlertCircle,
  BookOpen,
  Brain,
  CheckCircle2,
  Download,
  ExternalLink,
  FileText,
  Globe,
  Layers,
  List,
  Loader2,
  Pencil,
  Pin,
  PinOff,
  Plus,
  RefreshCw,
  Save,
  ScrollText,
  Server,
  Shield,
  SlidersHorizontal,
  Sparkles,
  Terminal,
  Trash2,
  X,
} from 'lucide-react';
import type {
  Artifact,
  DiffFile,
  DocInfo,
  Memory,
  MemoryChange,
  MemoryStats,
  Message,
  ModelOption,
  NodeInfo,
  Project,
  ProjectWebPage,
  Settings,
  SystemStatus,
} from '../types';
import { api, withToken } from '../api';
import { getModelsForTarget } from '../nodes';
import { Markdown } from './Markdown';
import { NodesSettingsPane, ProjectNodeRootsEditor } from './NodesSettingsPane';
import { PromptSettingsPane } from './PromptSettingsPane';

function ModalFrame({
  title,
  subtitle,
  wide,
  onClose,
  children,
}: {
  title: string;
  subtitle?: string;
  wide?: boolean;
  onClose: () => void;
  children: React.ReactNode;
}) {
  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4 sm:p-8">
      <div className="fixed inset-0 bg-[#030508]/72 backdrop-blur-[3px]" onClick={onClose} />
      <div
        className={`relative z-10 w-full ${
          wide ? 'max-w-[960px]' : 'max-w-[560px]'
        } max-h-[86vh] flex flex-col rounded-[14px] bg-[#12161c] border border-[#232a34] shadow-2xl shadow-black/70 overflow-hidden`}
      >
        <div className="px-[18px] py-3.5 border-b border-[#232a34] flex items-center justify-between gap-3 shrink-0">
          <div className="min-w-0">
            <h2 className="text-[13.5px] font-semibold text-[#e6eaf0] truncate">{title}</h2>
            {subtitle && <p className="text-[11.5px] text-[#8b95a6] mt-0.5 truncate">{subtitle}</p>}
          </div>
          <button
            type="button"
            onClick={onClose}
            className="w-7 h-7 rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23] cursor-pointer shrink-0"
          >
            <X className="w-4 h-4" />
          </button>
        </div>
        <div className="flex-1 overflow-y-auto p-[18px] min-h-0">{children}</div>
      </div>
    </div>
  );
}

export function ProjectModal({
  project,
  nodes,
  onClose,
  onSaved,
  onRootsSaved,
}: {
  project?: Project;
  nodes?: NodeInfo[];
  onClose: () => void;
  onSaved: (p: Project) => void;
  onRootsSaved?: (projectId: string, roots: Record<string, string>) => void;
}) {
  const [name, setName] = useState(project?.name || '');
  const [root, setRoot] = useState(project?.root || '');
  const [goal, setGoal] = useState(project?.goal || '');
  const [instructions, setInstructions] = useState(project?.instructions || '');
  const [draftRoots, setDraftRoots] = useState<Record<string, string>>(project?.nodeRoots || {});
  const [err, setErr] = useState('');
  const [saving, setSaving] = useState(false);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setErr('');
    setSaving(true);
    try {
      const saved = project
        ? await api.updateProject(project.id, { name, goal, instructions })
        : await api.createProject({ name, root, goal, instructions });
      if (project) {
        const baseline = project.nodeRoots || {};
        const dirtyEntries = Object.entries(draftRoots).filter(
          ([nid, path]) => (path || '').trim() !== (baseline[nid] || '').trim(),
        );
        let latestRoots: Record<string, string> | null = null;
        for (const [nid, path] of dirtyEntries) {
          latestRoots = await api.setProjectNodeRoot(project.id, nid, (path || '').trim());
        }
        if (latestRoots) {
          onRootsSaved?.(project.id, latestRoots);
        }
      }
      onSaved(saved);
      onClose();
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : '保存失败');
    } finally {
      setSaving(false);
    }
  };

  return (
    <ModalFrame
      title={project ? '编辑项目设置' : '新建项目'}
      subtitle={project ? project.root : '指向本机目录或 Git 仓库，即可开始协作'}
      onClose={onClose}
    >
      <form onSubmit={(e) => void submit(e)} className="space-y-3.5">
        <div>
          <label className="block text-[12px] text-[#98a2b3] mb-1.5">名称</label>
          <input
            required
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder="例如：AGU"
            className="w-full px-3 py-2 rounded-[8px] bg-[#0c0f13] border border-[#232a34] focus:border-[#7aa7f7]/50 outline-none text-[13.5px] text-[#e6eaf0]"
          />
        </div>
        {!project && (
          <div>
            <label className="block text-[12px] text-[#98a2b3] mb-1.5">目录（本机绝对路径）</label>
            <input
              required
              value={root}
              onChange={(e) => setRoot(e.target.value)}
              placeholder="例如：D:\Projects\my-app 或 /path/to/repo"
              className="w-full px-3 py-2 rounded-[8px] bg-[#0c0f13] border border-[#232a34] focus:border-[#7aa7f7]/50 outline-none text-[13px] font-mono text-[#e6eaf0]"
            />
          </div>
        )}
        <div>
          <label className="block text-[12px] text-[#98a2b3] mb-1.5">目标（可选）</label>
          <input
            value={goal}
            onChange={(e) => setGoal(e.target.value)}
            placeholder="这个项目要达成什么"
            className="w-full px-3 py-2 rounded-[8px] bg-[#0c0f13] border border-[#232a34] focus:border-[#7aa7f7]/50 outline-none text-[13.5px] text-[#e6eaf0]"
          />
        </div>
        <div>
          <label className="block text-[12px] text-[#98a2b3] mb-1.5">项目指令 / 约定（可选）</label>
          <textarea
            rows={4}
            value={instructions}
            onChange={(e) => setInstructions(e.target.value)}
            placeholder="类似 CLAUDE.md：每个新会话都会读取并遵循的规则…"
            className="w-full px-3 py-2 rounded-[8px] bg-[#0c0f13] border border-[#232a34] focus:border-[#7aa7f7]/50 outline-none text-[13px] text-[#e6eaf0] resize-y"
          />
        </div>
        {project && (
          <div className="pt-3 border-t border-[#232a34]">
            <ProjectNodeRootsEditor
              project={project}
              nodes={nodes}
              draftRoots={draftRoots}
              onDraftChange={setDraftRoots}
              onRootsSaved={onRootsSaved}
            />
          </div>
        )}
        {err && <div className="text-[12px] text-[#ef7a7a]">{err}</div>}
        <div className="flex justify-end gap-2 pt-1">
          <button
            type="button"
            onClick={onClose}
            className="px-3.5 py-1.5 rounded-[7px] text-[12px] bg-[#171c23] border border-[#232a34] hover:border-[#8b95a6] text-[#e6eaf0] cursor-pointer"
          >
            取消
          </button>
          <button
            type="submit"
            disabled={saving}
            className="px-3.5 py-1.5 rounded-[7px] text-[12px] font-semibold bg-[#7aa7f7] hover:brightness-105 text-[#07101c] disabled:opacity-50 inline-flex items-center gap-1.5 cursor-pointer"
          >
            {saving && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
            {project ? '保存' : '创建'}
          </button>
        </div>
      </form>
    </ModalFrame>
  );
}

/* v1 Left-Nav Settings Modal combining Engine/Models + Project General + Project Memory */
const SETTINGS_CACHE_KEY = 'agu.settings.cache.v1';

export type SettingsTab = 'engine' | 'nodes' | 'prompts' | 'general' | 'memory';

export function SettingsModal({
  project,
  initialTab = 'engine',
  initialStatus = null,
  initialModels = [],
  nodes = [],
  onClose,
  onUpdated,
  onNodesChanged,
  onModelsLoaded,
  onProjectSaved,
  onProjectRootsSaved,
  onDeleteProject,
  onOpenMemory,
  onOpenMemoryIndex,
}: {
  project?: Project;
  initialTab?: SettingsTab;
  initialStatus?: SystemStatus | null;
  initialModels?: ModelOption[];
  nodes?: NodeInfo[];
  onClose: () => void;
  onUpdated: () => void;
  onNodesChanged?: (nodes: NodeInfo[]) => void;
  onModelsLoaded?: (models: ModelOption[]) => void;
  onProjectSaved?: (p: Project) => void;
  onProjectRootsSaved?: (projectId: string, roots: Record<string, string>) => void;
  onDeleteProject?: (p: Project) => void;
  onOpenMemory?: (path: string, edit?: boolean) => void;
  onOpenMemoryIndex?: (memories: Memory[]) => void;
}) {
  const [tab, setTab] = useState<SettingsTab>(() =>
    !project && (initialTab === 'general' || initialTab === 'memory') ? 'engine' : initialTab,
  );
  const [status, setStatus] = useState<SystemStatus | null>(initialStatus);
  const [settings, setSettings] = useState<Settings | null>(() => {
    try {
      const raw = localStorage.getItem(SETTINGS_CACHE_KEY);
      return raw ? (JSON.parse(raw) as Settings) : null;
    } catch {
      return null;
    }
  });
  const [models, setModels] = useState<ModelOption[]>(initialModels);
  const [modelsLoading, setModelsLoading] = useState(initialModels.length === 0);
  const [apiKeyInput, setApiKeyInput] = useState('');
  const [saving, setSaving] = useState(false);
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');

  // Project fields (v1 General + Instructions + Memories)
  const [projName, setProjName] = useState(project?.name || '');
  const [projGoal, setProjGoal] = useState(project?.goal || '');
  const [projInstr, setProjInstr] = useState(project?.instructions || '');
  const [instrStatus, setInstrStatus] = useState('');
  const instrTimerRef = useRef<number | null>(null);
  const consolidateTimerRef = useRef<number | null>(null);
  const mountedRef = useRef(true);
  const activeProjectIdRef = useRef(project?.id || '');
  activeProjectIdRef.current = project?.id || '';
  const onModelsLoadedRef = useRef(onModelsLoaded);
  onModelsLoadedRef.current = onModelsLoaded;
  const [memories, setMemories] = useState<Memory[]>([]);
  const [consolidating, setConsolidating] = useState(false);

  const generalDirty = Boolean(
    project && (projName !== project.name || projGoal !== (project.goal || '')),
  );

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      if (instrTimerRef.current) window.clearTimeout(instrTimerRef.current);
      if (consolidateTimerRef.current) window.clearTimeout(consolidateTimerRef.current);
    };
  }, []);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => {
      window.removeEventListener('keydown', onKey);
    };
  }, [onClose]);

  const handleInstructionsChange = (val: string) => {
    const clipped = val.length > 16000 ? val.slice(0, 16000) : val;
    setProjInstr(clipped);
    if (!project) return;
    const targetPid = project.id;
    setInstrStatus('自动保存中…');
    if (instrTimerRef.current) window.clearTimeout(instrTimerRef.current);
    instrTimerRef.current = window.setTimeout(async () => {
      try {
        const saved = await api.updateProject(targetPid, { instructions: clipped });
        onProjectSaved?.(saved);
        if (mountedRef.current && activeProjectIdRef.current === targetPid) {
          setInstrStatus('已自动保存');
        }
      } catch {
        if (mountedRef.current && activeProjectIdRef.current === targetPid) {
          setInstrStatus('自动保存失败，请点击保存');
        }
      }
    }, 800);
  };

  // Progressive stale-while-revalidate loading: fetch global settings/status/models once on mount
  // so background project SSE refreshes never wipe unsaved engine or prompt edits.
  useEffect(() => {
    let active = true;
    void api
      .getSettings()
      .then((cfg) => {
        if (!active) return;
        setSettings(cfg);
        try {
          localStorage.setItem(SETTINGS_CACHE_KEY, JSON.stringify(cfg));
        } catch {
          // ignore
        }
      })
      .catch(() => {});
    void api
      .systemStatus()
      .then((st) => {
        if (active) setStatus(st);
      })
      .catch(() => {});
    setModelsLoading(true);
    void api
      .systemModels()
      .then((ms) => {
        if (!active) return;
        setModels(ms);
        onModelsLoadedRef.current?.(ms);
      })
      .catch(() => {})
      .finally(() => {
        if (active) setModelsLoading(false);
      });
    return () => {
      active = false;
    };
  }, []);

  useEffect(() => {
    if (!project?.id) {
      setMemories([]);
      return;
    }
    let active = true;
    const targetPid = project.id;
    void api
      .listMemories(targetPid)
      .then((list) => {
        if (active) setMemories(list);
      })
      .catch(() => {});
    return () => {
      active = false;
    };
  }, [project?.id]);

  const refreshModelsLive = async () => {
    setModelsLoading(true);
    try {
      const ms = await api.systemModels(true);
      setModels(ms);
      onModelsLoaded?.(ms);
    } catch {
      // keep existing models
    } finally {
      setModelsLoading(false);
    }
  };

  const saveEngine = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!settings) return;
    setSaving(true);
    setMsg('');
    setErr('');
    try {
      const { defaultPrompts: _d, prompts: _p, ...engineFields } = settings;
      const payload: Partial<Settings> & { apiKey?: string } = { ...engineFields };
      if (apiKeyInput.trim()) payload.apiKey = apiKeyInput.trim();
      const updated = await api.patchSettings(payload);
      setSettings(updated);
      try {
        localStorage.setItem(SETTINGS_CACHE_KEY, JSON.stringify(updated));
      } catch {
        // ignore
      }
      setApiKeyInput('');
      setStatus(await api.systemStatus());
      setMsg('引擎与模型设置已保存并热生效。');
      onUpdated();
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : '保存失败');
    } finally {
      setSaving(false);
    }
  };

  const saveProject = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!project) return;
    setSaving(true);
    setMsg('');
    setErr('');
    try {
      const saved = await api.updateProject(project.id, {
        name: projName.trim() || project.name,
        goal: projGoal,
        instructions: projInstr,
      });
      onProjectSaved?.(saved);
      setMsg('项目设置已保存。');
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : '保存失败');
    } finally {
      setSaving(false);
    }
  };

  const navItems: Array<{ id: SettingsTab; label: string; icon: typeof Sparkles; badge?: string }> = [
    { id: 'engine', label: '引擎与模型', icon: Sparkles },
    {
      id: 'nodes',
      label: '节点管理',
      icon: Server,
      badge:
        nodes.length > 0
          ? `${nodes.filter((n) => n.isLocal || n.online).length}/${nodes.length}`
          : undefined,
    },
    { id: 'prompts', label: '系统提示词', icon: ScrollText },
    ...(project
      ? [
          { id: 'general' as const, label: '项目通用', icon: SlidersHorizontal },
          { id: 'memory' as const, label: '指令与记忆', icon: Brain },
        ]
      : []),
  ];

  const claudeDetected =
    status?.claudeAvailable ??
    Boolean(status?.engines?.find((e) => e.engine === 'claude')?.available);
  const claudePath =
    status?.claudeResolvedPath ||
    status?.engines?.find((e) => e.engine === 'claude')?.resolvedPath;
  const codexDetected =
    status?.codexAvailable ??
    Boolean(status?.engines?.find((e) => e.engine === 'codex')?.available);
  const codexPath =
    status?.codexResolvedPath ||
    status?.engines?.find((e) => e.engine === 'codex')?.resolvedPath;
  const executorModels = settings
    ? getModelsForTarget(nodes, 'local', settings.cliEngine, models, status ?? undefined)
    : models;
  const providerModels = settings
    ? (() => {
        const specific = getModelsForTarget(nodes, 'local', settings.provider, models, status ?? undefined);
        return specific.length > 0 ? specific : models;
      })()
    : models;

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4 sm:p-8">
      <div className="fixed inset-0 bg-[#030508]/72 backdrop-blur-[3px]" onClick={onClose} />
      <div className="relative z-10 w-full max-w-[940px] max-h-[86vh] flex flex-col rounded-[14px] bg-[#12161c] border border-[#232a34] shadow-2xl shadow-black/70 overflow-hidden">
        <div className="px-[18px] py-3.5 border-b border-[#232a34] flex items-center justify-between shrink-0">
          <h2 className="text-[13.5px] font-semibold text-[#e6eaf0]">设置</h2>
          <button
            type="button"
            onClick={onClose}
            className="w-7 h-7 rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23] cursor-pointer"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        <div className="flex-1 min-h-0 flex flex-col md:flex-row">
          {/* v1 Left settings nav */}
          <nav className="md:w-[190px] shrink-0 border-b md:border-b-0 md:border-r border-[#232a34] p-2 flex md:flex-col gap-1 overflow-x-auto bg-[#12161c]">
            {navItems.map((it) => {
              const Icon = it.icon;
              return (
                <button
                  key={it.id}
                  type="button"
                  onClick={() => {
                    setTab(it.id);
                    setMsg('');
                    setErr('');
                  }}
                  className={`flex items-center gap-2 px-3 py-2 rounded-[7px] text-[13px] border whitespace-nowrap transition-colors cursor-pointer ${
                    tab === it.id
                      ? 'bg-[#171c23] text-[#e6eaf0] border-[#232a34]'
                      : 'border-transparent text-[#98a2b3] hover:bg-[#171c23]/60 hover:text-[#e6eaf0]'
                  }`}
                >
                  <Icon className="w-3.5 h-3.5 text-[#7aa7f7] shrink-0" />
                  <span className="flex-1 text-left">{it.label}</span>
                  {it.badge && (
                    <span className="text-[10px] px-1.5 py-0.5 rounded-full bg-[#0c0f13] border border-[#232a34] text-[#98a2b3] tabular-nums">
                      {it.badge}
                    </span>
                  )}
                </button>
              );
            })}
          </nav>

          {/* Right settings pane */}
          <div className="flex-1 overflow-y-auto p-5 sm:p-6 min-w-0 bg-[#0c0f13]">
            {tab === 'engine' && (
              !settings ? (
                <div className="py-12 flex justify-center text-[#8b95a6]">
                  <Loader2 className="w-5 h-5 animate-spin" />
                </div>
              ) : (
                <form onSubmit={(e) => void saveEngine(e)} className="max-w-[640px] space-y-5">
                    <div className="flex items-start justify-between gap-2">
                      <div>
                        <h3 className="text-[15px] font-semibold text-[#e6eaf0]">引擎、模型与订阅</h3>
                        <p className="text-[12.5px] text-[#98a2b3] mt-1">
                          支持 Antigravity CLI (agy)、Claude Code CLI (claude)、Codex CLI (codex)、Gemini CLI 或 API Key SDK，单会话也可随时切换不同节点与引擎。
                        </p>
                      </div>
                      <button
                        type="button"
                        disabled={modelsLoading}
                        onClick={() => void refreshModelsLive()}
                        title="重新拉取最新可用模型列表"
                        className="shrink-0 h-[28px] px-2.5 rounded-[7px] text-[11.5px] border border-[#232a34] bg-[#12161c] hover:border-[#7aa7f7]/50 text-[#98a2b3] hover:text-[#e6eaf0] inline-flex items-center gap-1.5 cursor-pointer disabled:opacity-60"
                      >
                        <RefreshCw className={`w-3 h-3 ${modelsLoading ? 'animate-spin text-[#7aa7f7]' : ''}`} />
                        <span>{modelsLoading ? '同步模型…' : '刷新模型'}</span>
                      </button>
                    </div>

                  <div className="grid sm:grid-cols-2 lg:grid-cols-4 gap-2.5">
                    <div
                      title={status?.agyResolvedPath || ''}
                      className="rounded-[9px] p-3 bg-[#12161c] border border-[#232a34] flex items-start gap-2.5"
                    >
                      {!status ? (
                        <Loader2 className="w-4 h-4 text-[#8b95a6] animate-spin mt-0.5 shrink-0" />
                      ) : status.agyAvailable ? (
                        <CheckCircle2 className="w-4 h-4 text-[#58c08d] mt-0.5 shrink-0" />
                      ) : (
                        <AlertCircle className="w-4 h-4 text-[#e2b04a] mt-0.5 shrink-0" />
                      )}
                      <div className="text-[12px] min-w-0">
                        <div className="font-medium text-[#e6eaf0]">Antigravity (agy)</div>
                        <div className="text-[#8b95a6] mt-0.5 truncate">
                          {!status
                            ? '检测中…'
                            : status.agyAvailable
                              ? '已就绪 · 反重力订阅'
                              : '未检测到 agy'}
                        </div>
                      </div>
                    </div>
                    <div
                      title={claudePath || ''}
                      className="rounded-[9px] p-3 bg-[#12161c] border border-[#232a34] flex items-start gap-2.5"
                    >
                      {!status ? (
                        <Loader2 className="w-4 h-4 text-[#8b95a6] animate-spin mt-0.5 shrink-0" />
                      ) : claudeDetected ? (
                        <CheckCircle2 className="w-4 h-4 text-[#58c08d] mt-0.5 shrink-0" />
                      ) : (
                        <AlertCircle className="w-4 h-4 text-[#e2b04a] mt-0.5 shrink-0" />
                      )}
                      <div className="text-[12px] min-w-0">
                        <div className="font-medium text-[#e6eaf0]">Claude Code (claude)</div>
                        <div className="text-[#8b95a6] mt-0.5 truncate">
                          {!status
                            ? '检测中…'
                            : claudeDetected
                              ? '已就绪 · Claude CLI'
                              : '未检测到 claude'}
                        </div>
                      </div>
                    </div>
                    <div
                      title={codexPath || ''}
                      className="rounded-[9px] p-3 bg-[#12161c] border border-[#232a34] flex items-start gap-2.5"
                    >
                      {!status ? (
                        <Loader2 className="w-4 h-4 text-[#8b95a6] animate-spin mt-0.5 shrink-0" />
                      ) : codexDetected ? (
                        <CheckCircle2 className="w-4 h-4 text-[#58c08d] mt-0.5 shrink-0" />
                      ) : (
                        <AlertCircle className="w-4 h-4 text-[#e2b04a] mt-0.5 shrink-0" />
                      )}
                      <div className="text-[12px] min-w-0">
                        <div className="font-medium text-[#e6eaf0]">Codex CLI (codex)</div>
                        <div className="text-[#8b95a6] mt-0.5 truncate">
                          {!status
                            ? '检测中…'
                            : codexDetected
                              ? '已就绪 · Codex 订阅'
                              : '未检测到 codex'}
                        </div>
                      </div>
                    </div>
                    <div
                      title={status?.cliResolvedPath || ''}
                      className="rounded-[9px] p-3 bg-[#12161c] border border-[#232a34] flex items-start gap-2.5"
                    >
                      {!status ? (
                        <Loader2 className="w-4 h-4 text-[#8b95a6] animate-spin mt-0.5 shrink-0" />
                      ) : status.cliAvailable ? (
                        <Terminal className="w-4 h-4 text-[#58c08d] mt-0.5 shrink-0" />
                      ) : (
                        <AlertCircle className="w-4 h-4 text-[#ef7a7a] mt-0.5 shrink-0" />
                      )}
                      <div className="text-[12px] min-w-0">
                        <div className="font-medium text-[#e6eaf0]">Gemini CLI (gemini)</div>
                        <div className="text-[#8b95a6] mt-0.5 truncate">
                          {!status
                            ? '检测中…'
                            : status.cliAvailable
                              ? status.oauthConfigured
                                ? '已就绪 · Google OAuth'
                                : '已安装 · 需运行登录'
                              : '未安装 gemini-cli'}
                        </div>
                      </div>
                    </div>
                  </div>

                  <div className="grid sm:grid-cols-2 gap-3">
                    <div>
                      <label className="block text-[12px] text-[#98a2b3] mb-1.5">协调与编排引擎</label>
                      <select
                        value={settings.provider}
                        onChange={(e) =>
                          setSettings({
                            ...settings,
                            provider: e.target.value as Settings['provider'],
                          })
                        }
                        className="w-full px-2.5 py-2 rounded-[8px] bg-[#12161c] border border-[#232a34] text-[12.5px] text-[#e6eaf0] outline-none truncate"
                      >
                        <option value="agy">Antigravity CLI (agy · 推荐)</option>
                        <option value="claude">Claude Code CLI (claude)</option>
                        <option value="codex">Codex CLI (codex)</option>
                        <option value="gemini-cli">Gemini CLI (Google OAuth 订阅)</option>
                        <option value="gemini">Gemini Go SDK (API Key)</option>
                        <option value="mock">Mock (本地演示)</option>
                      </select>
                    </div>
                    <div>
                      <label className="block text-[12px] text-[#98a2b3] mb-1.5">本机默认会话引擎</label>
                      <select
                        value={settings.cliEngine}
                        onChange={(e) =>
                          setSettings({
                            ...settings,
                            cliEngine: e.target.value as Settings['cliEngine'],
                          })
                        }
                        className="w-full px-2.5 py-2 rounded-[8px] bg-[#12161c] border border-[#232a34] text-[12.5px] text-[#e6eaf0] outline-none truncate"
                      >
                        <option value="agy">Antigravity ACP (agy acp · 推荐)</option>
                        <option value="claude">Claude Code CLI (claude -p)</option>
                        <option value="codex">Codex CLI (codex exec)</option>
                        <option value="gemini-cli">Gemini CLI ACP (gemini --acp)</option>
                      </select>
                    </div>
                  </div>

                  <div className="grid sm:grid-cols-3 gap-3">
                    <div>
                      <label className="block text-[12px] text-[#98a2b3] mb-1.5">协调器模型</label>
                      <select
                        value={settings.coordinatorModel}
                        onChange={(e) => setSettings({ ...settings, coordinatorModel: e.target.value })}
                        className="w-full px-2.5 py-2 rounded-[8px] bg-[#12161c] border border-[#232a34] text-[12px] font-mono text-[#e6eaf0] outline-none truncate"
                      >
                        {!providerModels.some((m) => m.id === settings.coordinatorModel) && settings.coordinatorModel && (
                          <option value={settings.coordinatorModel}>{settings.coordinatorModel}</option>
                        )}
                        {providerModels.map((m) => (
                          <option key={m.id} value={m.id}>
                            {m.name}
                          </option>
                        ))}
                      </select>
                    </div>
                    <div>
                      <label className="block text-[12px] text-[#98a2b3] mb-1.5">记忆整理模型</label>
                      <select
                        value={settings.curatorModel}
                        onChange={(e) => setSettings({ ...settings, curatorModel: e.target.value })}
                        className="w-full px-2.5 py-2 rounded-[8px] bg-[#12161c] border border-[#232a34] text-[12px] font-mono text-[#e6eaf0] outline-none truncate"
                      >
                        {!providerModels.some((m) => m.id === settings.curatorModel) && settings.curatorModel && (
                          <option value={settings.curatorModel}>{settings.curatorModel}</option>
                        )}
                        {providerModels.map((m) => (
                          <option key={m.id} value={m.id}>
                            {m.name}
                          </option>
                        ))}
                      </select>
                    </div>
                    <div>
                      <label className="block text-[12px] text-[#98a2b3] mb-1.5">执行器模型</label>
                      <select
                        value={settings.cliModel}
                        onChange={(e) => setSettings({ ...settings, cliModel: e.target.value })}
                        className="w-full px-2.5 py-2 rounded-[8px] bg-[#12161c] border border-[#232a34] text-[12px] font-mono text-[#e6eaf0] outline-none truncate"
                      >
                        <option value="">引擎默认</option>
                        {!executorModels.some((m) => m.id === settings.cliModel) && settings.cliModel && (
                          <option value={settings.cliModel}>{settings.cliModel}</option>
                        )}
                        {executorModels.map((m) => (
                          <option key={m.id} value={m.id}>
                            {m.name}
                          </option>
                        ))}
                      </select>
                    </div>
                  </div>

                  {(settings.provider === 'gemini' || settings.cliEngine === 'gemini-cli') && (
                    <div className="grid sm:grid-cols-2 gap-3">
                      <div>
                        <label className="block text-[12px] text-[#98a2b3] mb-1.5">Gemini CLI 认证方式</label>
                        <select
                          value={settings.cliAuthMode}
                          onChange={(e) =>
                            setSettings({ ...settings, cliAuthMode: e.target.value as 'oauth' | 'apikey' })
                          }
                          className="w-full px-2.5 py-2 rounded-[8px] bg-[#12161c] border border-[#232a34] text-[12px] text-[#e6eaf0] outline-none"
                        >
                          <option value="oauth">Google OAuth 订阅额度</option>
                          <option value="apikey">GEMINI_API_KEY 计费</option>
                        </select>
                      </div>
                      <div>
                        <label className="block text-[12px] text-[#98a2b3] mb-1.5">
                          GEMINI_API_KEY {settings.apiKeyConfigured && <span className="text-[#58c08d]">(已保存)</span>}
                        </label>
                        <input
                          type="password"
                          value={apiKeyInput}
                          onChange={(e) => setApiKeyInput(e.target.value)}
                          placeholder={settings.apiKeyConfigured ? '留空保持不变' : '仅 API Key 模式需要'}
                          className="w-full px-2.5 py-2 rounded-[8px] bg-[#12161c] border border-[#232a34] text-[12px] font-mono text-[#e6eaf0] outline-none"
                        />
                      </div>
                    </div>
                  )}

                  <div>
                    <label className="block text-[12px] text-[#98a2b3] mb-2 flex items-center gap-1.5">
                      <Shield className="w-3.5 h-3.5 text-[#7aa7f7]" /> ACP 权限审批策略
                    </label>
                    <div className="grid sm:grid-cols-2 gap-2">
                      {[
                        { id: 'smart' as const, name: '智能（推荐）', desc: '工作区读写放行，高危命令弹授权卡' },
                        { id: 'auto' as const, name: '自动放行', desc: '除受保护路径外全部自动批准（含 git push）' },
                        { id: 'yolo' as const, name: '完全允许', desc: '工作会话所有操作无条件自动放行，不再弹窗' },
                        { id: 'ask' as const, name: '严格询问', desc: '所有写文件与终端命令均需确认' },
                      ].map((p) => (
                        <button
                          key={p.id}
                          type="button"
                          onClick={() => setSettings({ ...settings, permissionPolicy: p.id })}
                          className={`p-3 rounded-[9px] border text-left transition-colors cursor-pointer ${
                            settings.permissionPolicy === p.id
                              ? 'bg-[#7aa7f7]/12 border-[#7aa7f7]/50 text-[#e6eaf0]'
                              : 'bg-[#12161c] border-[#232a34] text-[#98a2b3] hover:border-[#8b95a6]'
                          }`}
                        >
                          <div className="text-[12.5px] font-semibold">{p.name}</div>
                          <div className="text-[11px] text-[#8b95a6] mt-1 leading-relaxed">{p.desc}</div>
                        </button>
                      ))}
                    </div>
                  </div>

                  <div className="rounded-[10px] border border-[#232a34] bg-[#12161c] px-3.5 py-3 flex items-center justify-between gap-4">
                    <div className="min-w-0">
                      <div className="text-[12.5px] font-medium text-[#e6eaf0]">显示执行过程详情（活动日志）</div>
                      <div className="text-[11px] text-[#8b95a6] mt-0.5 leading-relaxed">
                        关闭时隐藏会话内的“执行过程”工具步骤条，且不再记录或实时推送工具调用与思考流，可大幅节省公网带宽（默认关闭，需要排查问题时随时开启）。
                      </div>
                    </div>
                    <button
                      type="button"
                      role="switch"
                      aria-checked={Boolean(settings.showActivityTrace)}
                      onClick={() =>
                        setSettings({ ...settings, showActivityTrace: !settings.showActivityTrace })
                      }
                      className={`relative w-10 h-5 rounded-full transition-colors shrink-0 cursor-pointer ${
                        settings.showActivityTrace ? 'bg-[#7aa7f7]' : 'bg-[#2a3340]'
                      }`}
                    >
                      <span
                        className={`absolute top-0.5 left-0.5 w-4 h-4 rounded-full bg-white transition-transform ${
                          settings.showActivityTrace ? 'translate-x-5' : 'translate-x-0'
                        }`}
                      />
                    </button>
                  </div>

                  <div>
                    <label className="block text-[12px] text-[#98a2b3] mb-1.5 flex items-center gap-1.5">
                      <Globe className="w-3.5 h-3.5 text-[#7aa7f7]" /> 公网预览独立域名（可选）
                    </label>
                    <input
                      value={settings.previewOrigin || ''}
                      onChange={(e) => setSettings({ ...settings, previewOrigin: e.target.value })}
                      placeholder="留空默认复用当前域名（单端口 HTTPS 隧道开箱即用）；可选填如 https://preview.example.com"
                      className="w-full px-3 py-2 rounded-[8px] bg-[#12161c] border border-[#232a34] focus:border-[#7aa7f7]/50 text-[12px] font-mono text-[#e6eaf0] outline-none"
                    />
                    <p className="text-[11px] text-[#8b95a6] mt-1">
                      单域名公网转发（Cloudflare Tunnel / frp+Caddy）无需填写即可直接预览网页；仅在需要独立子域名隔离 localStorage 时填写。
                    </p>
                  </div>

                  {msg && <div className="text-[12px] text-[#58c08d]">{msg}</div>}
                  {err && <div className="text-[12px] text-[#ef7a7a]">{err}</div>}
                  <div className="flex justify-end gap-2 pt-1">
                    <button
                      type="submit"
                      disabled={saving}
                      className="px-4 py-1.5 rounded-[7px] text-[12px] font-semibold bg-[#7aa7f7] hover:brightness-105 text-[#07101c] disabled:opacity-50 inline-flex items-center gap-1.5 cursor-pointer"
                    >
                      {saving && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
                      保存设置
                    </button>
                  </div>
                </form>
              )
            )}

            {tab === 'nodes' && (
              <NodesSettingsPane
                initialNodes={nodes}
                onNodesChanged={(nextNodes) => {
                  onNodesChanged?.(nextNodes);
                  onUpdated();
                }}
              />
            )}

            {tab === 'prompts' && (
              <PromptSettingsPane
                settings={settings}
                onSettingsUpdated={(updated) => {
                  setSettings(updated);
                  try {
                    localStorage.setItem(SETTINGS_CACHE_KEY, JSON.stringify(updated));
                  } catch {
                    // ignore
                  }
                  onUpdated();
                }}
              />
            )}

            {tab === 'general' && project && (
              <div className="max-w-[640px] space-y-6">
                <form onSubmit={(e) => void saveProject(e)} className="space-y-4">
                  <div>
                    <h3 className="text-[15px] font-semibold text-[#e6eaf0]">通用</h3>
                    <p className="text-[12.5px] text-[#98a2b3] mt-1">项目基础信息，保存后写入项目记录。</p>
                  </div>
                  <div>
                    <label className="block text-[12px] text-[#98a2b3] mb-1.5">项目名称</label>
                    <input
                      value={projName}
                      onChange={(e) => setProjName(e.target.value)}
                      className="w-full px-3 py-2 rounded-[8px] bg-[#12161c] border border-[#232a34] text-[13px] text-[#e6eaf0] outline-none"
                    />
                  </div>
                  <div>
                    <label className="block text-[12px] text-[#98a2b3] mb-1.5">目标说明</label>
                    <textarea
                      rows={3}
                      value={projGoal}
                      onChange={(e) => setProjGoal(e.target.value)}
                      className="w-full px-3 py-2 rounded-[8px] bg-[#12161c] border border-[#232a34] text-[13px] text-[#e6eaf0] outline-none"
                    />
                  </div>
                  <div>
                    <label className="block text-[12px] text-[#98a2b3] mb-1.5">项目目录</label>
                    <div className="px-3 py-2 rounded-[8px] bg-[#12161c] border border-[#232a34] text-[12.5px] font-mono text-[#98a2b3] break-all">
                      {project.root}
                    </div>
                  </div>
                  {msg && <div className="text-[12px] text-[#58c08d]">{msg}</div>}
                  {err && <div className="text-[12px] text-[#ef7a7a]">{err}</div>}
                  <div className="flex justify-end items-center gap-3">
                    {generalDirty && <span className="text-[11.5px] text-[#e2b04a]">有未保存更改</span>}
                    <button
                      type="submit"
                      disabled={saving}
                      className={`px-4 py-1.5 rounded-[7px] text-[12px] font-semibold bg-[#7aa7f7] hover:brightness-105 text-[#07101c] cursor-pointer ${
                        generalDirty ? 'ring-2 ring-[#e2b04a] ring-offset-1 ring-offset-[#0c0f13]' : ''
                      }`}
                    >
                      保存
                    </button>
                  </div>
                </form>

                {project.kind !== 'studio' && project.id !== 'prj_studio_hq' && (
                  <div className="pt-5 border-t border-[#232a34]">
                    <ProjectNodeRootsEditor
                      project={project}
                      nodes={nodes}
                      onRootsSaved={onProjectRootsSaved}
                      onGoToNodesTab={() => setTab('nodes')}
                    />
                  </div>
                )}

                {onDeleteProject && (
                  <div className="pt-5 border-t border-[#232a34] flex items-center justify-between gap-4">
                    <div className="min-w-0">
                      <div className="text-[13px] font-semibold text-[#ef7a7a]">删除项目</div>
                      <p className="text-[12px] text-[#8b95a6] mt-0.5 leading-relaxed">
                        仅移除工作台内的会话、成果与记忆记录，不会删除本地目录（{project.root}）中的文件。
                      </p>
                    </div>
                    <button
                      type="button"
                      onClick={() => onDeleteProject(project)}
                      className="px-3.5 py-1.5 rounded-[7px] text-[12px] font-medium border border-[#ef7a7a]/40 bg-[#ef7a7a]/10 hover:bg-[#ef7a7a]/20 text-[#ef7a7a] inline-flex items-center gap-1.5 shrink-0 cursor-pointer"
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                      <span>删除项目</span>
                    </button>
                  </div>
                )}
              </div>
            )}

            {tab === 'memory' && project && (
              <div className="max-w-[640px] space-y-5">
                <form onSubmit={(e) => void saveProject(e)} className="space-y-2.5">
                  <div>
                    <h3 className="text-[15px] font-semibold text-[#e6eaf0]">项目指令</h3>
                    <p className="text-[12px] text-[#8b95a6] mt-0.5">
                      类似 CLAUDE.md：由您编写的指令和规则，每个新会话都会读取并遵循。
                    </p>
                  </div>
                  <textarea
                    rows={5}
                    value={projInstr}
                    onChange={(e) => handleInstructionsChange(e.target.value)}
                    placeholder="代码规范、分支策略、测试命令、UI 风格约束…"
                    className="w-full px-3 py-2.5 rounded-[9px] bg-[#12161c] border border-[#232a34] focus:border-[#7aa7f7]/50 text-[13px] text-[#e6eaf0] outline-none resize-y"
                  />
                  <div className="flex items-center justify-between">
                    <span className="text-[11px] text-[#8b95a6] tabular-nums">
                      {projInstr.length.toLocaleString()} / 16,000
                      {instrStatus ? <span className="ml-2 text-[#58c08d]">· {instrStatus}</span> : null}
                    </span>
                    <button
                      type="submit"
                      disabled={saving}
                      className="px-3.5 py-1.5 rounded-[7px] text-[12px] font-semibold bg-[#7aa7f7] hover:brightness-105 text-[#07101c] cursor-pointer"
                    >
                      保存指令
                    </button>
                  </div>
                  {msg && <div className="text-[12px] text-[#58c08d]">{msg}</div>}
                </form>

                <div className="pt-4 border-t border-[#232a34] space-y-2.5">
                  <div className="flex items-center justify-between">
                    <div>
                      <h4 className="text-[13px] font-semibold text-[#e6eaf0]">项目记忆 ({memories.length})</h4>
                      <p className="text-[12px] text-[#8b95a6]">会话执行与协调器沉淀的长期规则与偏好。</p>
                    </div>
                    <button
                      type="button"
                      disabled={consolidating}
                      onClick={async () => {
                        const targetPid = project.id;
                        setConsolidating(true);
                        try {
                          await api.consolidateMemory(targetPid);
                          if (consolidateTimerRef.current) window.clearTimeout(consolidateTimerRef.current);
                          consolidateTimerRef.current = window.setTimeout(() => {
                            if (!mountedRef.current || activeProjectIdRef.current !== targetPid) return;
                            void api
                              .listMemories(targetPid)
                              .then((list) => {
                                if (mountedRef.current && activeProjectIdRef.current === targetPid) {
                                  setMemories(list);
                                }
                              })
                              .catch(() => {});
                          }, 1500);
                        } catch (ex) {
                          if (mountedRef.current) {
                            setErr(ex instanceof Error ? ex.message : '整理记忆失败');
                          }
                        } finally {
                          if (mountedRef.current) setConsolidating(false);
                        }
                      }}
                      className="px-3 py-1.5 rounded-[7px] text-[12px] bg-[#171c23] border border-[#232a34] hover:border-[#7aa7f7]/50 text-[#e6eaf0] inline-flex items-center gap-1.5 cursor-pointer"
                    >
                      {consolidating ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Sparkles className="w-3.5 h-3.5 text-[#7aa7f7]" />}
                      整理记忆
                    </button>
                  </div>

                  {/* v1 MEMORY.md aggregate index row */}
                  {memories.length > 0 && onOpenMemoryIndex && (
                    <button
                      type="button"
                      onClick={() => {
                        onOpenMemoryIndex(memories);
                        onClose();
                      }}
                      className="w-full text-left flex items-center gap-2.5 px-3 py-2 rounded-[9px] bg-[#12161c] border border-[#232a34] hover:border-[#7aa7f7]/50 transition-colors cursor-pointer"
                    >
                      <BookOpen className="w-3.5 h-3.5 text-[#7aa7f7] shrink-0" />
                      <div className="min-w-0 flex-1">
                        <div className="text-[12.5px] font-medium text-[#e6eaf0]">MEMORY.md</div>
                        <div className="text-[11px] text-[#8b95a6] truncate">
                          {memories
                            .slice(0, 3)
                            .map((m) => m.summary || m.title || m.path)
                            .filter(Boolean)
                            .join(' · ') || '项目自动记忆聚合总览'}
                        </div>
                      </div>
                    </button>
                  )}

                  {memories.length === 0 ? (
                    <div className="text-[12px] text-[#8b95a6] py-3">还没有自动记忆条目</div>
                  ) : (
                    <div className="space-y-1.5">
                      {memories.map((m) => (
                        <div
                          key={m.id}
                          onClick={() => {
                            if (onOpenMemory) {
                              onOpenMemory(m.path);
                              onClose();
                            }
                          }}
                          className="flex items-center gap-2.5 px-3 py-2 rounded-[9px] bg-[#12161c] border border-[#232a34] hover:border-[#7aa7f7]/50 transition-colors cursor-pointer"
                        >
                          {m.pinned ? (
                            <Pin className="w-3.5 h-3.5 text-[#e2b04a] shrink-0" />
                          ) : (
                            <FileText className="w-3.5 h-3.5 text-[#8b95a6] shrink-0" />
                          )}
                          <div className="min-w-0 flex-1">
                            <div className="text-[12.5px] text-[#e6eaf0] truncate">{m.title || m.path}</div>
                            <div className="text-[11px] text-[#8b95a6] truncate">{m.summary || m.path}</div>
                          </div>
                          {onOpenMemory && (
                            <button
                              type="button"
                              onClick={(e) => {
                                e.stopPropagation();
                                onOpenMemory(m.path, true);
                                onClose();
                              }}
                              title="编辑该记忆"
                              className="w-7 h-7 rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#7aa7f7] hover:bg-[#171c23] shrink-0 cursor-pointer"
                            >
                              <Pencil className="w-3.5 h-3.5" />
                            </button>
                          )}
                          <button
                            type="button"
                            onClick={async (e) => {
                              e.stopPropagation();
                              if (!window.confirm(`删除记忆「${m.title || m.path}」？`)) return;
                              const targetPid = project.id;
                              try {
                                await api.deleteMemory(targetPid, m.path);
                                if (mountedRef.current && activeProjectIdRef.current === targetPid) {
                                  setMemories((prev) => prev.filter((x) => x.path !== m.path));
                                }
                              } catch (ex) {
                                if (mountedRef.current) {
                                  setErr(ex instanceof Error ? ex.message : '删除记忆失败');
                                }
                              }
                            }}
                            title="删除记忆"
                            className="p-1 text-[#8b95a6] hover:text-[#ef7a7a] cursor-pointer"
                          >
                            <Trash2 className="w-3.5 h-3.5" />
                          </button>
                        </div>
                      ))}
                    </div>
                  )}
                </div>
              </div>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}

export function LibraryModal({
  project,
  webPages = [],
  onClose,
  onOpenArtifact,
  onOpenWebPage,
  onOpenDoc,
}: {
  project: Project;
  webPages?: ProjectWebPage[];
  onClose: () => void;
  onOpenArtifact: (art: Artifact) => void;
  onOpenWebPage?: (page: ProjectWebPage) => void;
  onOpenDoc: (path: string) => void;
}) {
  const [tab, setTab] = useState<'docs' | 'artifacts' | 'memory'>('docs');
  const [memories, setMemories] = useState<Memory[]>([]);
  const [memStats, setMemStats] = useState<MemoryStats | null>(null);
  const [changes, setChanges] = useState<MemoryChange[]>([]);
  const [docs, setDocs] = useState<DocInfo[]>([]);
  const [artifacts, setArtifacts] = useState<Artifact[]>([]);
  const [selectedMem, setSelectedMem] = useState<{ memory: Memory; body: string } | null>(null);
  const [adding, setAdding] = useState(false);
  const [newPath, setNewPath] = useState('preferences/');
  const [newTitle, setNewTitle] = useState('');
  const [newBody, setNewBody] = useState('');
  const [newPinned, setNewPinned] = useState(true);

  const mountedRef = useRef(true);
  const activeProjectIdRef = useRef(project.id);
  activeProjectIdRef.current = project.id;

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);

  const loadAll = async (targetPid = project.id) => {
    try {
      const [m, st, c, d, a] = await Promise.all([
        api.listMemories(targetPid),
        api.getMemoryStats(targetPid).catch(() => null),
        api.listMemoryChanges(targetPid),
        api.listDocs(targetPid),
        api.listArtifacts(targetPid),
      ]);
      if (!mountedRef.current || activeProjectIdRef.current !== targetPid) return;
      setMemories(m);
      setMemStats(st);
      setChanges(c);
      setDocs(d);
      setArtifacts(a);
    } catch {
      // ignore transient fetch errors
    }
  };

  useEffect(() => {
    setSelectedMem(null);
    void loadAll(project.id);
  }, [project.id]);

  const handleAddMemory = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!newPath.trim() || !newBody.trim()) return;
    const targetPid = project.id;
    try {
      await api.writeMemory(targetPid, {
        path: newPath.trim(),
        title: newTitle.trim() || newPath.trim(),
        body: newBody,
        pinned: newPinned,
      });
      if (!mountedRef.current || activeProjectIdRef.current !== targetPid) return;
      setAdding(false);
      setNewTitle('');
      setNewBody('');
      await loadAll(targetPid);
    } catch {
      // keep form open on failure
    }
  };

  return (
    <ModalFrame title={`${project.name} · 资料与看板库`} subtitle="项目文档、看板（网页与成果）与项目记忆" wide onClose={onClose}>
      <div className="flex items-center justify-between gap-3 mb-4 flex-wrap">
        <div className="flex items-center gap-1 bg-[#0c0f13] p-1 rounded-[9px] border border-[#232a34]">
          {[
            { id: 'docs' as const, label: '项目文档', icon: BookOpen, count: docs.length },
            { id: 'artifacts' as const, label: '看板', icon: Layers, count: webPages.length + artifacts.length },
            { id: 'memory' as const, label: '项目记忆', icon: Brain, count: memories.length },
          ].map((t) => {
            const Icon = t.icon;
            return (
              <button
                key={t.id}
                type="button"
                onClick={() => setTab(t.id)}
                className={`px-3 py-1.5 rounded-[7px] text-[12px] font-medium flex items-center gap-1.5 transition-colors cursor-pointer ${
                  tab === t.id ? 'bg-[#171c23] text-[#e6eaf0]' : 'text-[#98a2b3] hover:text-[#e6eaf0]'
                }`}
              >
                <Icon className="w-3.5 h-3.5 text-[#7aa7f7]" />
                {t.label}
                <span className="text-[10.5px] font-mono opacity-75">{t.count}</span>
              </button>
            );
          })}
        </div>
        {tab === 'memory' && (
          <button
            type="button"
            onClick={() => setAdding((v) => !v)}
            className="inline-flex items-center gap-1 px-3 py-1.5 rounded-[7px] text-[12px] bg-[#171c23] border border-[#232a34] hover:border-[#8b95a6] text-[#e6eaf0] cursor-pointer"
          >
            <Plus className="w-3.5 h-3.5" /> 新增记忆
          </button>
        )}
      </div>

      {tab === 'docs' && (
        <div className="grid sm:grid-cols-2 gap-2.5">
          {docs.length === 0 ? (
            <div className="col-span-2 p-8 text-center text-[12.5px] text-[#8b95a6]">项目目录下未找到 Markdown 文档</div>
          ) : (
            docs.map((d) => (
              <button
                key={d.path}
                type="button"
                onClick={() => {
                  onOpenDoc(d.path);
                  onClose();
                }}
                className="text-left p-3.5 rounded-[10px] bg-[#0c0f13] hover:bg-[#171c23] border border-[#232a34] hover:border-[#7aa7f7]/50 transition-colors cursor-pointer"
              >
                <div className="flex items-center gap-2">
                  <FileText className="w-4 h-4 text-[#7aa7f7] shrink-0" />
                  <span className="text-[13px] font-semibold text-[#e6eaf0] truncate">{d.title}</span>
                </div>
                <div className="text-[11px] font-mono text-[#8b95a6] mt-1 truncate">{d.path}</div>
                {d.summary && <p className="text-[12px] text-[#98a2b3] mt-1.5 line-clamp-2">{d.summary}</p>}
              </button>
            ))
          )}
        </div>
      )}

      {tab === 'artifacts' && (
        <div className="grid sm:grid-cols-2 gap-2.5">
          {webPages.length === 0 && artifacts.length === 0 ? (
            <div className="col-span-2 p-8 text-center text-[12.5px] text-[#8b95a6]">看板暂无网页或文档</div>
          ) : (
            <>
              {webPages.map((wp) => (
                <button
                  key={`web:${wp.path}`}
                  type="button"
                  onClick={() => {
                    if (onOpenWebPage) onOpenWebPage(wp);
                    else onOpenDoc(wp.path);
                    onClose();
                  }}
                  className="text-left p-3.5 rounded-[10px] bg-[#0c0f13] hover:bg-[#171c23] border border-[#232a34] hover:border-[#58c08d]/55 transition-colors flex items-center gap-3 cursor-pointer"
                >
                  <Globe className="w-4 h-4 text-[#58c08d] shrink-0" />
                  <div className="min-w-0 flex-1">
                    <div className="text-[13px] font-semibold text-[#e6eaf0] truncate">{wp.name}</div>
                    <div className="text-[11px] text-[#8b95a6] truncate mt-0.5">
                      网页 · {wp.title !== wp.name ? wp.title : wp.path}
                    </div>
                  </div>
                  <ExternalLink className="w-3.5 h-3.5 text-[#8b95a6]" />
                </button>
              ))}
              {artifacts.map((a) => (
                <button
                  key={a.id}
                  type="button"
                  onClick={() => {
                    onOpenArtifact(a);
                    onClose();
                  }}
                  className="text-left p-3.5 rounded-[10px] bg-[#0c0f13] hover:bg-[#171c23] border border-[#232a34] hover:border-[#7aa7f7]/50 transition-colors flex items-center gap-3 cursor-pointer"
                >
                  {a.kind === 'html' ? (
                    <Globe className="w-4 h-4 text-[#58c08d] shrink-0" />
                  ) : (
                    <FileText className="w-4 h-4 text-[#7aa7f7] shrink-0" />
                  )}
                  <div className="min-w-0 flex-1">
                    <div className="text-[13px] font-semibold text-[#e6eaf0] truncate">{a.name}</div>
                    <div className="text-[11px] font-mono text-[#8b95a6] uppercase mt-0.5">
                      {a.kind === 'html' ? '网页' : a.kind} · v{a.currentVersion}
                    </div>
                  </div>
                  <ExternalLink className="w-3.5 h-3.5 text-[#8b95a6]" />
                </button>
              ))}
            </>
          )}
        </div>
      )}

      {tab === 'memory' && (
        <div className="space-y-4">
          {memStats && (
            <div className="px-3.5 py-2.5 rounded-[10px] bg-[#0c0f13] border border-[#232a34] space-y-1.5">
              <div className="flex items-center justify-between text-[12px]">
                <span className="font-mono text-[#7aa7f7]">MEMORY.md 索引预算</span>
                <span className="font-mono text-[#8b95a6] tabular-nums">
                  {(memStats.bytes / 1024).toFixed(1)} KB / {Math.round(memStats.budgetBytes / 1024)} KB
                  {memStats.needsCurator && <span className="ml-2 text-[#e2b04a]">· 接近上限，自动整理中</span>}
                </span>
              </div>
              <div className="h-1.5 w-full rounded-full bg-[#12161c] overflow-hidden">
                <div
                  className={`h-full rounded-full ${
                    memStats.bytes >= memStats.budgetBytes * 0.9 || memStats.omittedCount > 0
                      ? 'bg-[#ef7a7a]'
                      : memStats.needsCurator
                        ? 'bg-[#e2b04a]'
                        : 'bg-[#58c08d]'
                  }`}
                  style={{
                    width: `${Math.max(3, Math.min(100, Math.round((memStats.bytes / Math.max(1, memStats.budgetBytes)) * 100)))}%`,
                  }}
                />
              </div>
            </div>
          )}
          {adding && (
            <form onSubmit={(e) => void handleAddMemory(e)} className="rounded-[10px] bg-[#0c0f13] border border-[#232a34] p-4 space-y-3">
              <div className="grid sm:grid-cols-2 gap-3">
                <input
                  required
                  value={newPath}
                  onChange={(e) => setNewPath(e.target.value)}
                  placeholder="路径，如 decisions/ui.md"
                  className="px-3 py-1.5 rounded-[7px] bg-[#12161c] border border-[#232a34] text-[12px] font-mono text-[#e6eaf0] outline-none"
                />
                <input
                  required
                  value={newTitle}
                  onChange={(e) => setNewTitle(e.target.value)}
                  placeholder="标题"
                  className="px-3 py-1.5 rounded-[7px] bg-[#12161c] border border-[#232a34] text-[12px] text-[#e6eaf0] outline-none"
                />
              </div>
              <textarea
                required
                rows={3}
                value={newBody}
                onChange={(e) => setNewBody(e.target.value)}
                placeholder="记忆正文…"
                className="w-full px-3 py-2 rounded-[7px] bg-[#12161c] border border-[#232a34] text-[12.5px] text-[#e6eaf0] outline-none"
              />
              <div className="flex items-center justify-between">
                <label className="inline-flex items-center gap-1.5 text-[12px] text-[#98a2b3] cursor-pointer">
                  <input
                    type="checkbox"
                    checked={newPinned}
                    onChange={(e) => setNewPinned(e.target.checked)}
                    className="accent-[#7aa7f7]"
                  />
                  常驻基准（每轮注入）
                </label>
                <button
                  type="submit"
                  className="px-3.5 py-1.5 rounded-[7px] text-[12px] font-semibold bg-[#7aa7f7] text-[#07101c] cursor-pointer"
                >
                  保存
                </button>
              </div>
            </form>
          )}
          <div className="grid md:grid-cols-2 gap-3">
            <div className="space-y-1.5 max-h-[45vh] overflow-y-auto pr-1">
              {memories.length === 0 ? (
                <div className="p-6 text-center text-[12px] text-[#8b95a6]">暂无项目记忆</div>
              ) : (
                memories.map((m) => (
                  <div
                    key={m.id}
                    onClick={async () => {
                      const targetPid = project.id;
                      try {
                        const res = await api.getMemoryBody(targetPid, m.path);
                        if (!mountedRef.current || activeProjectIdRef.current !== targetPid) return;
                        setSelectedMem({ memory: res.memory, body: res.body });
                      } catch {
                        // ignore failed read
                      }
                    }}
                    className={`p-3 rounded-[9px] border cursor-pointer ${
                      selectedMem?.memory.id === m.id
                        ? 'bg-[#171c23] border-[#7aa7f7]/50'
                        : 'bg-[#0c0f13] border-[#232a34] hover:border-[#8b95a6]/50'
                    }`}
                  >
                    <div className="flex items-center gap-1.5">
                      {m.pinned && <Pin className="w-3 h-3 text-[#e2b04a] shrink-0" />}
                      <span className="text-[12.5px] font-semibold text-[#e6eaf0] truncate flex-1">{m.title}</span>
                      <button
                        type="button"
                        title={m.pinned ? '取消常驻' : '设为常驻'}
                        onClick={async (e) => {
                          e.stopPropagation();
                          const targetPid = project.id;
                          try {
                            await api.setMemoryPinned(targetPid, m.path, !m.pinned);
                            await loadAll(targetPid);
                          } catch {
                            // ignore failed pin toggle
                          }
                        }}
                        className="w-6 h-6 rounded-[5px] flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#1e2630] cursor-pointer"
                      >
                        {m.pinned ? <PinOff className="w-3 h-3 text-[#e2b04a]" /> : <Pin className="w-3 h-3" />}
                      </button>
                      <button
                        type="button"
                        title="删除该记忆"
                        onClick={async (e) => {
                          e.stopPropagation();
                          if (!window.confirm(`确定移除记忆「${m.title || m.path}」吗？`)) return;
                          const targetPid = project.id;
                          try {
                            await api.deleteMemory(targetPid, m.path);
                            if (!mountedRef.current || activeProjectIdRef.current !== targetPid) return;
                            if (selectedMem?.memory.id === m.id) setSelectedMem(null);
                            await loadAll(targetPid);
                          } catch {
                            // ignore failed delete
                          }
                        }}
                        className="w-6 h-6 rounded-[5px] flex items-center justify-center text-[#8b95a6] hover:text-[#ef7a7a] hover:bg-[#ef7a7a]/10 cursor-pointer"
                      >
                        <Trash2 className="w-3 h-3" />
                      </button>
                    </div>
                    <div className="text-[11px] font-mono text-[#8b95a6] mt-0.5 truncate">{m.path}</div>
                  </div>
                ))
              )}
            </div>
            <div className="rounded-[9px] bg-[#0c0f13] border border-[#232a34] p-4 max-h-[45vh] overflow-y-auto">
              {selectedMem ? (
                <>
                  <div className="text-[11px] font-mono text-[#7aa7f7] mb-1">{selectedMem.memory.path}</div>
                  <div className="text-[14px] font-semibold text-[#e6eaf0] mb-3">{selectedMem.memory.title}</div>
                  <Markdown content={selectedMem.body} className="agu-doc-prose" projectId={project.id} />
                </>
              ) : (
                <div className="h-full flex items-center justify-center text-[12px] text-[#8b95a6] py-10">
                  点击左侧记忆条目查看正文
                </div>
              )}
            </div>
          </div>
          {changes.length > 0 && (
            <div className="pt-2 border-t border-[#232a34] space-y-1.5">
              <div className="text-[11.5px] text-[#8b95a6] flex items-center gap-1.5">
                <RefreshCw className="w-3 h-3" /> 最近整理记录
              </div>
              {changes.slice(0, 3).map((c) => (
                <div key={c.id} className="text-[12px] text-[#98a2b3] flex justify-between bg-[#0c0f13] px-3 py-1.5 rounded-[7px]">
                  <span className="truncate">{c.summary}</span>
                  <span className="text-[11px] text-[#8b95a6] font-mono shrink-0 ml-2">
                    {new Date(c.createdAt).toLocaleString()}
                  </span>
                </div>
              ))}
            </div>
          )}
        </div>
      )}
    </ModalFrame>
  );
}

export type ViewerState =
  | { kind: 'artifact'; artifact: Artifact; content: string; mime?: string }
  | {
      kind: 'file';
      path: string;
      body: string;
      previewUrl?: string;
      sources?: Array<{ id: string; title: string; status: string }>;
      noSources?: boolean;
      memoryMeta?: Memory;
      startEditing?: boolean;
    }
  | { kind: 'url'; url: string; title: string; sameOrigin?: boolean }
  | { kind: 'diff'; file: DiffFile }
  | { kind: 'image'; url: string; name: string };

/* Standalone full-screen Image Lightbox layered above ViewerModal so closing an image never closes an open doc */
export function ImageLightbox({
  image,
  onClose,
}: {
  image: { url: string; name: string } | null;
  onClose: () => void;
}) {
  const [imgZoomed, setImgZoomed] = useState(false);
  const [imgFailed, setImgFailed] = useState(false);

  useEffect(() => {
    setImgZoomed(false);
    setImgFailed(false);
  }, [image]);

  useEffect(() => {
    if (!image) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation();
        onClose();
      }
    };
    window.addEventListener('keydown', onKey, true);
    return () => window.removeEventListener('keydown', onKey, true);
  }, [image, onClose]);

  if (!image) return null;

  const isCrossOriginImage = (() => {
    try {
      return new URL(image.url, window.location.origin).origin !== window.location.origin;
    } catch {
      return false;
    }
  })();

  return (
    <div
      className="fixed inset-0 z-[60] flex flex-col bg-[#030508]/92 backdrop-blur-xs"
      onClick={onClose}
    >
      <header
        onClick={(e) => e.stopPropagation()}
        className="h-[50px] shrink-0 flex items-center gap-2.5 px-4 border-b border-[#232a34]/80 bg-[#0c0f13]/95"
      >
        <span className="text-[12.5px] font-medium text-[#e6eaf0] truncate flex-1">{image.name}</span>
        <button
          type="button"
          onClick={() => setImgZoomed((v) => !v)}
          className="px-2.5 py-1 rounded-[6px] text-[11.5px] text-[#98a2b3] hover:text-[#e6eaf0] bg-[#12161c] border border-[#232a34] cursor-pointer"
        >
          {imgZoomed ? '自适应屏幕' : '原始尺寸'}
        </button>
        <a
          href={image.url}
          download={isCrossOriginImage ? undefined : image.name || 'image'}
          target={isCrossOriginImage ? '_blank' : undefined}
          rel={isCrossOriginImage ? 'noopener noreferrer' : undefined}
          title="下载原图"
          className="h-[28px] px-2.5 rounded-[6px] text-[11.5px] text-[#98a2b3] hover:text-[#e6eaf0] bg-[#12161c] border border-[#232a34] hover:border-[#7aa7f7]/50 inline-flex items-center gap-1 no-underline"
        >
          <Download className="w-3.5 h-3.5" />
          <span>下载</span>
        </a>
        <a
          href={image.url}
          target="_blank"
          rel="noopener noreferrer"
          title="在新窗口打开原图"
          className="w-7 h-7 rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23]"
        >
          <ExternalLink className="w-4 h-4" />
        </a>
        <button
          type="button"
          onClick={onClose}
          title="关闭图片 (Esc)"
          className="w-7 h-7 rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23] cursor-pointer"
        >
          <X className="w-4 h-4" />
        </button>
      </header>
      <div
        className={`flex-1 min-h-0 overflow-auto p-4 flex ${
          imgZoomed ? 'items-start justify-start' : 'items-center justify-center'
        }`}
      >
        {imgFailed ? (
          <div
            onClick={(e) => e.stopPropagation()}
            className="px-4 py-3 rounded-[10px] border border-[#ef7a7a]/35 bg-[#12161c] text-[13px] text-[#e6eaf0]"
          >
            图片未能加载（{image.name}），可能路径已移动或文件不存在。
          </div>
        ) : (
          <img
            src={image.url}
            alt={image.name}
            onClick={(e) => {
              e.stopPropagation();
              setImgZoomed((v) => !v);
            }}
            onError={() => setImgFailed(true)}
            className={
              imgZoomed
                ? 'max-w-none rounded-[8px] border border-[#232a34] shadow-2xl cursor-zoom-out m-auto'
                : 'max-w-full max-h-full object-contain rounded-[10px] border border-[#232a34] shadow-2xl cursor-zoom-in'
            }
          />
        )}
      </div>
    </div>
  );
}

/* v1 Split Viewer (#viewer): left document/webpage/diff + right live interactive session/coordinator */
export function ViewerModal({
  state,
  projectId,
  threadId,
  contextTitle,
  contextMessages = [],
  artifacts = [],
  sidePane,
  readOnly = false,
  suppressEsc = false,
  onOpenFile,
  onOpenImage,
  onOpenUrl,
  onOpenThread,
  onOpenArtifactById,
  onSaveMemory,
  onClose,
}: {
  state: ViewerState;
  projectId?: string;
  threadId?: string;
  contextTitle?: string;
  contextMessages?: Message[];
  artifacts?: Artifact[];
  sidePane?: React.ReactNode;
  readOnly?: boolean;
  suppressEsc?: boolean;
  onOpenFile?: (path: string) => void;
  onOpenImage?: (url: string, name: string) => void;
  onOpenUrl?: (url: string, title?: string) => void;
  onOpenThread?: (threadId: string) => void;
  onOpenArtifactById?: (artifactId: string) => void;
  onSaveMemory?: (input: {
    path: string;
    title: string;
    appliesWhen: string;
    body: string;
    pinned: boolean;
  }) => Promise<void>;
  onClose: () => void;
}) {
  const [htmlMode, setHtmlMode] = useState<'preview' | 'source'>('preview');
  const [mobilePane, setMobilePane] = useState<'content' | 'chat'>('content');
  const [showToc, setShowToc] = useState(false);
  const [tocItems, setTocItems] = useState<Array<{ level: 1 | 2 | 3; text: string; idx: number }>>([]);
  const [editingMem, setEditingMem] = useState(false);
  const [editTitle, setEditTitle] = useState('');
  const [editApplies, setEditApplies] = useState('');
  const [editPinned, setEditPinned] = useState(false);
  const [editBody, setEditBody] = useState('');
  const [savingMem, setSavingMem] = useState(false);
  const [editErr, setEditErr] = useState('');
  const docScrollRef = useRef<HTMLDivElement>(null);

  const memoryMeta = state.kind === 'file' ? state.memoryMeta : undefined;
  const canEditMemory = Boolean(memoryMeta && !readOnly && onSaveMemory);

  const viewerKey =
    state.kind === 'artifact'
      ? `artifact:${state.artifact.id}`
      : state.kind === 'file'
        ? `file:${state.path}`
        : state.kind === 'url'
          ? `url:${state.url}`
          : state.kind === 'diff'
            ? `diff:${state.file.path}`
            : `image:${state.url}`;

  const isMarkdownView =
    (state.kind === 'artifact' && state.artifact.kind === 'markdown') ||
    (state.kind === 'file' && /\.(md|markdown)$/i.test(state.path));
  const mdSourceText =
    state.kind === 'artifact' && state.artifact.kind === 'markdown'
      ? state.content
      : state.kind === 'file' && /\.(md|markdown)$/i.test(state.path)
        ? state.body
        : '';

  useEffect(() => {
    setHtmlMode('preview');
    setMobilePane('content');
    setShowToc(false);
    setEditErr('');
    if (state.kind === 'file' && state.memoryMeta) {
      setEditTitle(state.memoryMeta.title || state.memoryMeta.path);
      setEditApplies(state.memoryMeta.appliesWhen || '');
      setEditPinned(Boolean(state.memoryMeta.pinned));
      setEditBody(state.body);
      setEditingMem(Boolean(state.startEditing && !readOnly && onSaveMemory));
    } else {
      setEditingMem(false);
    }
  }, [viewerKey, state.kind === 'file' ? state.memoryMeta?.updatedAt : '', state.kind === 'file' ? state.startEditing : false]);

  const enterMemoryEdit = () => {
    if (state.kind !== 'file' || !state.memoryMeta) return;
    setEditTitle(state.memoryMeta.title || state.memoryMeta.path);
    setEditApplies(state.memoryMeta.appliesWhen || '');
    setEditPinned(Boolean(state.memoryMeta.pinned));
    setEditBody(state.body);
    setEditErr('');
    setShowToc(false);
    setEditingMem(true);
  };

  const submitMemoryEdit = async () => {
    if (state.kind !== 'file' || !state.memoryMeta || !onSaveMemory || savingMem) return;
    if (!editBody.trim()) {
      setEditErr('记忆正文不能为空');
      return;
    }
    setSavingMem(true);
    setEditErr('');
    try {
      await onSaveMemory({
        path: state.memoryMeta.path,
        title: editTitle.trim() || state.memoryMeta.path,
        appliesWhen: editApplies.trim(),
        body: editBody,
        pinned: editPinned,
      });
      setEditingMem(false);
    } catch (ex) {
      setEditErr(ex instanceof Error ? ex.message : '保存失败');
    } finally {
      setSavingMem(false);
    }
  };

  useEffect(() => {
    if (!isMarkdownView) {
      setTocItems([]);
      return;
    }
    const root = docScrollRef.current;
    if (!root) return;
    const nodes = Array.from(
      root.querySelectorAll('.agu-doc-prose h1, .agu-doc-prose h2, .agu-doc-prose h3'),
    );
    const items = nodes
      .map((el, idx) => ({
        level: Number(el.tagName[1]) as 1 | 2 | 3,
        text: (el.textContent || '').trim(),
        idx,
      }))
      .filter((item) => item.text.length > 0);
    setTocItems(items);
  }, [isMarkdownView, mdSourceText, viewerKey]);

  const jumpToHeading = (idx: number) => {
    const root = docScrollRef.current;
    if (!root) return;
    const target = root.querySelectorAll(
      '.agu-doc-prose h1, .agu-doc-prose h2, .agu-doc-prose h3',
    )[idx] as HTMLElement | undefined;
    if (!target) return;
    target.scrollIntoView({ behavior: 'smooth', block: 'start' });
    target.classList.remove('agu-heading-flash');
    void target.offsetWidth;
    target.classList.add('agu-heading-flash');
    setShowToc(false);
  };

  useEffect(() => {
    if (suppressEsc) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !e.isComposing && !e.defaultPrevented) onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [onClose, suppressEsc]);

  if (state.kind === 'image') {
    return <ImageLightbox image={{ url: state.url, name: state.name }} onClose={onClose} />;
  }

  const title =
    state.kind === 'artifact'
      ? `${state.artifact.name} (v${state.artifact.currentVersion})`
      : state.kind === 'diff'
        ? `${state.file.path} (+${state.file.additions} / -${state.file.deletions})`
        : state.kind === 'url'
          ? state.title || state.url
          : state.path;

  const isHtmlArtifact = state.kind === 'artifact' && state.artifact.kind === 'html';
  const isImageArtifact = state.kind === 'artifact' && state.artifact.kind === 'image';
  const isAudioArtifact = state.kind === 'artifact' && state.artifact.kind === 'audio';
  const isVideoArtifact = state.kind === 'artifact' && state.artifact.kind === 'video';
  const isPdfArtifact =
    state.kind === 'artifact' &&
    state.artifact.kind === 'file' &&
    (state.mime ? state.mime === 'application/pdf' : /\.pdf$/i.test(state.artifact.name));
  const isSvgArtifact =
    state.kind === 'artifact' &&
    (state.mime === 'image/svg+xml' || /\.svg$/i.test(state.artifact.name));
  const isBinaryFileArtifact =
    state.kind === 'artifact' &&
    state.artifact.kind === 'file' &&
    !isPdfArtifact &&
    !state.content;
  const artifactVersionQuery =
    state.kind === 'artifact' ? `?v=${state.artifact.currentVersion}` : '';
  const artifactPreviewUrl =
    state.kind === 'artifact'
      ? withToken(`/api/artifacts/${state.artifact.id}/preview${artifactVersionQuery}`)
      : undefined;
  const artifactRawUrl =
    state.kind === 'artifact'
      ? withToken(`/api/artifacts/${state.artifact.id}/raw${artifactVersionQuery}`)
      : undefined;
  const isHtmlFile =
    state.kind === 'file' && Boolean(state.previewUrl) && /\.(html|htm)$/i.test(state.path);
  const supportsHtmlToggle =
    (isHtmlArtifact && state.kind === 'artifact' && state.content.length > 0) ||
    (isHtmlFile && state.kind === 'file' && state.body.length > 0);
  const isCrossOriginUrl = (target?: string): boolean => {
    if (!target) return false;
    try {
      return new URL(target, window.location.origin).origin !== window.location.origin;
    } catch {
      return false;
    }
  };
  const externalUrl =
    state.kind === 'url'
      ? withToken(state.url)
      : isHtmlArtifact
        ? artifactPreviewUrl
        : (isImageArtifact && !isSvgArtifact) || isAudioArtifact || isVideoArtifact || isPdfArtifact
          ? artifactRawUrl
          : isHtmlFile && state.kind === 'file' && state.previewUrl
            ? withToken(state.previewUrl)
            : undefined;

  const baseFileName = (raw: string, fallback: string) => {
    const clean = (raw || '').split(/[?#]/)[0].replace(/\\/g, '/');
    const seg = clean.split('/').filter(Boolean).pop() || '';
    try {
      return decodeURIComponent(seg) || fallback;
    } catch {
      return seg || fallback;
    }
  };

  const handleDownload = () => {
    const triggerBlob = (content: string, filename: string, mime = 'text/plain;charset=utf-8') => {
      const blob = new Blob([content], { type: mime });
      const blobUrl = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = blobUrl;
      a.download = filename;
      document.body.appendChild(a);
      a.click();
      a.remove();
      window.setTimeout(() => URL.revokeObjectURL(blobUrl), 2000);
    };
    const triggerUrl = (href: string, filename: string) => {
      const a = document.createElement('a');
      a.href = href;
      let crossOrigin = false;
      try {
        crossOrigin = new URL(href, window.location.origin).origin !== window.location.origin;
      } catch {
        crossOrigin = false;
      }
      if (crossOrigin) {
        a.target = '_blank';
        a.rel = 'noopener noreferrer';
      } else {
        a.download = filename;
      }
      document.body.appendChild(a);
      a.click();
      a.remove();
    };

    if (state.kind === 'artifact') {
      triggerUrl(
        withToken(`/api/artifacts/${state.artifact.id}/raw?download=1&v=${state.artifact.currentVersion}`),
        baseFileName(state.artifact.name, 'artifact'),
      );
      return;
    }
    if (state.kind === 'diff') {
      triggerBlob(state.file.patch, `${baseFileName(state.file.path, 'changes')}.patch`, 'text/plain;charset=utf-8');
      return;
    }
    if (state.kind === 'file') {
      const fname = baseFileName(state.path, 'file.txt');
      if (state.body) {
        const mime = /\.(html|htm)$/i.test(fname)
          ? 'text/html;charset=utf-8'
          : /\.(md|markdown)$/i.test(fname)
            ? 'text/markdown;charset=utf-8'
            : 'text/plain;charset=utf-8';
        triggerBlob(state.body, fname, mime);
      } else if (state.previewUrl) {
        triggerUrl(withToken(state.previewUrl), fname);
      } else if (projectId) {
        const q = new URLSearchParams({ path: state.path });
        if (threadId) q.set('thread', threadId);
        triggerUrl(withToken(`/api/projects/${projectId}/file/raw?${q.toString()}`), fname);
      }
      return;
    }
    if (state.kind === 'url') {
      const fname = baseFileName(state.url, state.title || 'page.html');
      triggerUrl(withToken(state.url), fname);
    }
  };

  const visibleContext = contextMessages.filter((m) => m.kind !== 'decision' && m.role !== 'system');

  return (
    <div
      className="fixed inset-0 z-50 bg-[#04070c]/65 flex items-center justify-center p-3 sm:p-[22px]"
      onClick={onClose}
    >
      <div
        onClick={(e) => e.stopPropagation()}
        className="w-full h-full max-w-[1440px] flex flex-col bg-[#0c0f13] border border-[#232a34] rounded-[14px] shadow-[0_30px_90px_rgba(0,0,0,0.65)] overflow-hidden"
      >
        {/* v1 #viewer-head */}
        <header className="h-[54px] shrink-0 flex items-center gap-2.5 px-[18px] border-b border-[#232a34]">
          <span className="text-[11.5px] text-[#8b95a6]">
            查看 <span className="mx-1">›</span>
          </span>
          <span className="text-[13px] font-semibold text-[#e6eaf0] truncate flex-1">{title}</span>
          {(sidePane || visibleContext.length > 0) && (
            <div className="flex lg:hidden items-center bg-[#12161c] border border-[#232a34] rounded-[7px] p-0.5 text-[11px] shrink-0">
              <button
                type="button"
                onClick={() => setMobilePane('content')}
                className={`px-2 py-0.5 rounded-[5px] cursor-pointer ${
                  mobilePane === 'content' ? 'bg-[#171c23] text-[#e6eaf0]' : 'text-[#8b95a6]'
                }`}
              >
                内容
              </button>
              <button
                type="button"
                onClick={() => setMobilePane('chat')}
                className={`px-2 py-0.5 rounded-[5px] cursor-pointer ${
                  mobilePane === 'chat' ? 'bg-[#171c23] text-[#e6eaf0]' : 'text-[#8b95a6]'
                }`}
              >
                对话
              </button>
            </div>
          )}
          {isMarkdownView && tocItems.length >= 2 && (
            <button
              type="button"
              onClick={() => setShowToc((v) => !v)}
              title="文档目录导航"
              className={`h-[28px] px-2.5 rounded-[7px] text-[11.5px] border inline-flex items-center gap-1.5 transition-colors shrink-0 cursor-pointer ${
                showToc
                  ? 'bg-[#7aa7f7]/15 border-[#7aa7f7]/45 text-[#7aa7f7]'
                  : 'bg-[#12161c] border-[#232a34] text-[#98a2b3] hover:text-[#e6eaf0] hover:border-[#344050]'
              }`}
            >
              <List className="w-3.5 h-3.5" />
              <span>目录</span>
            </button>
          )}
          {supportsHtmlToggle && (
            <div className="flex items-center bg-[#12161c] border border-[#232a34] rounded-[7px] p-0.5 text-[11px]">
              <button
                type="button"
                onClick={() => setHtmlMode('preview')}
                className={`px-2 py-0.5 rounded-[5px] cursor-pointer ${
                  htmlMode === 'preview' ? 'bg-[#171c23] text-[#e6eaf0]' : 'text-[#8b95a6]'
                }`}
              >
                网页预览
              </button>
              <button
                type="button"
                onClick={() => setHtmlMode('source')}
                className={`px-2 py-0.5 rounded-[5px] cursor-pointer ${
                  htmlMode === 'source' ? 'bg-[#171c23] text-[#e6eaf0]' : 'text-[#8b95a6]'
                }`}
              >
                源码
              </button>
            </div>
          )}
          {canEditMemory && !editingMem && (
            <button
              type="button"
              onClick={enterMemoryEdit}
              title="编辑这条项目记忆"
              className="h-[28px] px-2.5 rounded-[7px] text-[11.5px] border border-[#232a34] bg-[#12161c] text-[#98a2b3] hover:text-[#7aa7f7] hover:border-[#7aa7f7]/50 inline-flex items-center gap-1.5 transition-colors shrink-0 cursor-pointer"
            >
              <Pencil className="w-3.5 h-3.5" />
              <span>编辑</span>
            </button>
          )}
          {editingMem && (
            <div className="flex items-center gap-1.5 shrink-0">
              <button
                type="button"
                disabled={savingMem}
                onClick={() => {
                  setEditingMem(false);
                  setEditErr('');
                }}
                className="h-[28px] px-2.5 rounded-[7px] text-[11.5px] border border-[#232a34] bg-[#12161c] text-[#98a2b3] hover:text-[#e6eaf0] cursor-pointer"
              >
                取消
              </button>
              <button
                type="button"
                disabled={savingMem}
                onClick={() => void submitMemoryEdit()}
                className="h-[28px] px-3 rounded-[7px] text-[11.5px] font-semibold bg-[#7aa7f7] hover:brightness-105 text-[#07101c] disabled:opacity-50 inline-flex items-center gap-1 cursor-pointer"
              >
                {savingMem ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Save className="w-3.5 h-3.5" />}
                <span>保存</span>
              </button>
            </div>
          )}
          {!editingMem && (
            <button
              type="button"
              onClick={handleDownload}
              title="下载到本地"
              className="h-[28px] px-2.5 rounded-[7px] text-[11.5px] border border-[#232a34] bg-[#12161c] text-[#98a2b3] hover:text-[#e6eaf0] hover:border-[#7aa7f7]/50 inline-flex items-center gap-1.5 transition-colors shrink-0 cursor-pointer"
            >
              <Download className="w-3.5 h-3.5" />
              <span className="hidden sm:inline">下载</span>
            </button>
          )}
          {externalUrl && (
            <a
              href={externalUrl}
              target="_blank"
              rel="noopener noreferrer"
              title="在新窗口打开"
              className="w-7 h-7 rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23]"
            >
              <ExternalLink className="w-4 h-4" />
            </a>
          )}
          <button
            type="button"
            onClick={onClose}
            title="关闭 (Esc)"
            className="w-7 h-7 rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23] cursor-pointer"
          >
            <X className="w-4 h-4" />
          </button>
        </header>

        {/* Split Viewer Body: Left content + Right full live session/coordinator */}
        <div className="flex-1 min-h-0 flex">
          <div
            className={`${
              mobilePane === 'chat' ? 'hidden lg:flex' : 'flex'
            } flex-1 min-w-0 min-h-0 relative flex-col bg-[#0c0f13]`}
          >
            {isMarkdownView && showToc && tocItems.length >= 2 && (
              <nav
                aria-label="文档目录"
                className="absolute top-3 right-4 z-20 w-[264px] max-w-[calc(100%-24px)] max-h-[65%] overflow-y-auto rounded-[11px] border border-[#2a3442] bg-[#12161c]/96 backdrop-blur-md shadow-[0_16px_42px_rgba(0,0,0,0.55)] p-2"
              >
                <div className="px-2 py-1 text-[10.5px] font-medium text-[#8b95a6] flex items-center justify-between border-b border-[#232a34] mb-1">
                  <span>目录（{tocItems.length}）</span>
                  <button
                    type="button"
                    onClick={() => setShowToc(false)}
                    className="text-[#8b95a6] hover:text-[#e6eaf0] cursor-pointer"
                  >
                    <X className="w-3.5 h-3.5" />
                  </button>
                </div>
                <div className="space-y-0.5">
                  {tocItems.map((item) => (
                    <button
                      key={`${item.idx}-${item.text}`}
                      type="button"
                      onClick={() => jumpToHeading(item.idx)}
                      className={`w-full text-left rounded-[6px] py-1.5 pr-2 hover:bg-[#171c23] transition-colors truncate cursor-pointer block ${
                        item.level === 1
                          ? 'pl-2 text-[12.5px] font-semibold text-[#eef3fa]'
                          : item.level === 2
                            ? 'pl-3.5 text-[12px] font-medium text-[#cfd8e5] hover:text-[#7aa7f7]'
                            : 'pl-6 text-[11.5px] text-[#98a2b3] hover:text-[#e6eaf0]'
                      }`}
                    >
                      {item.text}
                    </button>
                  ))}
                </div>
              </nav>
            )}
            <div ref={docScrollRef} className="flex-1 w-full h-full min-h-0 overflow-auto">
              {state.kind === 'url' ? (
                <iframe
                  title={title}
                  src={withToken(state.url)}
                  allowFullScreen
                  sandbox={
                    state.sameOrigin && isCrossOriginUrl(state.url)
                      ? 'allow-scripts allow-forms allow-popups allow-same-origin'
                      : 'allow-scripts allow-forms allow-popups'
                  }
                  className="w-full h-full border-0 bg-white"
                />
              ) : isHtmlArtifact && htmlMode === 'preview' && artifactPreviewUrl ? (
                <iframe
                  key={`artifact-html-${state.artifact.id}-v${state.artifact.currentVersion}`}
                  title={state.artifact.name}
                  src={artifactPreviewUrl}
                  allowFullScreen
                  sandbox="allow-scripts allow-forms allow-popups"
                  className="w-full h-full border-0 bg-white"
                />
              ) : isHtmlFile && htmlMode === 'preview' && state.kind === 'file' && state.previewUrl ? (
                <iframe
                  title={state.path}
                  src={withToken(state.previewUrl)}
                  allowFullScreen
                  sandbox={
                    isCrossOriginUrl(state.previewUrl)
                      ? 'allow-scripts allow-forms allow-popups allow-same-origin'
                      : 'allow-scripts allow-forms allow-popups'
                  }
                  className="w-full h-full border-0 bg-white"
                />
              ) : isImageArtifact && artifactRawUrl ? (
                <div className="w-full h-full flex flex-col items-center justify-center p-6 bg-[#090c10]">
                  <img
                    src={artifactRawUrl}
                    alt={state.artifact.name}
                    className="max-w-full max-h-[calc(100%-16px)] object-contain rounded-[10px] border border-[#232a34] shadow-lg"
                  />
                </div>
              ) : isAudioArtifact && artifactRawUrl ? (
                <div className="w-full h-full flex flex-col items-center justify-center p-8 gap-4">
                  <div className="text-[14px] font-medium text-[#e6eaf0]">{state.artifact.name}</div>
                  <audio controls src={artifactRawUrl} className="w-full max-w-[460px]" />
                  <button
                    type="button"
                    onClick={handleDownload}
                    className="h-[34px] px-4 rounded-[8px] text-[12.5px] font-medium bg-[#7aa7f7] text-[#07101c] hover:brightness-105 inline-flex items-center gap-1.5 cursor-pointer"
                  >
                    <Download className="w-4 h-4" />
                    <span>下载音频文件</span>
                  </button>
                </div>
              ) : isVideoArtifact && artifactRawUrl ? (
                <div className="w-full h-full flex flex-col items-center justify-center p-6 bg-[#090c10]">
                  <video
                    controls
                    src={artifactRawUrl}
                    className="max-w-full max-h-full rounded-[10px] border border-[#232a34]"
                  />
                </div>
              ) : isPdfArtifact && artifactRawUrl ? (
                <iframe
                  key={`artifact-pdf-${state.artifact.id}-v${state.artifact.currentVersion}`}
                  title={state.artifact.name}
                  src={artifactRawUrl}
                  sandbox="allow-same-origin"
                  className="w-full h-full border-0 bg-white"
                />
              ) : isBinaryFileArtifact ? (
                <div className="w-full h-full flex flex-col items-center justify-center p-8 gap-3 text-center">
                  <div className="text-[15px] font-semibold text-[#e6eaf0] break-all max-w-[520px]">
                    {state.artifact.name}
                  </div>
                  {state.artifact.preview && (
                    <div className="text-[12.5px] text-[#8b95a6]">{state.artifact.preview}</div>
                  )}
                  <button
                    type="button"
                    onClick={handleDownload}
                    className="mt-2 h-[36px] px-5 rounded-[9px] text-[13px] font-medium bg-[#7aa7f7] text-[#07101c] hover:brightness-105 inline-flex items-center gap-2 cursor-pointer"
                  >
                    <Download className="w-4 h-4" />
                    <span>立即下载文件</span>
                  </button>
                </div>
              ) : state.kind === 'artifact' && state.artifact.kind === 'markdown' ? (
                <div className="px-6 py-7 sm:px-10 sm:py-9 max-w-[820px] mx-auto">
                  <Markdown
                    content={state.content}
                    className="agu-doc-prose"
                    projectId={projectId}
                    threadId={state.artifact.threadId || threadId}
                    artifacts={artifacts}
                    onOpenFile={onOpenFile}
                    onOpenImage={onOpenImage}
                    onOpenUrl={onOpenUrl}
                    onOpenArtifactById={onOpenArtifactById}
                  />
                </div>
              ) : state.kind === 'file' && editingMem && memoryMeta ? (
                <div
                  className="h-full flex flex-col px-6 py-5 sm:px-8 max-w-[860px] mx-auto gap-3"
                  onKeyDown={(e) => {
                    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') {
                      e.preventDefault();
                      void submitMemoryEdit();
                    }
                  }}
                >
                  <div className="grid sm:grid-cols-2 gap-3 shrink-0">
                    <div>
                      <label className="block text-[11.5px] text-[#8b95a6] mb-1">标题</label>
                      <input
                        value={editTitle}
                        onChange={(e) => setEditTitle(e.target.value)}
                        className="w-full px-3 py-1.5 rounded-[8px] bg-[#12161c] border border-[#232a34] focus:border-[#7aa7f7]/60 outline-none text-[13px] text-[#e6eaf0]"
                      />
                    </div>
                    <div>
                      <label className="block text-[11.5px] text-[#8b95a6] mb-1">适用场景（可选）</label>
                      <input
                        value={editApplies}
                        onChange={(e) => setEditApplies(e.target.value)}
                        placeholder="什么时候需要参考这条记忆…"
                        className="w-full px-3 py-1.5 rounded-[8px] bg-[#12161c] border border-[#232a34] focus:border-[#7aa7f7]/60 outline-none text-[13px] text-[#e6eaf0]"
                      />
                    </div>
                  </div>
                  <div className="flex items-center justify-between gap-3 shrink-0">
                    <span className="text-[11.5px] font-mono text-[#8b95a6] truncate">{memoryMeta.path}</span>
                    <label className="inline-flex items-center gap-1.5 text-[12px] text-[#cfd6e2] cursor-pointer select-none">
                      <input
                        type="checkbox"
                        checked={editPinned}
                        onChange={(e) => setEditPinned(e.target.checked)}
                        className="w-3.5 h-3.5 accent-[#e2b04a] cursor-pointer"
                      />
                      <span>全会话常驻置顶（必读）</span>
                    </label>
                  </div>
                  {editErr && <div className="text-[12px] text-[#ef7a7a] shrink-0">{editErr}</div>}
                  <div className="flex-1 min-h-[280px] flex flex-col">
                    <label className="block text-[11.5px] text-[#8b95a6] mb-1">
                      正文内容（支持 Markdown，Ctrl+S 快捷保存）
                    </label>
                    <textarea
                      value={editBody}
                      onChange={(e) => setEditBody(e.target.value)}
                      className="flex-1 w-full p-3.5 rounded-[10px] bg-[#12161c] border border-[#232a34] focus:border-[#7aa7f7]/60 outline-none text-[13px] font-mono leading-[1.7] text-[#e6eaf0] resize-none"
                    />
                  </div>
                </div>
              ) : state.kind === 'file' && /\.(md|markdown)$/i.test(state.path) ? (
                <div className="px-6 py-7 sm:px-10 sm:py-9 max-w-[820px] mx-auto">
                  <Markdown
                    content={state.body}
                    className="agu-doc-prose"
                    projectId={projectId}
                    threadId={threadId}
                    basePath={state.path}
                    artifacts={artifacts}
                    onOpenFile={onOpenFile}
                    onOpenImage={onOpenImage}
                    onOpenUrl={onOpenUrl}
                    onOpenArtifactById={onOpenArtifactById}
                  />
                  {state.sources && state.sources.length > 0 && (
                    <div className="mt-8 pt-4 border-t border-[#232a34]">
                      <div className="text-[12px] text-[#8b95a6] mb-2">来源会话</div>
                      <div className="flex flex-wrap gap-2">
                        {state.sources.map((src) => (
                          <button
                            key={src.id}
                            type="button"
                            onClick={() => {
                              onClose();
                              onOpenThread?.(src.id);
                            }}
                            className="px-2.5 py-1 rounded-[7px] text-[12px] bg-[#171c23] border border-[#232a34] hover:border-[#7aa7f7]/60 text-[#e6eaf0] cursor-pointer"
                          >
                            {src.title || src.id}
                          </button>
                        ))}
                      </div>
                    </div>
                  )}
                  {state.noSources && (!state.sources || state.sources.length === 0) && (
                    <div className="mt-8 pt-4 border-t border-[#232a34] text-[11.5px] text-[#8b95a6]">
                      来源会话：这条记忆未关联特定讨论串
                    </div>
                  )}
                </div>
              ) : state.kind === 'diff' ? (
                <div className="p-4 font-mono text-[12px] leading-6 overflow-x-auto">
                  {state.file.patch.split('\n').map((line, i) => {
                    const cls =
                      line.startsWith('+') && !line.startsWith('+++')
                        ? 'bg-[#58c08d]/12 text-[#58c08d]'
                        : line.startsWith('-') && !line.startsWith('---')
                          ? 'bg-[#ef7a7a]/12 text-[#ef7a7a]'
                          : line.startsWith('@@')
                            ? 'bg-[#7aa7f7]/10 text-[#7aa7f7]'
                            : 'text-[#98a2b3]';
                    return (
                      <div key={i} className={`px-2 whitespace-pre ${cls}`}>
                        {line || ' '}
                      </div>
                    );
                  })}
                </div>
              ) : (
                <pre className="p-5 text-[12.5px] font-mono text-[#e6eaf0] leading-relaxed whitespace-pre-wrap break-words m-0">
                  {state.kind === 'artifact' ? state.content : state.body}
                </pre>
              )}
            </div>
          </div>

          {sidePane ? (
            <aside
              className={`${
                mobilePane === 'chat'
                  ? 'flex w-full lg:w-[42%] lg:min-w-[380px] lg:max-w-[540px]'
                  : 'hidden lg:flex lg:w-[42%] lg:min-w-[380px] lg:max-w-[540px]'
              } flex-col border-l border-[#232a34] bg-[#0c0f13] min-h-0 overflow-hidden`}
            >
              {sidePane}
            </aside>
          ) : (
            visibleContext.length > 0 && (
              <aside
                className={`${
                  mobilePane === 'chat'
                    ? 'flex w-full lg:w-[42%] lg:min-w-[360px]'
                    : 'hidden lg:flex lg:w-[42%] lg:min-w-[360px]'
                } flex-col border-l border-[#232a34] bg-[#0c0f13]`}
              >
                <div className="h-[40px] shrink-0 px-[18px] border-b border-[#232a34] flex items-center text-[11.5px] text-[#98a2b3] truncate">
                  {contextTitle || '会话'}
                </div>
                <div className="flex-1 overflow-y-auto px-[22px] py-5 space-y-4">
                  {visibleContext.map((m) =>
                    m.role === 'user' ? (
                      <div key={m.id} className="flex justify-end">
                        <div className="bg-[#171c23] border border-[#232a34] rounded-[12px] px-3 py-2 max-w-[85%] text-[13px] text-[#e6eaf0] whitespace-pre-wrap">
                          {m.body}
                        </div>
                      </div>
                    ) : (
                      <div key={m.id}>
                        <Markdown
                          content={m.body}
                          projectId={projectId}
                          threadId={threadId}
                          artifacts={artifacts}
                          onOpenFile={onOpenFile}
                          onOpenImage={onOpenImage}
                          onOpenUrl={onOpenUrl}
                          onOpenArtifactById={onOpenArtifactById}
                        />
                      </div>
                    ),
                  )}
                </div>
              </aside>
            )
          )}
        </div>
      </div>
    </div>
  );
}
