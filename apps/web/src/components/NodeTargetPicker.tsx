import { useEffect, useMemo, useRef, useState } from 'react';
import {
  AlertTriangle,
  Check,
  ChevronDown,
  FolderX,
  Laptop,
  Server,
  Settings2,
} from 'lucide-react';
import type { NodeInfo, Project, SystemStatus, Thread } from '../types';
import {
  engineDisplayName,
  engineShortLabel,
  engineTextClass,
  ensureNodesWithLocal,
  getEffectiveThreadTarget,
  getNodeDisplayName,
  getSelectableEnginesForNode,
  isProjectRootMapped,
  shouldShowThreadBadge,
} from '../nodes';

export function ThreadTargetBadge({
  thread,
  nodes,
  systemStatus,
  project,
  alwaysShow = false,
}: {
  thread: Pick<Thread, 'nodeId' | 'engine'>;
  nodes: NodeInfo[];
  systemStatus?: SystemStatus;
  project?: Project | null;
  alwaysShow?: boolean;
}) {
  if (!alwaysShow && !shouldShowThreadBadge(thread, nodes, systemStatus)) {
    return null;
  }
  const target = getEffectiveThreadTarget(thread, nodes, systemStatus);
  const unmapped = target.isRemote && !isProjectRootMapped(project, target.nodeId, nodes);
  const offline = target.isRemote && !target.online;

  return (
    <span
      title={
        offline
          ? `远程节点「${target.nodeName}」当前离线 · 引擎 ${engineDisplayName(target.engine)}`
          : unmapped
            ? `节点「${target.nodeName}」尚未配置本项目本地目录映射`
            : `执行节点：${target.nodeName} · 引擎：${engineDisplayName(target.engine)}`
      }
      className={`inline-flex items-center gap-1 px-1.5 py-[1px] rounded-[5px] border text-[10px] leading-[1.45] whitespace-nowrap shrink-0 max-w-[168px] ${
        offline
          ? 'bg-[#ef7a7a]/10 border-[#ef7a7a]/35 text-[#ef7a7a]'
          : target.isRemote
            ? 'bg-[#7aa7f7]/10 border-[#7aa7f7]/35 text-[#cfd6e2]'
            : target.engine === 'claude'
              ? 'bg-[#e09f67]/10 border-[#e09f67]/35 text-[#e09f67]'
              : target.engine === 'codex'
                ? 'bg-[#38bdf8]/10 border-[#38bdf8]/35 text-[#38bdf8]'
                : target.engine === 'gemini-cli'
                ? 'bg-[#58c08d]/10 border-[#58c08d]/35 text-[#58c08d]'
                : 'bg-[#171c23] border-[#232a34] text-[#98a2b3]'
      }`}
    >
      <span
        className={`w-1.5 h-1.5 rounded-full shrink-0 ${
          offline ? 'bg-[#ef7a7a]' : target.isRemote ? 'bg-[#58c08d]' : 'bg-[#8b95a6]'
        }`}
      />
      <span className="truncate">{target.nodeName}</span>
      <span className="opacity-50">·</span>
      <span className={`font-mono shrink-0 ${offline ? 'text-[#ef7a7a]' : engineTextClass(target.engine)}`}>
        {engineShortLabel(target.engine)}
      </span>
      {unmapped && !offline && <FolderX className="w-2.5 h-2.5 text-[#e2b04a] shrink-0" />}
    </span>
  );
}

interface NodeTargetPickerProps {
  nodeId: string;
  engine: string;
  nodes: NodeInfo[];
  systemStatus?: SystemStatus;
  project?: Project | null;
  disabled?: boolean;
  compact?: boolean;
  onChange: (target: { nodeId: string; engine: string }) => Promise<void> | void;
  onManageNodes?: () => void;
}

