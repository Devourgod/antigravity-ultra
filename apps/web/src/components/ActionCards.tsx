import { useRef, useState } from 'react';
import {
  AlertCircle,
  Check,
  CheckCircle2,
  ChevronRight,
  CornerDownRight,
  Loader2,
  ShieldAlert,
  XCircle,
} from 'lucide-react';
import type {
  Artifact,
  Decision,
  DecisionOption,
  NodeInfo,
  Permission,
  PermissionOption,
  Project,
  SystemStatus,
  Thread,
  ThreadPulse,
} from '../types';
import { parseJSONSafe } from '../api';
import { Markdown } from './Markdown';
import { ThreadTargetBadge } from './NodeTargetPicker';

export function fmtTokens(n?: number): string {
  if (!n) return '';
  if (n < 1000) return `${n} tokens`;
  if (n < 10000) return `${(n / 1000).toFixed(1)}k tokens`;
  return `${(n / 10000).toFixed(1)} 万 tokens`;
}

export function statusMeta(
  status: Thread['status'],
  resolution?: Thread['resolution'],
): {
  label: string;
  dot: string;
  badge: string;
  pulse?: boolean;
} {
  if (resolution === 'resolved') {
    return {
      label: '已解决',
      dot: 'bg-[#8b95a6]',
      badge: 'text-[#98a2b3] border-[#232a34] bg-transparent',
    };
  }
  switch (status) {
    case 'running':
      return {
        label: '运行中',
        dot: 'bg-[#7aa7f7] agu-dot-pulse',
        badge: 'text-[#7aa7f7] bg-[#7aa7f7]/10 border-[#7aa7f7]/30',
        pulse: true,
      };
    case 'queued':
      return {
        label: '排队中',
        dot: 'bg-[#98a2b3]',
        badge: 'text-[#98a2b3] border-[#232a34] bg-transparent',
      };
    case 'waiting_decision':
      return {
        label: '待选择',
        dot: 'bg-[#e2b04a]',
        badge: 'text-[#e2b04a] bg-[#e2b04a]/10 border-[#e2b04a]/30',
      };
    case 'waiting_permission':
      return {
        label: '待授权',
        dot: 'bg-[#e2b04a]',
        badge: 'text-[#e2b04a] bg-[#e2b04a]/10 border-[#e2b04a]/30',
      };
    case 'waiting_merge':
    case 'completed':
      return {
        label: '已完成',
        dot: 'bg-[#58c08d]',
        badge: 'text-[#58c08d] bg-[#58c08d]/10 border-[#58c08d]/30',
      };
    case 'failed':
      return {
        label: '失败',
        dot: 'bg-[#ef7a7a]',
        badge: 'text-[#ef7a7a] bg-[#ef7a7a]/10 border-[#ef7a7a]/30',
      };
    case 'cancelled':
      return {
        label: '已取消',
        dot: 'bg-[#8b95a6]',
        badge: 'text-[#98a2b3] border-[#232a34] bg-transparent',
      };
    default:
      return {
        label: '阻塞',
        dot: 'bg-[#ef7a7a]',
        badge: 'text-[#ef7a7a] bg-[#ef7a7a]/10 border-[#ef7a7a]/30',
      };
  }
}

