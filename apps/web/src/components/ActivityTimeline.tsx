import { useEffect, useState } from 'react';
import {
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  FileCode2,
  FilePenLine,
  Loader2,
  Plug,
  Search,
  Sparkles,
  Terminal,
  XCircle,
} from 'lucide-react';
import type { Activity, ActivitySummary, ThreadStatus } from '../types';
import { parseJSONSafe } from '../api';

interface ActivityTimelineProps {
  threadId?: string;
  activities: Activity[];
  activitySummary?: ActivitySummary;
  activitiesLoaded?: boolean;
  loadingActivities?: boolean;
  onLoadMoreActivities?: () => Promise<void>;
  liveThought?: string;
  isRunning?: boolean;
  threadStatus?: ThreadStatus;
  durationLabel?: string;
  engineLabel?: string;
  onOpenFile?: (path: string) => void;
}

const kindMeta: Record<string, { label: string; icon: typeof FileCode2; pill: string }> = {
  read: { label: '读取', icon: FileCode2, pill: 'bg-[#7aa7f7]/12 text-[#7aa7f7]' },
  edit: { label: '修改', icon: FilePenLine, pill: 'bg-[#7aa7f7]/12 text-[#7aa7f7]' },
  command: { label: '命令', icon: Terminal, pill: 'bg-[#e2b04a]/12 text-[#e2b04a]' },
  search: { label: '检索', icon: Search, pill: 'bg-[#7aa7f7]/12 text-[#7aa7f7]' },
  mcp: { label: 'MCP', icon: Plug, pill: 'bg-[#58c08d]/12 text-[#58c08d]' },
  thought: { label: '思考', icon: Sparkles, pill: 'bg-[#171c23] text-[#98a2b3]' },
  other: { label: '步骤', icon: Sparkles, pill: 'bg-[#171c23] text-[#98a2b3]' },
};

function normalizePathText(raw: string): string {
  let p = raw.trim();
  if (p.toLowerCase().startsWith('file:///')) {
    p = p.slice('file:///'.length);
  }
  if (/^\/[A-Za-z]:/.test(p)) {
    p = p.slice(1);
  }
  return p.replace(/\\/g, '/');
}

export function formatLocationLabel(loc: string): string {
  const norm = normalizePathText(loc);
  if (/^[A-Za-z]:\//.test(norm) || norm.startsWith('/')) {
    const parts = norm.split('/').filter(Boolean);
    return parts.length >= 2 ? parts.slice(-1)[0] : norm;
  }
  return norm;
}

function unescapeJSONFragment(s: string): string {
  return s.replace(/\\(r\\n|[nrt"\\]|u[0-9a-fA-F]{4})/g, (m, esc: string) => {
    switch (esc) {
      case 'r\\n':
        return '\n';
      case 'n':
        return '\n';
      case 'r':
        return '\n';
      case 't':
        return '\t';
      case '"':
        return '"';
      case '\\':
        return '\\';
      default:
        if (esc.startsWith('u')) {
          return String.fromCharCode(parseInt(esc.slice(1), 16));
        }
        return m;
    }
  });
}

function stripCommandHeader(raw: string): string {
  const text = raw.replace(/\r\n/g, '\n').replace(/\r/g, '\n').trim();
  if (!text.startsWith('Created At:')) return text;
  let exitNote = '';
  for (const line of text.split('\n')) {
    const l = line.trim();
    if (l.startsWith('Command exited with code ') && l !== 'Command exited with code 0.') {
      exitNote = `[${l.replace(/\.$/, '')}]\n`;
      break;
    }
  }
  const idx = text.indexOf('Command output:');
  if (idx >= 0) {
    const body = text.slice(idx + 'Command output:'.length).trim();
    if (body) return exitNote + body;
  }
  return text;
}

function parseJSONObjectLoose(raw: string): Record<string, unknown> | null {
  const s = raw.trim();
  if (!s.startsWith('{')) return null;
  try {
    const parsed = JSON.parse(s);
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return parsed as Record<string, unknown>;
    }
  } catch {
    // ignore truncated JSON
  }
  return null;
}

