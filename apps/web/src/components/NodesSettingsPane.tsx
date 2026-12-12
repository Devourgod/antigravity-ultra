import { useEffect, useMemo, useState } from 'react';
import {
  AlertTriangle,
  Check,
  CheckCircle2,
  Copy,
  Download,
  FolderGit2,
  KeyRound,
  Laptop,
  Loader2,
  Pencil,
  Plus,
  RefreshCw,
  Save,
  Server,
  Terminal,
  Trash2,
  X,
  XCircle,
} from 'lucide-react';
import type { NodeInfo, Project } from '../types';
import { api } from '../api';
import {
  KNOWN_ENGINES,
  deriveNodeProjectDir,
  engineDisplayName,
  engineShortLabel,
  getAllowedEngineSet,
  getNodeDisplayName,
  getOrderedEnginesForNode,
  sortNodes,
} from '../nodes';

function copyTextFallback(text: string): Promise<boolean> {
  if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
    return navigator.clipboard
      .writeText(text)
      .then(() => true)
      .catch(() => execCommandCopy(text));
  }
  return Promise.resolve(execCommandCopy(text));
}

function execCommandCopy(text: string): boolean {
  try {
    const ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.focus();
    ta.select();
    const ok = document.execCommand('copy');
    document.body.removeChild(ta);
    return ok;
  } catch {
    return false;
  }
}

