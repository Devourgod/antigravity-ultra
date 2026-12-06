import { useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { ArrowUp, Clock, FileText, Loader2, Plus, Square, Target, X, Zap } from 'lucide-react';
import { api, withToken } from '../api';
import { formatFileSize, isImageAttachment } from './AttachmentList';
import {
  addDraftAttachment,
  beginDraftUpload,
  endDraftSend,
  endDraftUpload,
  getDraft,
  removeDraftAttachment,
  setDraftText,
  tryBeginDraftSend,
  useComposerDraft,
} from '../drafts';

interface SlashCommandOption {
  name: string;
  label: string;
  desc: string;
  appendSpace: boolean;
  sessionOnly?: boolean;
}

const SLASH_COMMANDS: SlashCommandOption[] = [
  { name: 'goal', label: '/goal', desc: '彻底推进直到目标完成（持续自主迭代直至验收通过）', appendSpace: true },
  { name: 'boost', label: '/boost', desc: '深度思考、多视角规划与严格验证（类 Ultracode）', appendSpace: true },
  { name: 'teamwork', label: '/teamwork', desc: '多 Agent 团队自主协作处理大型任务', appendSpace: true },
  { name: 'swarm', label: '/swarm', desc: '多 Agent 共享任务板并行蜂群协作（预览·高配额消耗）', appendSpace: true },
  { name: 'plan', label: '/plan', desc: '先制定分步方案再动手执行', appendSpace: true },
  { name: 'grill-me', label: '/grill-me', desc: '通过交互式问答对齐设计细节', appendSpace: true },
  { name: 'browser', label: '/browser', desc: '调用内置浏览器 Agent 操作网页与试玩', appendSpace: true },
  { name: 'compact', label: '/compact', desc: '压缩当前会话上下文释放窗口', appendSpace: false, sessionOnly: true },
];

interface ComposerProps {
  projectId: string;
  draftKey: string;
  placeholder: string;
  hint?: string;
  footerLeft?: React.ReactNode;
  enableSlashCommands?: boolean;
  isWorkSession?: boolean;
  disabled?: boolean;
  isRunning?: boolean;
  queuedNotice?: string;
  onInterruptQueued?: () => Promise<void>;
  onCancel?: () => Promise<void>;
  onSend: (content: string, attachmentIds: string[]) => Promise<void>;
  onInterruptSend?: (content: string, attachmentIds: string[]) => Promise<void>;
}

export function Composer({
  projectId,
  draftKey,
  placeholder,
  hint,
  footerLeft,
  enableSlashCommands = false,
  isWorkSession = false,
  disabled,
  isRunning = false,
  queuedNotice,
  onInterruptQueued,
  onCancel,
  onSend,
  onInterruptSend,
}: ComposerProps) {
  const { text, attachments, uploading, sending } = useComposerDraft(draftKey);
  const fileRef = useRef<HTMLInputElement>(null);
  const taRef = useRef<HTMLTextAreaElement>(null);
  const [dragging, setDragging] = useState(false);
  const [uploadErr, setUploadErr] = useState('');
  const [goalArmed, setGoalArmed] = useState(false);
  const [slashDismissed, setSlashDismissed] = useState(false);
  const [slashIndex, setSlashIndex] = useState(0);

  useEffect(() => {
    setGoalArmed(false);
    setSlashDismissed(false);
    setSlashIndex(0);
  }, [draftKey]);

  const textHasGoalPrefix = /^\/goal(\s|$)/i.test(text.trimStart());
  const isGoalActive = enableSlashCommands && (goalArmed || textHasGoalPrefix);

  const slashCandidates = useMemo(() => {
    if (!enableSlashCommands || disabled || slashDismissed) return [];
    const m = text.match(/^\/([a-zA-Z0-9_-]*)$/);
    if (!m) return [];
    const q = m[1].toLowerCase();
    return SLASH_COMMANDS.filter(
      (c) => (!c.sessionOnly || isWorkSession) && c.name.startsWith(q),
    );
  }, [enableSlashCommands, disabled, slashDismissed, text, isWorkSession]);

  useEffect(() => {
    if (slashIndex >= slashCandidates.length) {
      setSlashIndex(0);
    }
  }, [slashCandidates.length, slashIndex]);

  const applySlashCommand = (cmd: SlashCommandOption) => {
    const next = cmd.appendSpace ? `${cmd.label} ` : cmd.label;
    setDraftText(draftKey, next);
    setSlashDismissed(true);
    if (cmd.name === 'goal') {
      setGoalArmed(false);
    }
    requestAnimationFrame(() => {
      const el = taRef.current;
      if (el) {
        el.focus();
        el.setSelectionRange(next.length, next.length);
        autoResize(el);
      }
    });
  };

  const toggleGoalMode = () => {
    if (!enableSlashCommands || disabled) return;
    if (textHasGoalPrefix) {
      const stripped = text.trimStart().replace(/^\/goal(?:\s+|$)/i, '');
      setDraftText(draftKey, stripped);
      setGoalArmed(false);
    } else {
      setGoalArmed((v) => !v);
    }
    requestAnimationFrame(() => taRef.current?.focus());
  };

  const autoResize = (el: HTMLTextAreaElement) => {
    el.style.height = 'auto';
    if (el.scrollHeight > 0) {
      el.style.height = `${Math.min(el.scrollHeight, 150)}px`;
    }
  };

  useLayoutEffect(() => {
    if (taRef.current) {
      autoResize(taRef.current);
    }
  }, [text, draftKey]);

  useEffect(() => {
    const el = taRef.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    let lastWidth = el.clientWidth;
    const ro = new ResizeObserver(() => {
      if (el.clientWidth > 0 && el.clientWidth !== lastWidth) {
        lastWidth = el.clientWidth;
        autoResize(el);
      }
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  const uploadFiles = async (files: FileList | File[]) => {
    const list = Array.from(files);
    if (list.length === 0) return;
    const targetKey = draftKey;
    setUploadErr('');
    beginDraftUpload(targetKey);
    try {
      for (const f of list) {
        const att = await api.uploadImage(projectId, f);
        addDraftAttachment(targetKey, att);
      }
    } catch (err) {
      const msg = err instanceof Error ? err.message : '上传失败';
      setUploadErr(msg);
      window.setTimeout(() => setUploadErr((cur) => (cur === msg ? '' : cur)), 4500);
      console.error(err);
    } finally {
      endDraftUpload(targetKey);
    }
  };

  const handleSubmit = async (interrupt = false) => {
    const targetKey = draftKey;
    const cur = getDraft(targetKey);
    const trimmed = cur.text.trim();
    if ((!trimmed && cur.attachments.length === 0) || cur.sending || disabled) return;
    if (!tryBeginDraftSend(targetKey)) return;
    let ok = false;
    try {
      const payload =
        enableSlashCommands && goalArmed && trimmed && !trimmed.startsWith('/')
          ? `/goal ${trimmed}`
          : trimmed;
      const attIds = cur.attachments.map((a) => a.id);
      if (interrupt && onInterruptSend) {
        await onInterruptSend(payload, attIds);
      } else {
        await onSend(payload, attIds);
      }
      ok = true;
    } catch (err) {
      console.error(err);
    } finally {
      endDraftSend(targetKey, ok);
      if (ok) {
        setGoalArmed(false);
        setSlashDismissed(false);
      }
      if (ok && taRef.current) {
        taRef.current.style.height = 'auto';
      }
    }
  };

  const handleKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (slashCandidates.length > 0 && !e.nativeEvent.isComposing) {
      if (e.key === 'ArrowDown') {
        e.preventDefault();
        setSlashIndex((i) => (i + 1) % slashCandidates.length);
        return;
      }
      if (e.key === 'ArrowUp') {
        e.preventDefault();
        setSlashIndex((i) => (i - 1 + slashCandidates.length) % slashCandidates.length);
        return;
      }
      if (e.key === 'Escape') {
        e.preventDefault();
        setSlashDismissed(true);
        return;
      }
      if (e.key === 'Tab' || (e.key === 'Enter' && !e.shiftKey && !e.ctrlKey && !e.metaKey)) {
        const picked = slashCandidates[slashIndex] || slashCandidates[0];
        if (picked && !(e.key === 'Enter' && !picked.appendSpace && text.trim().toLowerCase() === picked.label)) {
          e.preventDefault();
          applySlashCommand(picked);
          return;
        }
      }
    }
    if (e.key === 'Enter' && (e.ctrlKey || e.metaKey) && isRunning && onInterruptSend && !e.nativeEvent.isComposing) {
      e.preventDefault();
      void handleSubmit(true);
      return;
    }
    if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) {
      e.preventDefault();
      void handleSubmit(false);
    }
  };

  const handlePaste = (e: React.ClipboardEvent<HTMLTextAreaElement>) => {
    const files: File[] = [];
    for (const item of e.clipboardData.items) {
      if (item.kind === 'file') {
        const f = item.getAsFile();
        if (f) files.push(f);
      }
    }
    if (files.length > 0) {
      void uploadFiles(files);
    }
  };

  const hasContent = Boolean(text.trim() || attachments.length > 0);

  return (
    <footer
      onDragOver={(e) => {
        if (disabled) return;
        if (Array.from(e.dataTransfer.types || []).includes('Files')) {
          e.preventDefault();
          setDragging(true);
        }
      }}
      onDragLeave={(e) => {
        if (e.currentTarget.contains(e.relatedTarget as Node | null)) return;
        setDragging(false);
      }}
      onDrop={(e) => {
        e.preventDefault();
        setDragging(false);
        if (disabled) return;
        if (e.dataTransfer.files && e.dataTransfer.files.length > 0) {
          void uploadFiles(e.dataTransfer.files);
        }
      }}
      className={`shrink-0 border-t px-4 sm:px-5 pt-2.5 pb-3 transition-colors ${
        dragging ? 'border-[#7aa7f7] bg-[#121a28]' : 'border-[#232a34] bg-[#0c0f13]'
      }`}
    >
      <div className="relative max-w-[720px] mx-auto flex flex-col gap-1.5">
        {slashCandidates.length > 0 && (
          <div className="absolute bottom-full left-0 right-0 mb-1.5 z-30 rounded-[10px] border border-[#232a34] bg-[#12161c] shadow-2xl overflow-hidden py-1">
            <div className="px-2.5 py-1 text-[10.5px] text-[#8b95a6] flex items-center justify-between border-b border-[#1c222b]">
              <span>原生 agy 斜杠命令</span>
              <span className="opacity-75">↑↓ 选择 · Tab/Enter 填入</span>
            </div>
            {slashCandidates.map((cmd, idx) => (
              <button
                key={cmd.name}
                type="button"
                onMouseDown={(e) => {
                  e.preventDefault();
                  applySlashCommand(cmd);
                }}
                onMouseEnter={() => setSlashIndex(idx)}
                className={`w-full px-2.5 py-1.5 text-left flex items-center gap-2.5 transition-colors cursor-pointer ${
                  idx === slashIndex ? 'bg-[#1a2230] text-[#e6eaf0]' : 'text-[#cfd6e2] hover:bg-[#171c23]'
                }`}
              >
                <span
                  className={`font-mono text-[12px] font-medium shrink-0 ${
                    cmd.name === 'goal' ? 'text-[#58c08d]' : 'text-[#7aa7f7]'
                  }`}
                >
                  {cmd.label}
                </span>
                <span className="text-[11.5px] text-[#8b95a6] truncate">{cmd.desc}</span>
              </button>
            ))}
          </div>
        )}
        {uploadErr && (
          <div className="text-[11.5px] text-[#ef7a7a] px-1">{uploadErr}</div>
        )}
        {queuedNotice && (
          <div className="flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-[8px] border border-[#232a34] bg-[#12161c] text-[11.5px] text-[#98a2b3]">
            <span className="inline-flex items-center gap-1.5 min-w-0 truncate">
              <Clock className="w-3.5 h-3.5 text-[#7aa7f7] shrink-0" />
              <span className="truncate">{queuedNotice}</span>
            </span>
            {onInterruptQueued && (
              <button
                type="button"
                onClick={() => void onInterruptQueued()}
                className="inline-flex items-center gap-1 px-2 py-0.5 rounded-[6px] text-[11px] font-medium bg-[#e2b04a]/15 hover:bg-[#e2b04a]/25 text-[#e2b04a] border border-[#e2b04a]/35 shrink-0 transition-colors cursor-pointer"
              >
                <Zap className="w-3 h-3" /> 立刻打断执行
              </button>
            )}
          </div>
        )}

        {attachments.length > 0 && (
          <div className="flex items-center gap-1.5 flex-wrap pb-0.5">
            {attachments.map((a) =>
              isImageAttachment(a) ? (
                <div
                  key={a.id}
                  className="relative group w-[52px] h-[52px] rounded-[8px] overflow-hidden border border-[#232a34] bg-[#12161c]"
                >
                  <img src={withToken(a.url)} alt={a.name} className="w-full h-full object-cover" />
                  <button
                    type="button"
                    onClick={() => removeDraftAttachment(draftKey, a.id)}
                    className="absolute top-0.5 right-0.5 w-4 h-4 rounded-full bg-black/75 text-white flex items-center justify-center opacity-0 group-hover:opacity-100 transition-opacity cursor-pointer"
                  >
                    <X className="w-2.5 h-2.5" />
                  </button>
                </div>
              ) : (
                <div
                  key={a.id}
                  title={a.name}
                  className="inline-flex items-center gap-1.5 max-w-[220px] h-[34px] px-2.5 rounded-[8px] border border-[#232a34] bg-[#12161c] text-[12px] text-[#e6eaf0]"
                >
                  <FileText className="w-3.5 h-3.5 text-[#7aa7f7] shrink-0" />
                  <span className="truncate">{a.name}</span>
                  {a.size ? (
                    <span className="text-[10.5px] text-[#8b95a6] shrink-0">{formatFileSize(a.size)}</span>
                  ) : null}
                  <button
                    type="button"
                    onClick={() => removeDraftAttachment(draftKey, a.id)}
                    className="w-4 h-4 rounded-full hover:bg-[#232a34] text-[#8b95a6] hover:text-[#e6eaf0] flex items-center justify-center shrink-0 cursor-pointer"
                  >
                    <X className="w-2.5 h-2.5" />
                  </button>
                </div>
              ),
            )}
          </div>
        )}

        <div className="flex items-end gap-2">
          <button
            type="button"
            disabled={uploading || disabled}
            onClick={() => fileRef.current?.click()}
            title="添加文件或图片（支持粘贴 / 拖拽，单文件 ≤ 50MB）"
            className="w-[34px] h-[34px] rounded-[8px] border border-[#232a34] bg-[#12161c] hover:border-[#8b95a6] text-[#98a2b3] hover:text-[#e6eaf0] flex items-center justify-center shrink-0 transition-colors cursor-pointer"
          >
            {uploading ? <Loader2 className="w-4 h-4 animate-spin" /> : <Plus className="w-4 h-4" />}
          </button>

          <textarea
            ref={taRef}
            rows={1}
            value={text}
            disabled={disabled}
            onChange={(e) => {
              setSlashDismissed(false);
              setDraftText(draftKey, e.target.value);
              autoResize(e.target);
            }}
            onKeyDown={handleKeyDown}
            onPaste={handlePaste}
            placeholder={
              isGoalActive
                ? '原生 /goal 模式已开启：输入最终目标，将持续自主推进并自检直到完成…'
                : placeholder
            }
            className={`flex-1 min-w-0 resize-none bg-[#12161c] text-[#e6eaf0] border rounded-[10px] px-3 py-2 text-[13.5px] leading-[1.45] outline-none placeholder:text-[#8b95a6] min-h-[38px] max-h-[150px] transition-colors ${
              isGoalActive
                ? 'border-[#58c08d]/50 focus:border-[#58c08d]'
                : 'border-[#232a34] focus:border-[#7aa7f7]/50'
            }`}
          />

          {isRunning && !hasContent && onCancel ? (
            <button
              type="button"
              onClick={() => {
                if (window.confirm('停止当前会话？正在执行的任务会中断。')) {
                  void onCancel();
                }
              }}
              title="停止执行"
              className="h-[38px] px-3 rounded-[9px] bg-[#ef7a7a]/15 hover:bg-[#ef7a7a]/25 border border-[#ef7a7a]/35 text-[#ef7a7a] font-medium text-[12px] inline-flex items-center gap-1.5 shrink-0 transition-colors cursor-pointer"
            >
              <Square className="w-3 h-3 fill-current" />
              <span>停止</span>
            </button>
          ) : isRunning && hasContent && onInterruptSend ? (
            <div className="flex items-center gap-1.5 shrink-0">
              <button
                type="button"
                disabled={sending || disabled}
                onClick={() => void handleSubmit(false)}
                title="排队发送 (Enter)：等本轮完成后自动执行"
                className="h-[38px] px-2.5 rounded-[9px] bg-[#171c23] hover:bg-[#1e2630] border border-[#2f3a48] disabled:opacity-45 text-[#cfd6e2] font-medium text-[12px] inline-flex items-center gap-1 shrink-0 transition-colors cursor-pointer disabled:cursor-default"
              >
                {sending ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Clock className="w-3.5 h-3.5" />}
                <span>排队</span>
              </button>
              <button
                type="button"
                disabled={sending || disabled}
                onClick={() => void handleSubmit(true)}
                title="打断并发送 (Ctrl+Enter)：立刻中止本轮并改按新指令执行"
                className="h-[38px] px-3 rounded-[9px] bg-[#e2b04a] hover:brightness-105 disabled:opacity-45 text-[#0b0e12] font-semibold text-[12px] inline-flex items-center gap-1 shrink-0 transition-all cursor-pointer disabled:cursor-default"
              >
                {sending ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Zap className="w-3.5 h-3.5" />}
                <span>打断发</span>
              </button>
            </div>
          ) : (
            <button
              type="button"
              disabled={!hasContent || sending || disabled}
              onClick={() => void handleSubmit(false)}
              title="发送 (Enter)"
              className="h-[38px] px-3.5 rounded-[9px] bg-[#7aa7f7] hover:brightness-105 disabled:opacity-45 text-[#07101c] font-semibold text-[12.5px] flex items-center justify-center shrink-0 transition-all cursor-pointer disabled:cursor-default"
            >
              {sending ? <Loader2 className="w-4 h-4 animate-spin" /> : <ArrowUp className="w-4 h-4 stroke-[2.2]" />}
            </button>
          )}
        </div>

        <input
          ref={fileRef}
          type="file"
          multiple
          hidden
          onChange={(e) => {
            if (e.target.files) void uploadFiles(e.target.files);
            e.target.value = '';
          }}
        />

        {(footerLeft || hint || enableSlashCommands) && (
          <div className="px-0.5 flex items-center justify-between gap-2 text-[11px] text-[#8b95a6]">
            <div className="min-w-0 flex-1 flex items-center gap-2">
              {footerLeft ? <div className="shrink-0 flex items-center">{footerLeft}</div> : null}
              {enableSlashCommands && (
                <button
                  type="button"
                  disabled={disabled}
                  onClick={toggleGoalMode}
                  title={
                    isGoalActive
                      ? '已启用原生 agy /goal 模式（再次点击关闭）'
                      : '启用原生 agy /goal 模式：彻底自主推进直到目标完成（也可直接输入 / 查看全部命令）'
                  }
                  className={`inline-flex items-center gap-1 h-[22px] px-2 rounded-[6px] border text-[11px] font-medium shrink-0 transition-colors cursor-pointer disabled:opacity-50 ${
                    isGoalActive
                      ? 'bg-[#58c08d]/15 border-[#58c08d]/50 text-[#58c08d]'
                      : 'bg-[#12161c] border-[#232a34] text-[#98a2b3] hover:text-[#e6eaf0] hover:border-[#3b4656]'
                  }`}
                >
                  <Target className="w-3 h-3 shrink-0" />
                  <span>/goal</span>
                </button>
              )}
              {!footerLeft && hint ? <span className="truncate">{hint}</span> : null}
            </div>
            <span className="hidden sm:inline shrink-0 ml-3 opacity-75">
              {isRunning && onInterruptSend
                ? 'Enter 排队 · Ctrl+Enter 打断发'
                : 'Enter 发送 · Shift+Enter 换行'}
            </span>
          </div>
        )}
      </div>
    </footer>
  );
}