/* Human-like butler dispatch: natural sentence + subtle `↳ 会话名 ✓` branch link (Claude Projects style) */
export function DispatchSessionCard({
  thread,
  pulse,
  note,
  active,
  threads,
  artifacts,
  nodes = [],
  systemStatus,
  project,
  onOpen,
  onOpenFile,
  onOpenUrl,
  onOpenArtifactById,
}: {
  thread?: Thread;
  pulse?: ThreadPulse;
  note: string;
  active?: boolean;
  readOnly?: boolean;
  threads?: Thread[];
  artifacts?: Artifact[];
  nodes?: NodeInfo[];
  systemStatus?: SystemStatus;
  project?: Project | null;
  onOpen: (threadId: string) => void;
  onOpenFile?: (path: string) => void;
  onOpenUrl?: (url: string, title?: string) => void;
  onOpenArtifactById?: (artifactId: string) => void;
  onVerify?: (threadId: string) => void;
}) {
  if (!thread) {
    return (
      <div className="my-4">
        <Markdown
          content={note}
          threads={threads}
          artifacts={artifacts}
          onOpenThread={onOpen}
          onOpenFile={onOpenFile}
          onOpenUrl={onOpenUrl}
          onOpenArtifactById={onOpenArtifactById}
        />
      </div>
    );
  }
  const isRunning = thread.status === 'running' || thread.status === 'queued';
  const isWaiting =
    thread.status === 'waiting_decision' ||
    thread.status === 'waiting_permission';
  const isErr = thread.status === 'failed' || thread.status === 'blocked';
  const isDone =
    thread.status === 'completed' ||
    thread.status === 'waiting_merge' ||
    thread.resolution === 'resolved';

  return (
    <div className="my-4">
      {note && (
        <div className="mb-1.5">
          <Markdown
            content={note}
            threads={threads}
            artifacts={artifacts}
            onOpenThread={onOpen}
            onOpenFile={onOpenFile}
            onOpenUrl={onOpenUrl}
            onOpenArtifactById={onOpenArtifactById}
          />
        </div>
      )}

      <div className="flex items-center gap-2 flex-wrap pl-0.5">
        <button
          type="button"
          onClick={() => onOpen(thread.id)}
          className={`group inline-flex items-center gap-1.5 py-1 px-2 -ml-1.5 rounded-[7px] text-[12.5px] transition-colors cursor-pointer max-w-full ${
            active
              ? 'bg-[#171c23] text-[#e6eaf0]'
              : 'text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#12161c]'
          }`}
        >
          <CornerDownRight className="w-3.5 h-3.5 text-[#8b95a6]/75 shrink-0" />
          <span className="truncate font-medium group-hover:text-[#7aa7f7] transition-colors">
            {thread.title}
          </span>
          <ThreadTargetBadge
            thread={thread}
            nodes={nodes}
            systemStatus={systemStatus}
            project={project}
          />
          {isRunning ? (
            <Loader2 className="w-3.5 h-3.5 text-[#7aa7f7] animate-spin shrink-0" />
          ) : isDone ? (
            <CheckCircle2 className="w-3.5 h-3.5 text-[#58c08d] shrink-0" />
          ) : isWaiting ? (
            <AlertCircle className="w-3.5 h-3.5 text-[#e2b04a] shrink-0" />
          ) : isErr ? (
            <XCircle className="w-3.5 h-3.5 text-[#ef7a7a] shrink-0" />
          ) : null}
          {isRunning && pulse?.activityTitle && (
            <span className="hidden sm:inline text-[11px] text-[#8b95a6] truncate max-w-[200px]">
              · {pulse.activityTitle}
            </span>
          )}
        </button>
      </div>
    </div>
  );
}