function formatLastSeen(iso?: string): string {
  if (!iso) return '从未连接';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '从未连接';
  const diffSec = Math.max(0, Math.floor((Date.now() - d.getTime()) / 1000));
  if (diffSec < 60) return '刚刚活跃';
  const diffMin = Math.floor(diffSec / 60);
  if (diffMin < 60) return `${diffMin} 分钟前在线`;
  const diffHr = Math.floor(diffMin / 60);
  if (diffHr < 24) return `${diffHr} 小时前在线`;
  return `${d.getMonth() + 1}月${d.getDate()}日 ${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}

function escapeShellDoubleQuotes(raw: string): string {
  return raw.replace(/\\/g, '\\\\').replace(/"/g, '\\"');
}

interface TokenRevealState {
  node: NodeInfo;
  token: string;
  isRotated: boolean;
}

export function NodesSettingsPane({
  initialNodes = [],
  onNodesChanged,
}: {
  initialNodes?: NodeInfo[];
  onNodesChanged?: (nodes: NodeInfo[]) => void;
}) {
  const [nodes, setNodes] = useState<NodeInfo[]>(() => sortNodes(initialNodes));
  const [loading, setLoading] = useState(initialNodes.length === 0);
  const [refreshing, setRefreshing] = useState(false);
  const [showAddForm, setShowAddForm] = useState(false);
  const [newName, setNewName] = useState('');
  const [newDefaultEngine, setNewDefaultEngine] = useState('');
  const [newWorkspaceRoot, setNewWorkspaceRoot] = useState('');
  const [newAllowedEngines, setNewAllowedEngines] = useState<string[]>([...KNOWN_ENGINES]);
  const [creating, setCreating] = useState(false);

  const [tokenReveal, setTokenReveal] = useState<TokenRevealState | null>(null);
  const [cmdOsTab, setCmdOsTab] = useState<'windows' | 'unix'>('windows');
  const [copiedKey, setCopiedKey] = useState<'' | 'cmd' | 'token'>('');

  const [editingId, setEditingId] = useState<string | null>(null);
  const [editingName, setEditingName] = useState('');
  const [wsDrafts, setWsDrafts] = useState<Record<string, string>>({});
  const [busyNodeId, setBusyNodeId] = useState<string | null>(null);
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');

  const fetchNodes = async (silent = false) => {
    if (!silent) setRefreshing(true);
    try {
      const list = sortNodes(await api.listNodes());
      setNodes(list);
      onNodesChanged?.(list);
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : '加载节点列表失败');
    } finally {
      setLoading(false);
      setRefreshing(false);
    }
  };

  useEffect(() => {
    void fetchNodes(true);
  }, []);

  useEffect(() => {
    if (initialNodes.length > 0) {
      setNodes(sortNodes(initialNodes));
    }
  }, [initialNodes]);

  const origin =
    typeof window !== 'undefined' && window.location?.origin
      ? window.location.origin
      : 'http://127.0.0.1:7990';

  const launchCmd = useMemo(() => {
    if (!tokenReveal) return '';
    const safeName = escapeShellDoubleQuotes(tokenReveal.node.name || 'RemoteNode');
    const bin = cmdOsTab === 'windows' ? '.\\agu.exe' : './agu';
    const ws = (tokenReveal.node.workspaceRoot || '').trim();
    const wsFlag = ws ? ` --workspace "${escapeShellDoubleQuotes(ws)}"` : '';
    return `${bin} agent --server ${origin} --token ${tokenReveal.token} --name "${safeName}"${wsFlag}`;
  }, [tokenReveal, cmdOsTab, origin]);

  const handleCopy = async (text: string, key: 'cmd' | 'token') => {
    const ok = await copyTextFallback(text);
    if (ok) {
      setCopiedKey(key);
      window.setTimeout(() => setCopiedKey((cur) => (cur === key ? '' : cur)), 2000);
    }
  };

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault();
    const cleanName = newName.trim();
    if (!cleanName || creating) return;
    setCreating(true);
    setErr('');
    setMsg('');
    try {
      const cleanWS = newWorkspaceRoot.trim();
      const restricted =
        newAllowedEngines.length > 0 && newAllowedEngines.length < KNOWN_ENGINES.length
          ? newAllowedEngines
          : undefined;
      const res = await api.createNode({
        name: cleanName,
        ...(newDefaultEngine ? { defaultEngine: newDefaultEngine } : {}),
        ...(cleanWS ? { workspaceRoot: cleanWS } : {}),
        ...(restricted ? { allowedEngines: restricted } : {}),
      });
      setTokenReveal({ node: res.node, token: res.token, isRotated: false });
      setNewName('');
      setNewDefaultEngine('');
      setNewWorkspaceRoot('');
      setNewAllowedEngines([...KNOWN_ENGINES]);
      setShowAddForm(false);
      await fetchNodes(true);
      setMsg(`已创建远程节点「${res.node.name}」，请复制下方启动命令到目标电脑运行。`);
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : '添加节点失败');
    } finally {
      setCreating(false);
    }
  };

  const handleChangeDefaultEngine = async (node: NodeInfo, nextEngine: string) => {
    setBusyNodeId(node.id);
    setErr('');
    setMsg('');
    try {
      const updated = await api.updateNode(node.id, { defaultEngine: nextEngine });
      setNodes((prev) => {
        const next = sortNodes(prev.map((n) => (n.id === updated.id ? updated : n)));
        onNodesChanged?.(next);
        return next;
      });
      setMsg(
        `已将「${getNodeDisplayName(node)}」默认引擎切换为 ${nextEngine ? engineDisplayName(nextEngine) : '自动'}。`,
      );
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : '更新默认引擎失败');
    } finally {
      setBusyNodeId(null);
    }
  };

  const handleSaveRename = async (node: NodeInfo) => {
    const clean = editingName.trim();
    if (!clean || clean === node.name) {
      setEditingId(null);
      return;
    }
    setBusyNodeId(node.id);
    setErr('');
    setMsg('');
    try {
      const updated = await api.updateNode(node.id, { name: clean });
      setNodes((prev) => {
        const next = sortNodes(prev.map((n) => (n.id === updated.id ? updated : n)));
        onNodesChanged?.(next);
        return next;
      });
      setEditingId(null);
      setMsg(`节点已重命名为「${updated.name}」。`);
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : '重命名节点失败');
    } finally {
      setBusyNodeId(null);
    }
  };

  const handleToggleAllowedEngine = async (node: NodeInfo, engineKey: string) => {
    const currentSet = getAllowedEngineSet(node);
    const currentList = currentSet ? [...currentSet] : [...KNOWN_ENGINES];
    const has = currentList.includes(engineKey);
    let nextList: string[];
    if (has) {
      if (currentList.length <= 1) {
        setErr(`节点「${getNodeDisplayName(node)}」至少需要保留 1 个允许的 CLI。`);
        return;
      }
      nextList = currentList.filter((e) => e !== engineKey);
    } else {
      nextList = [...currentList, engineKey];
    }
    // Preserve canonical KNOWN_ENGINES order; if all engines are enabled, store [] (unrestricted).
    const ordered = KNOWN_ENGINES.filter((k) => nextList.includes(k));
    const payload = ordered.length >= KNOWN_ENGINES.length ? [] : ordered;

    setBusyNodeId(node.id);
    setErr('');
    setMsg('');
    try {
      const updated = await api.updateNode(node.id, { allowedEngines: payload });
      setNodes((prev) => {
        const next = sortNodes(prev.map((n) => (n.id === updated.id ? updated : n)));
        onNodesChanged?.(next);
        return next;
      });
      setMsg(
        payload.length === 0
          ? `已放开「${getNodeDisplayName(node)}」全部 CLI 选项。`
          : `已限制「${getNodeDisplayName(node)}」仅允许选择：${payload.join(' / ')}。`,
      );
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : '保存允许的 CLI 失败');
    } finally {
      setBusyNodeId(null);
    }
  };

  const handleResetAllowedEngines = async (node: NodeInfo) => {
    setBusyNodeId(node.id);
    setErr('');
    setMsg('');
    try {
      const updated = await api.updateNode(node.id, { allowedEngines: [] });
      setNodes((prev) => {
        const next = sortNodes(prev.map((n) => (n.id === updated.id ? updated : n)));
        onNodesChanged?.(next);
        return next;
      });
      setMsg(`已恢复「${getNodeDisplayName(node)}」允许全部 CLI。`);
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : '恢复全部 CLI 失败');
    } finally {
      setBusyNodeId(null);
    }
  };

  const handleSaveWorkspaceRoot = async (node: NodeInfo) => {
    const nextVal = (wsDrafts[node.id] ?? node.workspaceRoot ?? '').trim();
    if (nextVal === (node.workspaceRoot || '').trim()) return;
    setBusyNodeId(node.id);
    setErr('');
    setMsg('');
    try {
      const updated = await api.updateNode(node.id, { workspaceRoot: nextVal });
      setNodes((prev) => {
        const next = sortNodes(prev.map((n) => (n.id === updated.id ? updated : n)));
        onNodesChanged?.(next);
        return next;
      });
      setWsDrafts((prev) => {
        const copy = { ...prev };
        delete copy[node.id];
        return copy;
      });
      setMsg(
        nextVal
          ? `已保存「${updated.name}」默认总目录：${nextVal}（未单独映射的项目将自动在此下创建子目录）。`
          : `已清除「${updated.name}」的默认工作区总目录。`,
      );
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : '保存默认总目录失败');
    } finally {
      setBusyNodeId(null);
    }
  };

  const handleTriggerUpdate = async (node: NodeInfo) => {
    setBusyNodeId(node.id);
    setErr('');
    setMsg('');
    try {
      await api.triggerNodeUpdate(node.id);
      setMsg(
        `已向「${node.name}」下发热更新指令：节点将在空闲时自动下载校验新版 agu 并重启重连。`,
      );
      window.setTimeout(() => void fetchNodes(true), 2500);
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : '下发更新指令失败');
    } finally {
      setBusyNodeId(null);
    }
  };

  const handleRotateToken = async (node: NodeInfo) => {
    if (
      !window.confirm(
        `确定重置远程节点「${node.name}」的连接 Token 吗？\n\n旧 Token 将立即失效，当前连接会断开，需使用新命令重新启动该节点上的 agu agent。`,
      )
    ) {
      return;
    }
    setBusyNodeId(node.id);
    setErr('');
    setMsg('');
    try {
      const res = await api.rotateNodeToken(node.id);
      setTokenReveal({ node: res.node, token: res.token, isRotated: true });
      await fetchNodes(true);
      setMsg(`已重置「${res.node.name}」的 Token，请立即复制新启动命令。`);
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : '重置 Token 失败');
    } finally {
      setBusyNodeId(null);
    }
  };

  const handleDelete = async (node: NodeInfo) => {
    if (
      !window.confirm(
        `确定删除远程节点「${node.name}」吗？\n\n该节点连接会立即断开，且所有指向该节点的目录映射将失效（不会删除远程电脑上的代码文件）。`,
      )
    ) {
      return;
    }
    setBusyNodeId(node.id);
    setErr('');
    setMsg('');
    try {
      await api.deleteNode(node.id);
      if (tokenReveal?.node.id === node.id) {
        setTokenReveal(null);
      }
      await fetchNodes(true);
      setMsg(`已删除远程节点「${node.name}」。`);
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : '删除节点失败');
    } finally {
      setBusyNodeId(null);
    }
  };

  const onlineCount = nodes.filter((n) => n.isLocal || n.online).length;

  return (
    <div className="max-w-[680px] space-y-5">
      <div className="flex items-start justify-between gap-3 flex-wrap">
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <h3 className="text-[15px] font-semibold text-[#e6eaf0]">节点管理</h3>
            <span className="text-[11px] px-2 py-0.5 rounded-full bg-[#12161c] border border-[#232a34] text-[#98a2b3] tabular-nums">
              在线 {onlineCount} / {nodes.length}
            </span>
          </div>
          <p className="text-[12.5px] text-[#98a2b3] mt-1 leading-relaxed">
            通过反向 WebSocket 将多台 Windows / Linux / macOS 电脑接入同一个 AGU 工作台，跨机并发跑 agy、Claude Code、Codex 或 Gemini CLI。
          </p>
        </div>
        <div className="flex items-center gap-1.5 shrink-0">
          <button
            type="button"
            disabled={refreshing}
            onClick={() => void fetchNodes(false)}
            className="h-[30px] px-2.5 rounded-[7px] text-[11.5px] border border-[#232a34] bg-[#12161c] hover:border-[#7aa7f7]/50 text-[#98a2b3] hover:text-[#e6eaf0] inline-flex items-center gap-1.5 cursor-pointer disabled:opacity-60"
          >
            <RefreshCw className={`w-3 h-3 ${refreshing ? 'animate-spin text-[#7aa7f7]' : ''}`} />
            <span>刷新</span>
          </button>
          <button
            type="button"
            onClick={() => {
              setShowAddForm((v) => !v);
              setErr('');
            }}
            className="h-[30px] px-3 rounded-[7px] text-[12px] font-semibold bg-[#7aa7f7] hover:brightness-105 text-[#07101c] inline-flex items-center gap-1.5 cursor-pointer"
          >
            <Plus className="w-3.5 h-3.5" />
            <span>添加远程节点</span>
          </button>
        </div>
      </div>

      {/* Add Remote Node Form */}
      {showAddForm && (
        <form
          onSubmit={(e) => void handleCreate(e)}
          className="rounded-[11px] border border-[#7aa7f7]/40 bg-[#12161c] p-4 space-y-3"
        >
          <div className="flex items-center justify-between">
            <div className="text-[13px] font-semibold text-[#e6eaf0]">添加远程执行节点</div>
            <button
              type="button"
              onClick={() => setShowAddForm(false)}
              className="w-6 h-6 rounded-[5px] flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23] cursor-pointer"
            >
              <X className="w-3.5 h-3.5" />
            </button>
          </div>
          <div className="grid sm:grid-cols-2 gap-3">
            <div>
              <label className="block text-[11.5px] text-[#98a2b3] mb-1">节点名称</label>
              <input
                required
                autoFocus
                value={newName}
                onChange={(e) => setNewName(e.target.value)}
                placeholder="例如：测试机B、Linux 构建机"
                className="w-full px-3 py-2 rounded-[8px] bg-[#0c0f13] border border-[#232a34] focus:border-[#7aa7f7]/55 outline-none text-[13px] text-[#e6eaf0]"
              />
            </div>
            <div>
              <label className="block text-[11.5px] text-[#98a2b3] mb-1">默认引擎（可选）</label>
              <select
                value={newDefaultEngine}
                onChange={(e) => setNewDefaultEngine(e.target.value)}
                className="w-full px-2.5 py-2 rounded-[8px] bg-[#0c0f13] border border-[#232a34] focus:border-[#7aa7f7]/55 outline-none text-[12.5px] text-[#e6eaf0]"
              >
                <option value="">自动探测（按节点可用引擎）</option>
                <option value="agy">Antigravity (agy)</option>
                <option value="claude">Claude Code (claude)</option>
                <option value="codex">Codex CLI (codex)</option>
                <option value="gemini-cli">Gemini CLI (gemini-cli)</option>
              </select>
            </div>
          </div>
          <div>
            <label className="block text-[11.5px] text-[#98a2b3] mb-1">
              默认工作区总目录（可选，推荐）
            </label>
            <input
              value={newWorkspaceRoot}
              onChange={(e) => setNewWorkspaceRoot(e.target.value)}
              placeholder="例如：D:\AGU-Work 或 /home/dev/work（未单独映射的项目调用时自动在此下创建项目子目录）"
              className="w-full px-3 py-2 rounded-[8px] bg-[#0c0f13] border border-[#232a34] focus:border-[#7aa7f7]/55 outline-none text-[12.5px] font-mono text-[#e6eaf0] placeholder:text-[#64748b]"
            />
          </div>
          <div>
            <label className="block text-[11.5px] text-[#98a2b3] mb-1.5">
              允许选择的 CLI（取消勾选可防止误选）
            </label>
            <div className="flex items-center gap-1.5 flex-wrap">
              {KNOWN_ENGINES.map((eng) => {
                const checked = newAllowedEngines.includes(eng);
                return (
                  <button
                    key={eng}
                    type="button"
                    onClick={() => {
                      setNewAllowedEngines((prev) => {
                        if (prev.includes(eng)) {
                          if (prev.length <= 1) return prev;
                          const next = prev.filter((x) => x !== eng);
                          if (newDefaultEngine === eng) setNewDefaultEngine(next[0] || '');
                          return next;
                        }
                        return KNOWN_ENGINES.filter((k) => prev.includes(k) || k === eng);
                      });
                    }}
                    className={`h-[28px] px-2.5 rounded-[7px] border text-[11.5px] font-mono inline-flex items-center gap-1.5 transition-colors cursor-pointer ${
                      checked
                        ? 'bg-[#7aa7f7]/14 border-[#7aa7f7]/50 text-[#e6eaf0]'
                        : 'bg-[#0c0f13] border-[#232a34] text-[#64748b] hover:text-[#98a2b3]'
                    }`}
                  >
                    <span
                      className={`w-3.5 h-3.5 rounded-[4px] border flex items-center justify-center ${
                        checked
                          ? 'bg-[#7aa7f7] border-[#7aa7f7] text-[#07101c]'
                          : 'border-[#334155]'
                      }`}
                    >
                      {checked && <Check className="w-2.5 h-2.5 stroke-[3]" />}
                    </span>
                    <span>{eng}</span>
                  </button>
                );
              })}
            </div>
          </div>
          <div className="flex items-center justify-between gap-2 pt-0.5">
            <span className="text-[11px] text-[#8b95a6]">
              创建后将生成一次性连接 Token 和可直接复制运行的 agent 启动命令。
            </span>
            <div className="flex items-center gap-2 shrink-0">
              <button
                type="button"
                onClick={() => setShowAddForm(false)}
                className="px-3 py-1.5 rounded-[7px] text-[12px] bg-[#171c23] border border-[#232a34] text-[#98a2b3] hover:text-[#e6eaf0] cursor-pointer"
              >
                取消
              </button>
              <button
                type="submit"
                disabled={creating || !newName.trim()}
                className="px-3.5 py-1.5 rounded-[7px] text-[12px] font-semibold bg-[#7aa7f7] hover:brightness-105 text-[#07101c] disabled:opacity-50 inline-flex items-center gap-1.5 cursor-pointer"
              >
                {creating && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
                <span>生成连接命令</span>
              </button>
            </div>
          </div>
        </form>
      )}

      {/* One-time Token & Launch Command Box */}
      {tokenReveal && (
        <div className="rounded-[12px] border border-[#e2b04a]/45 bg-[#12161c] p-4 space-y-3 shadow-lg">
          <div className="flex items-start justify-between gap-2">
            <div className="flex items-start gap-2 min-w-0">
              <AlertTriangle className="w-4 h-4 text-[#e2b04a] mt-0.5 shrink-0" />
              <div className="min-w-0">
                <div className="text-[13px] font-semibold text-[#e6eaf0]">
                  {tokenReveal.isRotated ? 'Token 已重置' : '远程节点已创建'} · 「{tokenReveal.node.name}」
                </div>
                <p className="text-[11.5px] text-[#e2b04a]/95 mt-0.5 leading-relaxed">
                  此 Token 仅本次显示一次，关闭后无法再次查看；请立刻复制到目标电脑运行，如遗失可点击「重置 Token」。
                </p>
              </div>
            </div>
            <button
              type="button"
              onClick={() => setTokenReveal(null)}
              title="我已复制，关闭提示"
              className="w-6 h-6 rounded-[5px] flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23] shrink-0 cursor-pointer"
            >
              <X className="w-3.5 h-3.5" />
            </button>
          </div>

          <div className="flex items-center justify-between gap-2 flex-wrap">
            <div className="inline-flex items-center gap-1 p-0.5 rounded-[8px] bg-[#0c0f13] border border-[#232a34]">
              <button
                type="button"
                onClick={() => setCmdOsTab('windows')}
                className={`px-2.5 py-1 rounded-[6px] text-[11.5px] font-medium transition-colors cursor-pointer ${
                  cmdOsTab === 'windows'
                    ? 'bg-[#171c23] text-[#e6eaf0] border border-[#2f3a48]'
                    : 'text-[#8b95a6] hover:text-[#e6eaf0] border border-transparent'
                }`}
              >
                Windows (PowerShell)
              </button>
              <button
                type="button"
                onClick={() => setCmdOsTab('unix')}
                className={`px-2.5 py-1 rounded-[6px] text-[11.5px] font-medium transition-colors cursor-pointer ${
                  cmdOsTab === 'unix'
                    ? 'bg-[#171c23] text-[#e6eaf0] border border-[#2f3a48]'
                    : 'text-[#8b95a6] hover:text-[#e6eaf0] border border-transparent'
                }`}
              >
                Linux / macOS (Bash)
              </button>
            </div>
            <div className="flex items-center gap-1.5">
              <button
                type="button"
                onClick={() => void handleCopy(tokenReveal.token, 'token')}
                className="h-[28px] px-2.5 rounded-[6px] text-[11.5px] border border-[#232a34] bg-[#0c0f13] hover:border-[#7aa7f7]/50 text-[#98a2b3] hover:text-[#e6eaf0] inline-flex items-center gap-1 cursor-pointer"
              >
                {copiedKey === 'token' ? (
                  <>
                    <Check className="w-3 h-3 text-[#58c08d]" />
                    <span className="text-[#58c08d]">已复制 Token</span>
                  </>
                ) : (
                  <>
                    <KeyRound className="w-3 h-3" />
                    <span>仅复制 Token</span>
                  </>
                )}
              </button>
              <button
                type="button"
                onClick={() => void handleCopy(launchCmd, 'cmd')}
                className="h-[28px] px-3 rounded-[6px] text-[11.5px] font-semibold bg-[#7aa7f7] hover:brightness-105 text-[#07101c] inline-flex items-center gap-1 cursor-pointer"
              >
                {copiedKey === 'cmd' ? (
                  <>
                    <Check className="w-3.5 h-3.5" />
                    <span>已复制命令</span>
                  </>
                ) : (
                  <>
                    <Copy className="w-3.5 h-3.5" />
                    <span>复制启动命令</span>
                  </>
                )}
              </button>
            </div>
          </div>

          <pre className="p-3 rounded-[8px] bg-[#0c0f13] border border-[#232a34] text-[12px] font-mono text-[#e6eaf0] overflow-x-auto whitespace-pre-wrap break-all leading-relaxed select-all">
            {launchCmd}
          </pre>

          <div className="flex items-center justify-between gap-2 text-[11px] text-[#8b95a6]">
            <span>
              提示：连接上线后，配置了「默认总目录」的节点可直接派活并自动建项目子目录；也可在项目「多机目录映射」里单独指定已有仓库路径。
            </span>
            <button
              type="button"
              onClick={() => setTokenReveal(null)}
              className="text-[#98a2b3] hover:text-[#e6eaf0] shrink-0 cursor-pointer"
            >
              我已保存，收起
            </button>
          </div>
        </div>
      )}

      {msg && <div className="text-[12px] text-[#58c08d]">{msg}</div>}
      {err && <div className="text-[12px] text-[#ef7a7a]">{err}</div>}

      {/* Node Cards List */}
      {loading ? (
        <div className="py-10 flex items-center justify-center gap-2 text-[12.5px] text-[#8b95a6]">
          <Loader2 className="w-4 h-4 animate-spin text-[#7aa7f7]" />
          <span>加载节点列表中…</span>
        </div>
      ) : (
        <div className="space-y-2.5">
          {nodes.map((node) => {
            const isOnline = node.isLocal || node.online;
            const isBusy = busyNodeId === node.id;
            const displayName = getNodeDisplayName(node);
            const engines = getOrderedEnginesForNode(node);
            const hasEngines = Array.isArray(node.engines) && node.engines.length > 0;
            const isEditing = editingId === node.id;

            return (
              <div
                key={node.id}
                className={`rounded-[11px] border p-3.5 space-y-3 transition-colors ${
                  isOnline
                    ? 'bg-[#12161c] border-[#232a34]'
                    : 'bg-[#12161c]/70 border-[#232a34]/80'
                }`}
              >
                <div className="flex items-start justify-between gap-3">
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2 flex-wrap">
                      <span
                        className={`w-2 h-2 rounded-full shrink-0 ${
                          isOnline ? 'bg-[#58c08d]' : 'bg-[#64748b]'
                        }`}
                      />
                      {node.isLocal ? (
                        <Laptop className="w-3.5 h-3.5 text-[#8b95a6] shrink-0" />
                      ) : (
                        <Server className="w-3.5 h-3.5 text-[#7aa7f7] shrink-0" />
                      )}
                      {isEditing ? (
                        <div className="inline-flex items-center gap-1.5">
                          <input
                            autoFocus
                            value={editingName}
                            onChange={(e) => setEditingName(e.target.value)}
                            onKeyDown={(e) => {
                              if (e.key === 'Enter') {
                                e.preventDefault();
                                void handleSaveRename(node);
                              } else if (e.key === 'Escape') {
                                setEditingId(null);
                              }
                            }}
                            className="h-[26px] px-2 rounded-[6px] bg-[#0c0f13] border border-[#7aa7f7]/55 text-[12.5px] text-[#e6eaf0] outline-none w-[160px]"
                          />
                          <button
                            type="button"
                            disabled={isBusy}
                            onClick={() => void handleSaveRename(node)}
                            className="h-[26px] px-2 rounded-[6px] text-[11px] bg-[#7aa7f7] text-[#07101c] font-semibold cursor-pointer"
                          >
                            保存
                          </button>
                          <button
                            type="button"
                            onClick={() => setEditingId(null)}
                            className="h-[26px] px-1.5 rounded-[6px] text-[11px] text-[#8b95a6] hover:text-[#e6eaf0] cursor-pointer"
                          >
                            取消
                          </button>
                        </div>
                      ) : (
                        <span className="text-[13.5px] font-semibold text-[#e6eaf0] truncate">
                          {displayName}
                        </span>
                      )}
                      {node.isLocal && (
                        <span className="text-[10px] px-1.5 py-0.5 rounded-full bg-[#171c23] border border-[#2a3340] text-[#98a2b3]">
                          本机 Hub
                        </span>
                      )}
                      <span
                        className={`text-[10.5px] px-2 py-0.5 rounded-full border ${
                          isOnline
                            ? 'bg-[#58c08d]/12 border-[#58c08d]/35 text-[#58c08d]'
                            : 'bg-[#171c23] border-[#232a34] text-[#8b95a6]'
                        }`}
                      >
                        {isOnline ? '在线' : '离线'}
                      </span>
                      {node.runningTurns > 0 && (
                        <span className="text-[10.5px] px-2 py-0.5 rounded-full bg-[#7aa7f7]/12 border border-[#7aa7f7]/35 text-[#7aa7f7] tabular-nums">
                          运行中 {node.runningTurns}
                        </span>
                      )}
                      {!node.isLocal && isOnline && node.updateAvailable && (
                        <button
                          type="button"
                          disabled={isBusy}
                          onClick={() => void handleTriggerUpdate(node)}
                          title="主控端已有更新版本的 agu 二进制，点击立即触发远程热更新（下次重连也会自动更新）"
                          className="text-[10.5px] px-2 py-0.5 rounded-full bg-[#e2b04a]/15 border border-[#e2b04a]/45 text-[#e2b04a] hover:bg-[#e2b04a]/25 inline-flex items-center gap-1 cursor-pointer disabled:opacity-50"
                        >
                          <Download className="w-2.5 h-2.5 shrink-0" />
                          <span>有新版本 · 更新</span>
                        </button>
                      )}
                      {!node.isLocal && isOnline && !node.updateAvailable && node.binarySha256 && (
                        <span
                          title={`远程 agu 与主控端版本一致 (sha256: ${node.binarySha256.slice(0, 12)})`}
                          className="text-[10px] px-1.5 py-0.5 rounded-full bg-[#171c23] border border-[#232a34] text-[#7c8799]"
                        >
                          已同步最新
                        </span>
                      )}
                    </div>

                    <div className="mt-1 flex items-center gap-2 flex-wrap text-[11.5px] text-[#8b95a6] pl-4">
                      {node.os || node.arch ? (
                        <span className="font-mono text-[#98a2b3]">
                          {[node.os, node.arch].filter(Boolean).join('/')}
                        </span>
                      ) : (
                        <span>{node.isLocal ? '当前主机' : '尚未上报系统信息'}</span>
                      )}
                      {node.hostname && (
                        <>
                          <span className="opacity-40">·</span>
                          <span className="font-mono truncate max-w-[200px]">{node.hostname}</span>
                        </>
                      )}
                      {!isOnline && (
                        <>
                          <span className="opacity-40">·</span>
                          <span>{formatLastSeen(node.lastSeenAt)}</span>
                        </>
                      )}
                    </div>
                  </div>

                  {/* Actions for remote nodes */}
                  {!node.isLocal && (
                    <div className="flex items-center gap-1 shrink-0">
                      <button
                        type="button"
                        disabled={isBusy}
                        onClick={() => {
                          setEditingId(node.id);
                          setEditingName(node.name);
                        }}
                        title="重命名节点"
                        className="w-7 h-7 rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23] cursor-pointer disabled:opacity-50"
                      >
                        <Pencil className="w-3.5 h-3.5" />
                      </button>
                      <button
                        type="button"
                        disabled={isBusy}
                        onClick={() => void handleRotateToken(node)}
                        title="重置 Token（生成新的连接命令）"
                        className="h-7 px-2 rounded-[6px] text-[11.5px] border border-[#232a34] bg-[#0c0f13] hover:border-[#e2b04a]/50 text-[#98a2b3] hover:text-[#e2b04a] inline-flex items-center gap-1 cursor-pointer disabled:opacity-50"
                      >
                        <KeyRound className="w-3 h-3" />
                        <span>重置 Token</span>
                      </button>
                      <button
                        type="button"
                        disabled={isBusy}
                        onClick={() => void handleDelete(node)}
                        title="删除此远程节点"
                        className="w-7 h-7 rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#ef7a7a] hover:bg-[#ef7a7a]/10 cursor-pointer disabled:opacity-50"
                      >
                        <Trash2 className="w-3.5 h-3.5" />
                      </button>
                    </div>
                  )}
                </div>

                {/* Detected Engines + Default Engine Selector */}
                <div className="pt-2.5 border-t border-[#232a34]/75 flex items-center justify-between gap-3 flex-wrap">
                  <div className="flex items-center gap-1.5 flex-wrap">
                    <span className="text-[11px] text-[#8b95a6] mr-0.5">已探测引擎：</span>
                    {!hasEngines && !node.isLocal ? (
                      <span className="text-[11px] text-[#7c8799]">等待首次连接后自动上报</span>
                    ) : (
                      engines.map((eng) => (
                        <span
                          key={eng.engine}
                          title={
                            eng.available
                              ? `${engineDisplayName(eng.engine)} 可用${eng.resolvedPath ? ` (${eng.resolvedPath})` : ''}${eng.models?.length ? ` · ${eng.models.length} 个模型` : ''}`
                              : `${engineDisplayName(eng.engine)} 未检测到`
                          }
                          className={`inline-flex items-center gap-1 px-2 py-0.5 rounded-[6px] border text-[11px] font-mono ${
                            eng.available
                              ? 'bg-[#58c08d]/10 border-[#58c08d]/35 text-[#58c08d]'
                              : 'bg-[#0c0f13] border-[#232a34] text-[#64748b]'
                          }`}
                        >
                          {eng.available ? (
                            <CheckCircle2 className="w-3 h-3 shrink-0" />
                          ) : (
                            <XCircle className="w-3 h-3 shrink-0" />
                          )}
                          <span>{engineShortLabel(eng.engine)}</span>
                        </span>
                      ))
                    )}
                  </div>

                  {(() => {
                    const allowedSet = getAllowedEngineSet(node);
                    const allowedOptions = allowedSet
                      ? KNOWN_ENGINES.filter((k) => allowedSet.has(k))
                      : [...KNOWN_ENGINES];
                    return (
                      <div className="flex items-center gap-1.5 shrink-0">
                        <label className="text-[11px] text-[#8b95a6]">默认引擎</label>
                        <select
                          disabled={isBusy}
                          value={node.defaultEngine || ''}
                          onChange={(e) => void handleChangeDefaultEngine(node, e.target.value)}
                          className="h-[28px] px-2 rounded-[6px] bg-[#0c0f13] border border-[#232a34] focus:border-[#7aa7f7]/50 text-[11.5px] font-mono text-[#e6eaf0] outline-none cursor-pointer disabled:opacity-50"
                        >
                          {!node.isLocal && !allowedSet && <option value="">自动</option>}
                          {allowedOptions.map((opt) => (
                            <option key={opt} value={opt}>
                              {opt}
                            </option>
                          ))}
                        </select>
                      </div>
                    );
                  })()}
                </div>

                {/* Allowed CLI Whitelist (prevents selecting unwanted CLIs on this node) */}
                {(() => {
                  const allowedSet = getAllowedEngineSet(node);
                  const isRestricted = Boolean(allowedSet && allowedSet.size < KNOWN_ENGINES.length);
                  return (
                    <div className="pt-2 border-t border-[#232a34]/60 flex items-center justify-between gap-2 flex-wrap">
                      <div className="flex items-center gap-1.5 flex-wrap">
                        <span className="text-[11px] text-[#8b95a6] mr-0.5">允许选择的 CLI：</span>
                        {KNOWN_ENGINES.map((engKey) => {
                          const checked = !allowedSet || allowedSet.has(engKey);
                          const detected = engines.find((e) => e.engine === engKey);
                          const available = !hasEngines && !node.isLocal ? true : Boolean(detected?.available);
                          return (
                            <button
                              key={engKey}
                              type="button"
                              disabled={isBusy}
                              onClick={() => void handleToggleAllowedEngine(node, engKey)}
                              title={
                                checked
                                  ? `点击禁止在此节点选择 ${engKey}（避免误选）`
                                  : `点击允许在此节点选择 ${engKey}`
                              }
                              className={`h-[24px] px-2 rounded-[6px] border text-[11px] font-mono inline-flex items-center gap-1.5 transition-colors cursor-pointer disabled:opacity-50 ${
                                checked
                                  ? 'bg-[#7aa7f7]/12 border-[#7aa7f7]/45 text-[#e6eaf0] hover:bg-[#7aa7f7]/20'
                                  : 'bg-[#0c0f13] border-[#232a34] text-[#64748b] line-through hover:text-[#98a2b3]'
                              }`}
                            >
                              <span
                                className={`w-3 h-3 rounded-[3px] border flex items-center justify-center shrink-0 ${
                                  checked
                                    ? 'bg-[#7aa7f7] border-[#7aa7f7] text-[#07101c]'
                                    : 'border-[#334155]'
                                }`}
                              >
                                {checked && <Check className="w-2 h-2 stroke-[3]" />}
                              </span>
                              <span>{engKey}</span>
                              {!available && (
                                <span className="text-[9.5px] text-[#64748b] no-underline">未装</span>
                              )}
                            </button>
                          );
                        })}
                      </div>
                      {isRestricted ? (
                        <button
                          type="button"
                          disabled={isBusy}
                          onClick={() => void handleResetAllowedEngines(node)}
                          className="text-[11px] text-[#8b95a6] hover:text-[#7aa7f7] shrink-0 cursor-pointer disabled:opacity-50"
                        >
                          恢复全部
                        </button>
                      ) : (
                        <span className="text-[10.5px] text-[#64748b] shrink-0">全部允许</span>
                      )}
                    </div>
                  );
                })()}

                {/* Default Workspace Root for remote nodes */}
                {!node.isLocal && (() => {
                  const wsVal = wsDrafts[node.id] ?? (node.workspaceRoot || '');
                  const wsDirty = wsVal.trim() !== (node.workspaceRoot || '').trim();
                  const wsPlaceholder =
                    (node.os || '').toLowerCase() === 'windows'
                      ? '设置默认总目录，例如 D:\\AGU-Work（未映射项目自动在此下建子目录）'
                      : (node.os || '').toLowerCase() === 'linux' || (node.os || '').toLowerCase() === 'darwin'
                        ? '设置默认总目录，例如 /home/dev/work（未映射项目自动在此下建子目录）'
                        : '设置默认总目录，例如 D:\\AGU-Work 或 /home/dev/work';
                  return (
                    <div className="pt-2 border-t border-[#232a34]/60 flex items-center gap-2">
                      <span className="text-[11px] text-[#8b95a6] shrink-0">默认总目录：</span>
                      <input
                        value={wsVal}
                        disabled={isBusy}
                        onChange={(e) =>
                          setWsDrafts((prev) => ({ ...prev, [node.id]: e.target.value }))
                        }
                        onKeyDown={(e) => {
                          if (e.key === 'Enter' && wsDirty) {
                            e.preventDefault();
                            void handleSaveWorkspaceRoot(node);
                          }
                        }}
                        placeholder={wsPlaceholder}
                        className="flex-1 min-w-0 h-[28px] px-2.5 rounded-[6px] bg-[#0c0f13] border border-[#232a34] focus:border-[#7aa7f7]/55 outline-none text-[11.5px] font-mono text-[#e6eaf0] placeholder:text-[#64748b] disabled:opacity-50"
                      />
                      <button
                        type="button"
                        disabled={isBusy || !wsDirty}
                        onClick={() => void handleSaveWorkspaceRoot(node)}
                        className="h-[28px] px-2.5 rounded-[6px] text-[11px] font-medium bg-[#171c23] hover:bg-[#1e2630] border border-[#2f3a48] hover:border-[#7aa7f7]/50 text-[#e6eaf0] disabled:opacity-40 inline-flex items-center gap-1 shrink-0 cursor-pointer disabled:cursor-default"
                      >
                        <Save className="w-3 h-3 text-[#7aa7f7]" />
                        <span>保存</span>
                      </button>
                    </div>
                  );
                })()}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}

/* Reusable Multi-Machine Directory Mapping Editor for ProjectModal (edit) & SettingsModal (项目通用) */
export function ProjectNodeRootsEditor({
  project,
  nodes: nodesProp,
  draftRoots: controlledDraft,
  onDraftChange,
  onRootsSaved,
  onGoToNodesTab,
}: {
  project: Project;
  nodes?: NodeInfo[];
  draftRoots?: Record<string, string>;
  onDraftChange?: (next: Record<string, string>) => void;
  onRootsSaved?: (projectId: string, roots: Record<string, string>) => void;
  onGoToNodesTab?: () => void;
}) {
  const [nodes, setNodes] = useState<NodeInfo[]>(nodesProp || []);
  const [savedRoots, setSavedRoots] = useState<Record<string, string>>(project.nodeRoots || {});
  const [internalDraft, setInternalDraft] = useState<Record<string, string>>(project.nodeRoots || {});
  const [loading, setLoading] = useState(true);
  const [savingNodeId, setSavingNodeId] = useState<string | null>(null);
  const [savedToastId, setSavedToastId] = useState<string | null>(null);
  const [err, setErr] = useState('');

  const draft = controlledDraft ?? internalDraft;
  const setDraft = (updater: Record<string, string> | ((prev: Record<string, string>) => Record<string, string>)) => {
    const next = typeof updater === 'function' ? updater(draft) : updater;
    setInternalDraft(next);
    onDraftChange?.(next);
  };

  useEffect(() => {
    if (nodesProp && nodesProp.length > 0) {
      setNodes(nodesProp);
    }
  }, [nodesProp]);

  useEffect(() => {
    let active = true;
    setLoading(true);
    setErr('');
    Promise.all([
      nodesProp && nodesProp.length > 0 ? Promise.resolve(nodesProp) : api.listNodes().catch(() => []),
      api.getProjectNodeRoots(project.id).catch(() => project.nodeRoots || {}),
    ])
      .then(([nodeList, rootsMap]) => {
        if (!active) return;
        setNodes(nodeList);
        const cleanRoots = rootsMap || {};
        setSavedRoots(cleanRoots);
        setInternalDraft(cleanRoots);
        onDraftChange?.(cleanRoots);
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [project.id]);

  const remoteNodes = useMemo(
    () => sortNodes(nodes).filter((n) => !n.isLocal && n.id !== 'local'),
    [nodes],
  );

  const handleSaveOne = async (nodeId: string) => {
    setSavingNodeId(nodeId);
    setErr('');
    try {
      const nextVal = (draft[nodeId] || '').trim();
      const updatedMap = await api.setProjectNodeRoot(project.id, nodeId, nextVal);
      setSavedRoots(updatedMap);
      setDraft((prev) => ({ ...prev, [nodeId]: updatedMap[nodeId] || '' }));
      onRootsSaved?.(project.id, updatedMap);
      setSavedToastId(nodeId);
      window.setTimeout(() => setSavedToastId((cur) => (cur === nodeId ? null : cur)), 2000);
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : '保存目录映射失败');
    } finally {
      setSavingNodeId(null);
    }
  };

  const placeholderForNode = (n: NodeInfo) => {
    const os = (n.os || '').toLowerCase();
    if (os === 'windows') return '例如：D:\\AI\\YMXC';
    if (os === 'linux' || os === 'darwin') return '例如：/home/dev/YMXC';
    return '例如：D:\\AI\\YMXC 或 /home/dev/YMXC';
  };

  return (
    <div className="space-y-2.5">
      <div className="flex items-center justify-between gap-2">
        <div>
          <h4 className="text-[13px] font-semibold text-[#e6eaf0] flex items-center gap-1.5">
            <FolderGit2 className="w-3.5 h-3.5 text-[#7aa7f7]" />
            <span>多机目录映射</span>
          </h4>
          <p className="text-[11.5px] text-[#8b95a6] mt-0.5">
            为每台远程节点配置本项目在该电脑上的本地绝对路径，派发会话到远程机器时将自动切换至对应目录。
          </p>
        </div>
        {onGoToNodesTab && (
          <button
            type="button"
            onClick={onGoToNodesTab}
            className="shrink-0 px-2.5 py-1 rounded-[6px] text-[11px] bg-[#171c23] border border-[#232a34] hover:border-[#7aa7f7]/50 text-[#98a2b3] hover:text-[#e6eaf0] cursor-pointer"
          >
            管理节点
          </button>
        )}
      </div>

      {loading ? (
        <div className="py-4 flex items-center gap-2 text-[12px] text-[#8b95a6]">
          <Loader2 className="w-3.5 h-3.5 animate-spin text-[#7aa7f7]" />
          <span>读取节点目录映射…</span>
        </div>
      ) : remoteNodes.length === 0 ? (
        <div className="rounded-[9px] border border-[#232a34] bg-[#12161c] px-3.5 py-3 text-[12px] text-[#8b95a6] flex items-center justify-between gap-3">
          <span>尚未添加远程节点。添加其他电脑后，可在此映射每台机器上的项目目录。</span>
          {onGoToNodesTab && (
            <button
              type="button"
              onClick={onGoToNodesTab}
              className="shrink-0 px-2.5 py-1 rounded-[6px] text-[11.5px] bg-[#7aa7f7]/15 border border-[#7aa7f7]/40 text-[#7aa7f7] hover:bg-[#7aa7f7]/25 cursor-pointer"
            >
              去添加节点
            </button>
          )}
        </div>
      ) : (
        <div className="space-y-2">
          {remoteNodes.map((n) => {
            const val = draft[n.id] ?? '';
            const savedVal = savedRoots[n.id] ?? '';
            const autoDir = deriveNodeProjectDir(project, n);
            const isDirty = val.trim() !== savedVal.trim();
            const isSaving = savingNodeId === n.id;
            const justSaved = savedToastId === n.id;

            return (
              <div
                key={n.id}
                className="rounded-[9px] border border-[#232a34] bg-[#12161c] p-3 space-y-2"
              >
                <div className="flex items-center justify-between gap-2 text-[12px]">
                  <div className="flex items-center gap-1.5 min-w-0">
                    <span
                      className={`w-1.5 h-1.5 rounded-full shrink-0 ${
                        n.online ? 'bg-[#58c08d]' : 'bg-[#64748b]'
                      }`}
                    />
                    <Server className="w-3.5 h-3.5 text-[#7aa7f7] shrink-0" />
                    <span className="font-medium text-[#e6eaf0] truncate">{n.name}</span>
                    {n.os && (
                      <span className="text-[10.5px] font-mono text-[#8b95a6] shrink-0">
                        {[n.os, n.arch].filter(Boolean).join('/')}
                      </span>
                    )}
                  </div>
                  <span
                    className={`text-[10.5px] shrink-0 ${
                      justSaved
                        ? 'text-[#58c08d]'
                        : isDirty
                          ? 'text-[#e2b04a]'
                          : savedVal
                            ? 'text-[#8b95a6]'
                            : autoDir
                              ? 'text-[#7aa7f7]'
                              : 'text-[#e2b04a]/80'
                    }`}
                  >
                    {justSaved
                      ? '已保存 ✓'
                      : isDirty
                        ? '未保存'
                        : savedVal
                          ? '已映射'
                          : autoDir
                            ? '总目录自动创建'
                            : '未配置'}
                  </span>
                </div>
                <div className="flex items-center gap-2">
                  <div className="relative flex-1 min-w-0">
                    <Terminal className="w-3.5 h-3.5 text-[#7c8799] absolute left-2.5 top-1/2 -translate-y-1/2 pointer-events-none" />
                    <input
                      value={val}
                      onChange={(e) => setDraft((prev) => ({ ...prev, [n.id]: e.target.value }))}
                      onKeyDown={(e) => {
                        if (e.key === 'Enter' && isDirty) {
                          e.preventDefault();
                          void handleSaveOne(n.id);
                        }
                      }}
                      placeholder={autoDir ? `留空将自动使用并创建：${autoDir}` : placeholderForNode(n)}
                      className="w-full pl-8 pr-2.5 py-1.5 rounded-[7px] bg-[#0c0f13] border border-[#232a34] focus:border-[#7aa7f7]/55 outline-none text-[12px] font-mono text-[#e6eaf0] placeholder:text-[#64748b]"
                    />
                  </div>
                  <button
                    type="button"
                    disabled={isSaving || !isDirty}
                    onClick={() => void handleSaveOne(n.id)}
                    className="h-[32px] px-3 rounded-[7px] text-[11.5px] font-medium bg-[#171c23] hover:bg-[#1e2630] border border-[#2f3a48] hover:border-[#7aa7f7]/50 text-[#e6eaf0] disabled:opacity-40 inline-flex items-center gap-1 shrink-0 cursor-pointer disabled:cursor-default"
                  >
                    {isSaving ? (
                      <Loader2 className="w-3 h-3 animate-spin" />
                    ) : (
                      <Save className="w-3 h-3 text-[#7aa7f7]" />
                    )}
                    <span>保存</span>
                  </button>
                </div>
              </div>
            );
          })}
        </div>
      )}
      {err && <div className="text-[12px] text-[#ef7a7a]">{err}</div>}
    </div>
  );
}