export function NodeTargetPicker({
  nodeId,
  engine,
  nodes,
  systemStatus,
  project,
  disabled = false,
  compact = true,
  onChange,
  onManageNodes,
}: NodeTargetPickerProps) {
  const [open, setOpen] = useState(false);
  const [saving, setSaving] = useState(false);
  const [popoverPos, setPopoverPos] = useState<{ left: number; top?: number; bottom?: number } | null>(
    null,
  );
  const rootRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);

  const allNodes = useMemo(
    () => ensureNodesWithLocal(nodes, systemStatus),
    [nodes, systemStatus],
  );
  const target = useMemo(
    () => getEffectiveThreadTarget({ nodeId, engine }, allNodes, systemStatus),
    [nodeId, engine, allNodes, systemStatus],
  );
  const unmapped = target.isRemote && !isProjectRootMapped(project, target.nodeId, allNodes);
  const offline = target.isRemote && !target.online;

  useEffect(() => {
    if (!open) {
      setPopoverPos(null);
      return;
    }
    const updatePos = () => {
      const rect = triggerRef.current?.getBoundingClientRect();
      if (!rect) return;
      const menuW = 304;
      const vw = window.innerWidth;
      const vh = window.innerHeight;
      const left = Math.max(12, Math.min(rect.left, vw - menuW - 12));
      const spaceBelow = vh - rect.bottom;
      if (spaceBelow >= 280 || rect.top < 260) {
        setPopoverPos({ left, top: Math.min(vh - 48, rect.bottom + 6) });
      } else {
        setPopoverPos({ left, bottom: Math.max(12, vh - rect.top + 6) });
      }
    };
    updatePos();
    const onOutside = (e: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation();
        setOpen(false);
      }
    };
    window.addEventListener('resize', updatePos);
    document.addEventListener('mousedown', onOutside);
    window.addEventListener('keydown', onKey, true);
    return () => {
      window.removeEventListener('resize', updatePos);
      document.removeEventListener('mousedown', onOutside);
      window.removeEventListener('keydown', onKey, true);
    };
  }, [open]);

  const handleSelect = async (nextNodeId: string, nextEngine: string) => {
    if (disabled || saving) return;
    setOpen(false);
    if (nextNodeId === target.nodeId && nextEngine === target.engine) return;
    setSaving(true);
    try {
      await onChange({ nodeId: nextNodeId, engine: nextEngine });
    } finally {
      setSaving(false);
    }
  };

  return (
    <div ref={rootRef} className="relative inline-flex items-center min-w-0 max-w-full">
      <button
        ref={triggerRef}
        type="button"
        disabled={disabled || saving}
        onClick={() => setOpen((v) => !v)}
        title={
          offline
            ? `远程节点「${target.nodeName}」当前离线，点击切换执行节点与引擎`
            : unmapped
              ? `远程节点「${target.nodeName}」未配置本项目目录映射，点击切换或前往配置`
              : `执行目标：${target.nodeName} · ${engineDisplayName(target.engine)}（点击切换节点或引擎）`
        }
        className={`inline-flex items-center gap-1.5 min-w-0 max-w-full rounded-[7px] border whitespace-nowrap transition-colors cursor-pointer disabled:opacity-60 disabled:cursor-default ${
          compact ? 'px-2 py-0.5 text-[11.5px]' : 'px-2.5 py-1.5 text-[12px]'
        } ${
          offline
            ? 'bg-[#ef7a7a]/10 border-[#ef7a7a]/40 text-[#ef7a7a] hover:bg-[#ef7a7a]/15'
            : unmapped
              ? 'bg-[#e2b04a]/10 border-[#e2b04a]/40 text-[#e6eaf0] hover:bg-[#e2b04a]/15'
              : target.isRemote
                ? open
                  ? 'bg-[#7aa7f7]/18 border-[#7aa7f7]/60 text-[#eef3fa]'
                  : 'bg-[#7aa7f7]/10 border-[#7aa7f7]/35 text-[#e6eaf0] hover:border-[#7aa7f7]/55'
                : open
                  ? 'bg-[#1b222c] border-[#344050] text-[#eef3fa]'
                  : 'bg-[#12161c] border-[#232a34] text-[#cfd6e2] hover:border-[#344050] hover:text-[#eef3fa]'
        }`}
      >
        <span
          className={`w-1.5 h-1.5 rounded-full shrink-0 ${
            offline ? 'bg-[#ef7a7a]' : 'bg-[#58c08d]'
          }`}
        />
        {target.isRemote ? (
          <Server className="w-3 h-3 text-[#7aa7f7] shrink-0" />
        ) : (
          <Laptop className="w-3 h-3 text-[#8b95a6] shrink-0" />
        )}
        <span className="font-medium truncate max-w-[100px]">{target.nodeName}</span>
        <span className="opacity-45">·</span>
        <span className={`font-mono shrink-0 ${offline ? 'text-[#ef7a7a]' : engineTextClass(target.engine)}`}>
          {engineShortLabel(target.engine)}
        </span>
        {offline && <span className="text-[10px] text-[#ef7a7a] shrink-0">离线</span>}
        {!offline && unmapped && <AlertTriangle className="w-3 h-3 text-[#e2b04a] shrink-0" />}
        {!disabled && (
          <ChevronDown
            className={`w-3 h-3 text-[#8b95a6] shrink-0 transition-transform ${open ? 'rotate-180' : ''}`}
          />
        )}
      </button>

      {open && (
        <div
          style={
            popoverPos
              ? {
                  left: `${popoverPos.left}px`,
                  ...(popoverPos.top !== undefined ? { top: `${popoverPos.top}px` } : {}),
                  ...(popoverPos.bottom !== undefined ? { bottom: `${popoverPos.bottom}px` } : {}),
                }
              : undefined
          }
          className="fixed z-[75] w-[304px] max-w-[calc(100vw-24px)] rounded-[12px] border border-[#2a3340] bg-[#14181f]/98 backdrop-blur-md shadow-[0_18px_48px_rgba(0,0,0,0.68)] py-1.5 text-[12px]"
        >
          <div className="px-3 py-1.5 text-[11px] font-medium text-[#8b95a6] flex items-center justify-between border-b border-[#232a34]/80">
            <span>执行节点与引擎</span>
            <span className="text-[10px] text-[#7c8799]">
              在线 {allNodes.filter((n) => n.isLocal || n.online).length}/{allNodes.length}
            </span>
          </div>
          <div className="max-h-[340px] overflow-y-auto px-1.5 py-1 space-y-2">
            {allNodes.map((n) => {
              const nOnline = n.isLocal || n.online;
              const nName = getNodeDisplayName(n, n.id);
              const nUnmapped = !n.isLocal && !isProjectRootMapped(project, n.id, allNodes);
              const engines = getSelectableEnginesForNode(n);
              const hasDetectedList = Array.isArray(n.engines) && n.engines.length > 0;
              return (
                <div key={n.id} className="space-y-0.5">
                  <div className="px-2 pt-1 pb-0.5 flex items-center gap-1.5 text-[11px]">
                    <span
                      className={`w-1.5 h-1.5 rounded-full shrink-0 ${
                        nOnline ? 'bg-[#58c08d]' : 'bg-[#64748b]'
                      }`}
                    />
                    {n.isLocal ? (
                      <Laptop className="w-3 h-3 text-[#8b95a6] shrink-0" />
                    ) : (
                      <Server className="w-3 h-3 text-[#7aa7f7] shrink-0" />
                    )}
                    <span className="font-semibold text-[#e6eaf0] truncate">{nName}</span>
                    {n.os && (
                      <span className="text-[10px] font-mono text-[#7c8799] shrink-0">
                        {n.os}
                      </span>
                    )}
                    <span className="ml-auto flex items-center gap-1 shrink-0">
                      {nUnmapped && (
                        <span
                          title="此项目尚未在该节点配置本地目录路径"
                          className="text-[9.5px] px-1.5 py-0.5 rounded bg-[#e2b04a]/12 text-[#e2b04a] border border-[#e2b04a]/30"
                        >
                          未映射目录
                        </span>
                      )}
                      {!nOnline && (
                        <span className="text-[9.5px] px-1.5 py-0.5 rounded bg-[#171c23] text-[#8b95a6] border border-[#232a34]">
                          离线
                        </span>
                      )}
                    </span>
                  </div>
                  {engines.map((eng) => {
                    const isSelected = target.nodeId === n.id && target.engine === eng.engine;
                    const unavailable = hasDetectedList && !eng.available;
                    const isDefault = n.defaultEngine === eng.engine;
                    return (
                      <button
                        key={`${n.id}:${eng.engine}`}
                        type="button"
                        disabled={unavailable && !isSelected}
                        onClick={() => void handleSelect(n.id, eng.engine)}
                        title={
                          unavailable
                            ? `节点「${nName}」未检测到 ${eng.engine}`
                            : `切换到 ${nName} · ${engineDisplayName(eng.engine)}`
                        }
                        className={`w-full pl-5 pr-2.5 py-1.5 rounded-[7px] flex items-center gap-2 text-left transition-colors ${
                          isSelected
                            ? 'bg-[#212936] text-[#eef3fa] cursor-pointer'
                            : unavailable
                              ? 'text-[#64748b] opacity-55 cursor-not-allowed'
                              : 'text-[#cfd6e2] hover:bg-[#1a2029] cursor-pointer'
                        }`}
                      >
                        <span
                          className={`font-mono text-[11.5px] font-medium shrink-0 ${
                            unavailable ? 'text-[#64748b]' : engineTextClass(eng.engine)
                          }`}
                        >
                          {engineShortLabel(eng.engine)}
                        </span>
                        <span className="text-[11.5px] text-[#98a2b3] truncate">
                          {engineDisplayName(eng.engine)}
                        </span>
                        {isDefault && !unavailable && (
                          <span className="text-[9.5px] px-1 py-0.2 rounded bg-[#0c0f13] border border-[#232a34] text-[#8b95a6] shrink-0">
                            默认
                          </span>
                        )}
                        <span className="ml-auto flex items-center gap-1 shrink-0">
                          {unavailable ? (
                            <span className="text-[10px] text-[#64748b]">未安装</span>
                          ) : isSelected ? (
                            <Check className="w-3.5 h-3.5 text-[#7aa7f7]" />
                          ) : null}
                        </span>
                      </button>
                    );
                  })}
                </div>
              );
            })}
          </div>
          {onManageNodes && (
            <div className="mt-1 pt-1.5 px-1.5 border-t border-[#232a34]/80">
              <button
                type="button"
                onClick={() => {
                  setOpen(false);
                  onManageNodes();
                }}
                className="w-full px-2.5 py-1.5 rounded-[7px] flex items-center gap-1.5 text-[11.5px] text-[#98a2b3] hover:text-[#e6eaf0] hover:bg-[#1a2029] transition-colors cursor-pointer"
              >
                <Settings2 className="w-3.5 h-3.5 text-[#7aa7f7] shrink-0" />
                <span>管理节点与多机目录映射…</span>
              </button>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