/* v1 calm minimal radio-style DecisionCard */
export function DecisionCard({
  decision,
  readOnly = false,
  onChoose,
}: {
  decision: Decision;
  readOnly?: boolean;
  onChoose: (decisionId: string, optionId: string) => Promise<void>;
}) {
  const [submitting, setSubmitting] = useState<string | null>(null);
  const submittingRef = useRef(false);
  const options = parseJSONSafe<DecisionOption[]>(decision.options, []);
  const pending = decision.status === 'pending';

  if (decision.status === 'superseded') {
    return null;
  }

  const handlePick = async (optionId: string) => {
    if (!pending || readOnly || submittingRef.current) return;
    submittingRef.current = true;
    setSubmitting(optionId);
    try {
      await onChoose(decision.id, optionId);
    } finally {
      submittingRef.current = false;
      setSubmitting(null);
    }
  };

  return (
    <div className="my-4 rounded-[12px] border border-[#232a34] bg-[#12161c] px-3.5 py-3">
      <div className="text-[10.5px] uppercase tracking-[0.08em] text-[#8b95a6]">
        {pending ? (readOnly ? '决定 · 待协作者拍板' : '决定 · 等你拍板') : '决定'}
      </div>
      <div className="mt-1.5 mb-2.5 text-[13.5px] leading-[1.6] text-[#e6eaf0]">
        {decision.question}
      </div>
      <div className="flex flex-col gap-1">
        {options.map((opt) => {
          const selected = decision.chosen === opt.id;
          return (
            <button
              key={opt.id}
              type="button"
              disabled={!pending || readOnly || submitting !== null}
              onClick={() => void handlePick(opt.id)}
              className={`flex items-start gap-2.5 w-full text-left rounded-[8px] px-2.5 py-2 border transition-colors ${
                selected
                  ? 'bg-[#58c08d]/[0.09] border-[#58c08d]/35 text-[#e6eaf0]'
                  : pending && !readOnly
                    ? 'bg-transparent border-transparent hover:bg-[#171c23] hover:border-[#232a34] text-[#e6eaf0] cursor-pointer'
                    : 'bg-transparent border-transparent text-[#8b95a6] opacity-55'
              }`}
            >
              <span
                className={`w-[18px] h-[18px] mt-0.5 rounded-full border flex items-center justify-center shrink-0 text-[11px] ${
                  selected
                    ? 'bg-[#58c08d] border-[#58c08d] text-[#07101c]'
                    : 'border-[#232a34] text-[#58c08d]'
                }`}
              >
                {submitting === opt.id ? (
                  <Loader2 className="w-3 h-3 animate-spin text-[#e2b04a]" />
                ) : selected ? (
                  <Check className="w-3 h-3 stroke-[2.5]" />
                ) : null}
              </span>
              <span className="flex flex-col gap-0.5 min-w-0">
                <span className="text-[13px] leading-snug">{opt.label}</span>
                {opt.detail && (
                  <span className="text-[12px] text-[#98a2b3] leading-[1.55]">{opt.detail}</span>
                )}
              </span>
            </button>
          );
        })}
      </div>
      {decision.chosen && <div className="mt-2 text-[11.5px] text-[#8b95a6]">已选择</div>}
    </div>
  );
}