function extractLooseField(raw: string, fieldNames: string[]): string {
  const obj = parseJSONObjectLoose(raw);
  if (obj) {
    const entries = Object.entries(obj);
    for (const key of fieldNames) {
      const hit = entries.find(([k]) => k.toLowerCase() === key.toLowerCase());
      if (hit && hit[1] !== null && hit[1] !== undefined) {
        const val = String(hit[1]).trim();
        if (val) return val;
      }
    }
  }
  const trimmed = raw.trim();
  for (const key of fieldNames) {
    const re = new RegExp(`"${key}"\\s*:\\s*"((?:[^"\\\\]|\\\\.)*)`, 'i');
    const m = trimmed.match(re);
    if (m && m[1]) {
      return unescapeJSONFragment(m[1]).trim();
    }
  }
  return '';
}

export function formatActivityTitle(act: Activity, locs: string[]): string {
  const title = (act.title || '').trim();
  if (act.kind === 'command' && title.length > 72 && act.inputSummary) {
    const summary = extractLooseField(act.inputSummary, ['toolSummary', 'tool_summary']);
    if (summary) return summary;
  }
  if (/^File\s+\/?[A-Za-z]:/i.test(title)) {
    const pathPart = title.replace(/^File\s+/i, '');
    return `读取 ${formatLocationLabel(pathPart)}`;
  }
  if (act.kind === 'read' && locs.length > 0 && title.startsWith('File ')) {
    return `读取 ${formatLocationLabel(locs[0])}`;
  }
  if (title.startsWith('Run mcp_agu_')) {
    return `调用 MCP · ${title.slice('Run mcp_agu_'.length)}`;
  }
  return title || kindMeta[act.kind]?.label || '执行步骤';
}

function formatInputSummary(act: Activity, locs: string[]): string {
  const raw = (act.inputSummary || '').trim();
  if (!raw) return '';
  let text = raw;
  if (raw.startsWith('{')) {
    const extracted = extractLooseField(raw, [
      'CommandLine',
      'command',
      'cmd',
      'Path',
      'path',
      'file_path',
      'filePath',
      'Query',
      'query',
      'Pattern',
      'pattern',
      'url',
      'toolSummary',
      'tool_summary',
    ]);
    if (extracted) {
      text = extracted;
    }
  }
  if (act.kind === 'read' && locs.length > 0) {
    const normIn = normalizePathText(text).toLowerCase();
    const normLoc = normalizePathText(locs[0]).toLowerCase();
    if (normIn === normLoc || normIn.endsWith('/' + normLoc)) {
      return '';
    }
  }
  return text;
}

function formatOutputSummary(raw?: string): string {
  const s = (raw || '').trim();
  if (!s) return '';
  if (s.startsWith('{')) {
    const extracted = extractLooseField(s, ['output', 'text', 'content', 'result', 'message', 'error']);
    if (extracted) {
      return stripCommandHeader(extracted);
    }
  }
  return stripCommandHeader(s);
}

export function ActivityTimeline({
  threadId,
  activities,
  activitySummary,
  activitiesLoaded = true,
  loadingActivities = false,
  onLoadMoreActivities,
  liveThought,
  isRunning,
  threadStatus,
  durationLabel,
  engineLabel,
  onOpenFile,
}: ActivityTimelineProps) {
  const [expanded, setExpanded] = useState(false);
  const [expandedOutputs, setExpandedOutputs] = useState<Record<string, boolean>>({});

  useEffect(() => {
    setExpanded(false);
    setExpandedOutputs({});
  }, [threadId]);

  const totalCount = Math.max(activitySummary?.total || 0, activities.length);

  if (totalCount === 0 && !liveThought) {
    return null;
  }

  const runningAct = isRunning ? [...activities].reverse().find((a) => a.status === 'running') : undefined;
  const localCounts = activities.reduce<Record<string, number>>((acc, a) => {
    acc[a.kind] = (acc[a.kind] || 0) + 1;
    return acc;
  }, {});
  const isSessionFailed = threadStatus === 'failed' || threadStatus === 'blocked';
  const counts = {
    read: Math.max(activitySummary?.read || 0, localCounts.read || 0),
    edit: Math.max(activitySummary?.edit || 0, localCounts.edit || 0),
    command: Math.max(activitySummary?.command || 0, localCounts.command || 0),
    search: Math.max(activitySummary?.search || 0, localCounts.search || 0),
    mcp: Math.max(activitySummary?.mcp || 0, localCounts.mcp || 0),
  };

  const summaryParts: string[] = [];
  if (counts.read) summaryParts.push(`读取 ${counts.read}`);
  if (counts.edit) summaryParts.push(`修改 ${counts.edit}`);
  if (counts.command) summaryParts.push(`命令 ${counts.command}`);
  if (counts.search) summaryParts.push(`检索 ${counts.search}`);
  if (counts.mcp) summaryParts.push(`MCP ${counts.mcp}`);
  if (summaryParts.length === 0 && totalCount > 0) {
    summaryParts.push(`${totalCount} 步`);
  }

  const runningLocs = runningAct ? parseJSONSafe<string[]>(runningAct.locations, []) : [];
  const activeHeadline = runningAct
    ? `正在执行 · ${formatActivityTitle(runningAct, runningLocs)}`
    : isRunning
      ? `${engineLabel || '工作会话'} 正在推进…`
      : `执行过程 · ${summaryParts.join(' · ')}`;

  const toggleLabel = expanded
    ? '收起详情'
    : totalCount > 0
      ? `详情 ${totalCount} 步`
      : '查看思考';

  const handleToggle = () => {
    const next = !expanded;
    setExpanded(next);
    if (next && !activitiesLoaded && !loadingActivities && onLoadMoreActivities) {
      void onLoadMoreActivities();
    }
  };

  const hasMoreSteps = !activitiesLoaded && activities.length < totalCount;

  return (
    <div className="my-3 rounded-[9px] bg-[#12161c]/80 border border-[#232a34] overflow-hidden">
      <button
        type="button"
        onClick={handleToggle}
        className="w-full flex items-center gap-2 px-3 py-2 text-left cursor-pointer hover:bg-[#171c23]/70 transition-colors"
      >
        <span className="shrink-0">
          {runningAct || isRunning ? (
            <Loader2 className="w-3.5 h-3.5 text-[#7aa7f7] animate-spin" />
          ) : isSessionFailed ? (
            <XCircle className="w-3.5 h-3.5 text-[#ef7a7a]" />
          ) : (
            <CheckCircle2 className="w-3.5 h-3.5 text-[#58c08d]" />
          )}
        </span>
        <div className="min-w-0 flex-1 flex items-center gap-2">
          <span className="text-[12px] text-[#98a2b3] truncate">{activeHeadline}</span>
          {summaryParts.length > 0 && (isRunning || runningAct) && (
            <span className="hidden sm:inline text-[11px] text-[#8b95a6] shrink-0">
              · {summaryParts.join(' · ')}
            </span>
          )}
        </div>
        {durationLabel && (
          <span className="text-[11px] text-[#8b95a6] tabular-nums shrink-0">
            {isRunning ? durationLabel : `用时 ${durationLabel}`}
          </span>
        )}
        <span className="text-[11px] text-[#8b95a6] shrink-0">{toggleLabel}</span>
        {expanded ? (
          <ChevronDown className="w-3.5 h-3.5 text-[#8b95a6] shrink-0" />
        ) : (
          <ChevronRight className="w-3.5 h-3.5 text-[#8b95a6] shrink-0" />
        )}
      </button>

      {expanded && (
        <div className="px-3.5 pb-3.5 pt-2.5 border-t border-[#232a34] space-y-3 max-h-[420px] overflow-y-auto">
          {liveThought && (
            <div className="rounded-[8px] bg-[#0c0f13] border border-[#232a34] px-3 py-2 text-[12px] text-[#98a2b3] leading-relaxed">
              <div className="flex items-center gap-1.5 text-[11px] text-[#7aa7f7] mb-1">
                <Sparkles className="w-3 h-3 shrink-0" />
                <span>实时思考</span>
              </div>
              <div className="whitespace-pre-wrap break-words max-h-40 overflow-y-auto">
                {liveThought}
              </div>
            </div>
          )}

          {loadingActivities && activities.length === 0 && (
            <div className="py-4 flex items-center justify-center gap-2 text-[12px] text-[#8b95a6]">
              <Loader2 className="w-3.5 h-3.5 animate-spin text-[#7aa7f7]" />
              <span>正在按需加载执行步骤…</span>
            </div>
          )}

          {activities.length > 0 && (
            <div className="relative pl-4 space-y-2.5 before:content-[''] before:absolute before:left-[5px] before:top-2 before:bottom-2 before:w-px before:bg-[#232a34]">
              {activities.map((act) => {
                const meta = kindMeta[act.kind] || kindMeta.other;
                const Icon = meta.icon;
                const locs = parseJSONSafe<string[]>(act.locations, []);
                const displayTitle = formatActivityTitle(act, locs);
                const cleanInput = formatInputSummary(act, locs);
                const cleanOutput = formatOutputSummary(act.outputSummary);
                const isLongOutput = cleanOutput.length > 220 || cleanOutput.split('\n').length > 4;
                const showFullOutput = Boolean(expandedOutputs[act.id]);

                const effectiveStatus = !isRunning && act.status === 'running' ? 'done' : act.status;

                return (
                  <div key={act.id} className="relative flex flex-col gap-1.5">
                    <span
                      className={`absolute -left-4 top-1 w-3 h-3 rounded-full flex items-center justify-center bg-[#12161c] ${
                        effectiveStatus === 'running'
                          ? 'text-[#7aa7f7]'
                          : effectiveStatus === 'error'
                            ? 'text-[#ef7a7a]'
                            : 'text-[#58c08d]'
                      }`}
                    >
                      {effectiveStatus === 'running' ? (
                        <Loader2 className="w-2.5 h-2.5 animate-spin" />
                      ) : effectiveStatus === 'error' ? (
                        <XCircle className="w-2.5 h-2.5" />
                      ) : (
                        <CheckCircle2 className="w-2.5 h-2.5" />
                      )}
                    </span>

                    <div className="flex items-center gap-1.5 flex-wrap">
                      <span className={`inline-flex items-center gap-1 px-1.5 py-0.5 rounded text-[10px] font-medium ${meta.pill}`}>
                        <Icon className="w-3 h-3 shrink-0" />
                        {meta.label}
                      </span>
                      <span className="text-[12.5px] font-medium text-[#e6eaf0] break-words">
                        {displayTitle}
                      </span>
                      {locs.map((loc) => (
                        <button
                          key={loc}
                          type="button"
                          title={`查看 ${loc}`}
                          onClick={() => onOpenFile?.(loc)}
                          className="text-[11px] font-mono px-1.5 py-0.5 rounded bg-[#171c23] border border-[#232a34] text-[#7aa7f7] hover:border-[#7aa7f7]/60 transition-colors cursor-pointer"
                        >
                          {formatLocationLabel(loc)}
                        </button>
                      ))}
                    </div>

                    {cleanInput && (
                      <div className="text-[11.5px] font-mono text-[#98a2b3] bg-[#0a0d12] border border-[#232a34] rounded-[7px] px-2.5 py-1.5 whitespace-pre-wrap break-all max-h-24 overflow-y-auto">
                        {act.kind === 'command' ? `$ ${cleanInput}` : cleanInput}
                      </div>
                    )}

                    {cleanOutput && (
                      <div className="rounded-[7px] bg-[#0a0d12] border border-[#232a34] px-2.5 py-1.5">
                        <pre
                          className={`text-[11.5px] font-mono text-[#98a2b3] leading-relaxed whitespace-pre-wrap break-words ${
                            showFullOutput ? 'max-h-72 overflow-y-auto' : 'line-clamp-4'
                          }`}
                        >
                          {cleanOutput}
                        </pre>
                        {isLongOutput && (
                          <button
                            type="button"
                            onClick={() =>
                              setExpandedOutputs((prev) => ({ ...prev, [act.id]: !prev[act.id] }))
                            }
                            className="mt-1 text-[11px] text-[#7aa7f7] hover:underline cursor-pointer"
                          >
                            {showFullOutput ? '收起输出' : '展开完整输出'}
                          </button>
                        )}
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          )}

          {hasMoreSteps && onLoadMoreActivities && (
            <div className="pt-1 flex justify-center">
              <button
                type="button"
                disabled={loadingActivities}
                onClick={() => void onLoadMoreActivities()}
                className="inline-flex items-center gap-1.5 px-3 py-1 rounded-full text-[11.5px] text-[#98a2b3] hover:text-[#e6eaf0] bg-[#0c0f13] border border-[#232a34] hover:border-[#7aa7f7]/50 cursor-pointer disabled:opacity-50"
              >
                {loadingActivities ? (
                  <>
                    <Loader2 className="w-3 h-3 animate-spin text-[#7aa7f7]" />
                    <span>正在加载更多步骤…</span>
                  </>
                ) : (
                  <span>
                    加载更多步骤（已加载 {activities.length} / {totalCount}）
                  </span>
                )}
              </button>
            </div>
          )}
        </div>
      )}
    </div>
  );
}