/* Calm v1-styled ACP Permission Card (collapses into a compact single-line pill once decided) */
export function PermissionCard({
  permission,
  readOnly = false,
  onDecide,
}: {
  permission: Permission;
  readOnly?: boolean;
  onDecide: (permissionId: string, optionId: string) => Promise<void>;
}) {
  const [submitting, setSubmitting] = useState<string | null>(null);
  const submittingRef = useRef(false);
  const [expanded, setExpanded] = useState(false);
  const options = parseJSONSafe<PermissionOption[]>(permission.options, []);
  const pending = permission.status === 'pending';

  const rawTitle = (permission.title || '').trim();
  const rawDetail = (permission.detail || '').trim();
  const firstLine = (rawTitle.split(/\r?\n/).find((l) => l.trim()) || rawDetail.split(/\r?\n/).find((l) => l.trim()) || '终端/敏感操作').trim();
  const compactTitle = firstLine.length > 92 ? `${firstLine.slice(0, 92)}…` : firstLine;
  // Avoid printing the same long command block twice when title already holds the full command
  const detailText = rawDetail || (rawTitle.length > 100 || rawTitle.includes('\n') ? rawTitle : '');

  const chosenOpt = options.find((o) => o.optionId === permission.chosenOption);
  const wasAllowed = Boolean(chosenOpt?.kind?.startsWith('allow'));

  const handleClick = async (optionId: string) => {
    if (!pending || readOnly || submittingRef.current) return;
    submittingRef.current = true;
    setSubmitting(optionId);
    try {
      await onDecide(permission.id, optionId);
    } finally {
      submittingRef.current = false;
      setSubmitting(null);
    }
  };

  if (!pending) {
    const statusLabel =
      permission.status === 'decided' ? (wasAllowed ? '已允许' : '已拒绝') : '已取消';
    return (
      <div className="my-2">
        <button
          type="button"
          onClick={() => setExpanded((v) => !v)}
          className="inline-flex items-center gap-1.5 max-w-full px-2.5 py-1 rounded-[8px] border border-[#232a34] bg-[#12161c]/70 hover:bg-[#171c23] text-[11.5px] text-[#8b95a6] hover:text-[#e6eaf0] transition-colors cursor-pointer"
        >
          {wasAllowed ? (
            <CheckCircle2 className="w-3.5 h-3.5 text-[#58c08d] shrink-0" />
          ) : (
            <XCircle className="w-3.5 h-3.5 text-[#8b95a6] shrink-0" />
          )}
          <span className={wasAllowed ? 'text-[#58c08d] shrink-0' : 'text-[#98a2b3] shrink-0'}>
            {statusLabel}
          </span>
          <span className="truncate max-w-[260px] sm:max-w-[440px] font-mono text-[11px] text-[#8b95a6]">
            {compactTitle}
          </span>
          <ChevronRight
            className={`w-3 h-3 shrink-0 transition-transform ${expanded ? 'rotate-90' : ''}`}
          />
        </button>
        {expanded && detailText && (
          <pre className="mt-1.5 rounded-[8px] bg-[#0a0d12] border border-[#232a34] px-3 py-2 text-[11.5px] font-mono text-[#98a2b3] max-h-[240px] overflow-auto whitespace-pre-wrap break-all">
            {detailText}
          </pre>
        )}
      </div>
    );
  }

  return (
    <div className="my-4 rounded-[12px] border px-3.5 py-3 bg-[#12161c] border-[#e2b04a]/45">
      <div className="flex items-start gap-2.5">
        <ShieldAlert className="w-4 h-4 mt-0.5 shrink-0 text-[#e2b04a]" />
        <div className="min-w-0 flex-1">
          <div className="text-[10.5px] uppercase tracking-[0.08em] text-[#e2b04a]">
            高风险操作授权
          </div>
          <div className="mt-1 text-[13px] font-medium text-[#e6eaf0] break-words">{compactTitle}</div>
          {detailText && (
            <pre className="mt-2 rounded-[8px] bg-[#0a0d12] border border-[#232a34] px-3 py-2 text-[11.5px] font-mono text-[#98a2b3] max-h-[220px] overflow-auto whitespace-pre-wrap break-all">
              {detailText}
            </pre>
          )}
          {readOnly ? (
            <div className="mt-2.5 text-[11.5px] text-[#8b95a6]">
              当前为只读权限，需项目协作者或管理员处理该授权请求
            </div>
          ) : (
            <div className="mt-3 flex items-center gap-2 flex-wrap">
              {options.map((opt) => {
                const isAllow = Boolean(opt.kind?.startsWith('allow'));
                return (
                  <button
                    key={opt.optionId}
                    type="button"
                    disabled={submitting !== null}
                    onClick={() => void handleClick(opt.optionId)}
                    className={`inline-flex items-center gap-1.5 px-3 py-1.5 rounded-[7px] text-[12px] font-medium border transition-colors ${
                      isAllow
                        ? 'bg-[#7aa7f7] border-[#7aa7f7] text-[#07101c] hover:brightness-105 cursor-pointer'
                        : 'bg-[#171c23] hover:border-[#ef7a7a]/60 border-[#232a34] text-[#e6eaf0] cursor-pointer'
                    }`}
                  >
                    {submitting === opt.optionId ? (
                      <Loader2 className="w-3.5 h-3.5 animate-spin" />
                    ) : isAllow ? (
                      <CheckCircle2 className="w-3.5 h-3.5" />
                    ) : (
                      <XCircle className="w-3.5 h-3.5" />
                    )}
                    {opt.name}
                  </button>
                );
              })}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
