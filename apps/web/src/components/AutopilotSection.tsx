import { useEffect, useState } from 'react';
import {
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Clock,
  ExternalLink,
  Loader2,
  Moon,
  Pause,
  Pencil,
  Play,
  Plus,
  Square,
  XCircle,
} from 'lucide-react';
import type { Autopilot, Project, StudioProjectSummary } from '../types';
import { api } from '../api';

interface AutopilotSectionProps {
  project: Project;
  isStudio: boolean;
  autopilots: Autopilot[];
  studioProjects?: StudioProjectSummary[];
  readOnly?: boolean;
  onSelectProject?: (projectId: string) => void;
  onSelectThread: (threadId: string) => void;
  onChanged: () => void;
  onToast?: (msg: string) => void;
}

const DURATION_PRESETS = [
  { label: '2h', hours: 2 },
  { label: '4h', hours: 4 },
  { label: '8h', hours: 8 },
  { label: '10h', hours: 10 },
  { label: '12h', hours: 12 },
];

function formatRemaining(deadlineIso: string, nowMs: number): string {
  const diffMs = new Date(deadlineIso).getTime() - nowMs;
  if (!Number.isFinite(diffMs) || diffMs <= 0) return '已到期';
  const totalMins = Math.ceil(diffMs / 60000);
  const h = Math.floor(totalMins / 60);
  const m = totalMins % 60;
  if (h === 0) return `剩余 ${m}m`;
  if (m === 0) return `剩余 ${h}h`;
  return `剩余 ${h}h ${m}m`;
}

export function AutopilotSection({
  project,
  isStudio,
  autopilots,
  studioProjects = [],
  readOnly = false,
  onSelectProject,
  onSelectThread,
  onChanged,
  onToast,
}: AutopilotSectionProps) {
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [showForm, setShowForm] = useState(false);
  const [showHistory, setShowHistory] = useState(false);

  // Launch form fields
  const [targetProjectId, setTargetProjectId] = useState('');
  const [title, setTitle] = useState('');
  const [goal, setGoal] = useState('');
  const [reviewPrompt, setReviewPrompt] = useState('');
  const [durationHours, setDurationHours] = useState(10);
  const [reviewEachRound, setReviewEachRound] = useState(true);
  const [maxRounds, setMaxRounds] = useState(30);
  const [submitting, setSubmitting] = useState(false);

  // Inline steer / extend editor
  const [editingId, setEditingId] = useState<string | null>(null);
  const [editGoal, setEditGoal] = useState('');
  const [editReviewPrompt, setEditReviewPrompt] = useState('');
  const [editExtendMins, setEditExtendMins] = useState(0);
  const [busyId, setBusyId] = useState<string | null>(null);

  useEffect(() => {
    const t = window.setInterval(() => setNowMs(Date.now()), 30000);
    return () => window.clearInterval(t);
  }, []);

  useEffect(() => {
    setShowForm(false);
    setEditingId(null);
    setTitle('');
    setGoal('');
    setReviewPrompt('');
  }, [project.id]);

  useEffect(() => {
    if (!isStudio) return;
    if (studioProjects.length === 0) {
      if (targetProjectId) setTargetProjectId('');
      return;
    }
    if (!targetProjectId || !studioProjects.some((p) => p.id === targetProjectId)) {
      setTargetProjectId(studioProjects[0].id);
    }
  }, [isStudio, studioProjects, targetProjectId]);

  const activeList = autopilots.filter((a) => a.status === 'running' || a.status === 'paused');
  const historyList = autopilots.filter((a) => a.status !== 'running' && a.status !== 'paused');
  const runningCount = autopilots.filter((a) => a.status === 'running').length;

  const handleStart = async () => {
    const pid = isStudio ? targetProjectId : project.id;
    if (!pid) {
      onToast?.('请先选择目标项目');
      return;
    }
    if (!goal.trim()) {
      onToast?.('请填写总目标与验收方向');
      return;
    }
    setSubmitting(true);
    try {
      await api.startAutopilot(pid, {
        title: title.trim() || undefined,
        goal: goal.trim(),
        reviewPrompt: reviewPrompt.trim() || undefined,
        durationHours,
        reviewEvery: reviewEachRound ? 1 : 0,
        maxRounds,
      });
      setTitle('');
      setGoal('');
      setReviewPrompt('');
      setShowForm(false);
      onToast?.('已启动通宵值守循环');
      onChanged();
    } catch (err) {
      onToast?.(err instanceof Error ? err.message : '启动失败');
    } finally {
      setSubmitting(false);
    }
  };

  const runAction = async (id: string, action: () => Promise<unknown>, okMsg: string) => {
    setBusyId(id);
    try {
      await action();
      onToast?.(okMsg);
      onChanged();
    } catch (err) {
      onToast?.(err instanceof Error ? err.message : '操作失败');
    } finally {
      setBusyId(null);
    }
  };

  const handleSaveSteer = async (id: string) => {
    setBusyId(id);
    try {
      await api.updateAutopilot(id, {
        goal: editGoal.trim() || undefined,
        reviewPrompt: editReviewPrompt.trim(),
        extendMinutes: editExtendMins || undefined,
      });
      setEditingId(null);
      setEditExtendMins(0);
      onToast?.('已更新值守方向与体验侧重点，将在下一轮生效');
      onChanged();
    } catch (err) {
      onToast?.(err instanceof Error ? err.message : '更新失败');
    } finally {
      setBusyId(null);
    }
  };

  const canLaunch = !readOnly && (!isStudio || studioProjects.length > 0);

  return (
    <div className="space-y-2">
      {/* Header row */}
      <div className="flex items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 min-w-0">
          <Moon className={`w-3.5 h-3.5 shrink-0 ${runningCount > 0 ? 'text-[#7aa7f7]' : 'text-[#8b95a6]'}`} />
          <span className="text-[12px] font-medium text-[#e6eaf0]">通宵值守</span>
          {runningCount > 0 ? (
            <span className="text-[10.5px] px-1.5 py-0.5 rounded-full bg-[#7aa7f7]/15 text-[#7aa7f7] border border-[#7aa7f7]/35 tabular-nums">
              {runningCount} 运行中
            </span>
          ) : (
            <span className="text-[11px] text-[#8b95a6]">Autopilot</span>
          )}
        </div>
        {canLaunch && (
          <button
            type="button"
            onClick={() => setShowForm((v) => !v)}
            className={`h-[24px] px-2 rounded-[6px] text-[11px] inline-flex items-center gap-1 border transition-colors cursor-pointer ${
              showForm
                ? 'bg-[#171c23] border-[#7aa7f7]/50 text-[#7aa7f7]'
                : 'bg-[#12161c] border-[#232a34] text-[#98a2b3] hover:text-[#e6eaf0] hover:border-[#2f3a48]'
            }`}
          >
            <Plus className="w-3 h-3" />
            <span>{showForm ? '收起' : '启动值守'}</span>
          </button>
        )}
      </div>

      {/* Inline Launch Form */}
      {showForm && canLaunch && (
        <div className="p-3 rounded-[9px] border border-[#2b3442] bg-[#12161c] space-y-2.5">
          {isStudio && (
            <div>
              <label className="block text-[11px] text-[#8b95a6] mb-1">目标项目</label>
              <select
                value={targetProjectId}
                onChange={(e) => setTargetProjectId(e.target.value)}
                className="w-full h-[30px] px-2 rounded-[7px] bg-[#0c0f13] border border-[#232a34] text-[12px] text-[#e6eaf0] focus:border-[#7aa7f7] focus:outline-none"
              >
                {studioProjects.map((sp) => (
                  <option key={sp.id} value={sp.id}>
                    {sp.name}
                  </option>
                ))}
              </select>
            </div>
          )}

          <div>
            <input
              type="text"
              value={title}
              onChange={(e) => setTitle(e.target.value)}
              placeholder="任务标题（选填，例如：新地图玩法通宵打磨）"
              className="w-full h-[30px] px-2.5 rounded-[7px] bg-[#0c0f13] border border-[#232a34] text-[12px] text-[#e6eaf0] placeholder:text-[#8b95a6] focus:border-[#7aa7f7] focus:outline-none"
            />
          </div>

          <div>
            <textarea
              rows={3}
              value={goal}
              onChange={(e) => setGoal(e.target.value)}
              placeholder="总目标、核心标准与体验要求（持续保留同一条研发会话上下文，时间不到优化不止）…"
              className="w-full px-2.5 py-2 rounded-[7px] bg-[#0c0f13] border border-[#232a34] text-[12px] text-[#e6eaf0] placeholder:text-[#8b95a6] focus:border-[#7aa7f7] focus:outline-none resize-y leading-[1.5]"
            />
          </div>

          {reviewEachRound && (
            <div>
              <textarea
                rows={2}
                value={reviewPrompt}
                onChange={(e) => setReviewPrompt(e.target.value)}
                placeholder="本次体验官审查侧重点（选填，留空走「设置 → 系统提示词」里的默认体验官视角；例如：重点拿实机截图和概念图对比体素精致度，严防随手捏）…"
                className="w-full px-2.5 py-1.5 rounded-[7px] bg-[#0c0f13] border border-[#232a34] text-[11.5px] text-[#e6eaf0] placeholder:text-[#8b95a6] focus:border-[#7aa7f7] focus:outline-none resize-y leading-[1.45]"
              />
            </div>
          )}

          <div className="flex flex-wrap items-center gap-1.5">
            <span className="text-[11px] text-[#8b95a6] mr-0.5">时长:</span>
            {DURATION_PRESETS.map((p) => (
              <button
                key={p.hours}
                type="button"
                onClick={() => setDurationHours(p.hours)}
                className={`h-[24px] px-2 rounded-[6px] text-[11px] border transition-colors cursor-pointer ${
                  durationHours === p.hours
                    ? 'bg-[#7aa7f7]/15 border-[#7aa7f7]/50 text-[#7aa7f7] font-medium'
                    : 'bg-[#0c0f13] border-[#232a34] text-[#98a2b3] hover:text-[#e6eaf0]'
                }`}
              >
                {p.label}
              </button>
            ))}
          </div>

          <div className="flex items-center justify-between gap-2 text-[11px] text-[#98a2b3]">
            <label className="inline-flex items-center gap-1.5 cursor-pointer select-none">
              <input
                type="checkbox"
                checked={reviewEachRound}
                onChange={(e) => setReviewEachRound(e.target.checked)}
                className="accent-[#7aa7f7]"
              />
              <span>每轮由独立体验官试玩反馈</span>
            </label>
            <label className="inline-flex items-center gap-1">
              <span>上限</span>
              <input
                type="number"
                min={1}
                max={80}
                value={maxRounds}
                onChange={(e) => setMaxRounds(Math.max(1, Math.min(80, Number(e.target.value) || 30)))}
                className="w-[46px] h-[22px] px-1.5 rounded bg-[#0c0f13] border border-[#232a34] text-[#e6eaf0] text-center tabular-nums"
              />
              <span>轮</span>
            </label>
          </div>

          <div className="flex items-center justify-end gap-2 pt-1">
            <button
              type="button"
              onClick={() => setShowForm(false)}
              className="h-[28px] px-2.5 rounded-[7px] text-[11.5px] text-[#98a2b3] hover:text-[#e6eaf0] hover:bg-[#171c23] cursor-pointer"
            >
              取消
            </button>
            <button
              type="button"
              disabled={submitting || !goal.trim()}
              onClick={() => void handleStart()}
              className="h-[28px] px-3 rounded-[7px] text-[11.5px] font-medium bg-[#7aa7f7] text-[#07101c] hover:bg-[#8fb6f9] disabled:opacity-45 transition-colors cursor-pointer inline-flex items-center gap-1"
            >
              {submitting && <Loader2 className="w-3 h-3 animate-spin" />}
              <span>立即启动 ({durationHours}h)</span>
            </button>
          </div>
        </div>
      )}

      {/* Active / Paused Autopilot Cards */}
      {activeList.length > 0 && (
        <div className="space-y-2">
          {activeList.map((ap) => {
            const isRunning = ap.status === 'running';
            const isReview = ap.phase === 'review';
            const isBusy = busyId === ap.id;
            const isEditing = editingId === ap.id;

            return (
              <div
                key={ap.id}
                className={`p-2.5 rounded-[9px] border transition-colors ${
                  isRunning
                    ? 'bg-[#12161c] border-[#7aa7f7]/35'
                    : 'bg-[#12161c] border-[#e2b04a]/35'
                }`}
              >
                <div className="flex items-start justify-between gap-2">
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-1.5 flex-wrap">
                      {isStudio && ap.projectName && (
                        <button
                          type="button"
                          onClick={() => onSelectProject?.(ap.projectId)}
                          className="text-[10.5px] px-1.5 py-0.5 rounded bg-[#171c23] border border-[#232a34] text-[#58c08d] hover:border-[#58c08d]/50 cursor-pointer"
                        >
                          {ap.projectName}
                        </button>
                      )}
                      <span className="text-[12.5px] font-medium text-[#e6eaf0] truncate">{ap.title}</span>
                    </div>
                    <div className="mt-1 flex items-center gap-2 flex-wrap text-[11px]">
                      {isRunning ? (
                        <span
                          className={`inline-flex items-center gap-1 px-1.5 py-0.5 rounded-full border ${
                            isReview
                              ? 'bg-[#58c08d]/15 text-[#58c08d] border-[#58c08d]/35'
                              : 'bg-[#7aa7f7]/15 text-[#7aa7f7] border-[#7aa7f7]/35'
                          }`}
                        >
                          <Loader2 className="w-2.5 h-2.5 animate-spin" />
                          <span>
                            {isReview
                              ? `体验官试玩 #${ap.currentRound}`
                              : `研发第 ${ap.currentRound || 1}/${ap.maxRounds} 轮`}
                          </span>
                        </span>
                      ) : (
                        <span className="inline-flex items-center gap-1 px-1.5 py-0.5 rounded-full bg-[#e2b04a]/15 text-[#e2b04a] border border-[#e2b04a]/35">
                          <Pause className="w-2.5 h-2.5" />
                          <span>已暂停 · 第 {ap.currentRound}/{ap.maxRounds} 轮</span>
                        </span>
                      )}
                      <span className="text-[#8b95a6] inline-flex items-center gap-1 tabular-nums">
                        <Clock className="w-3 h-3" />
                        <span>{formatRemaining(ap.deadlineAt, nowMs)}</span>
                      </span>
                    </div>
                  </div>
                </div>

                <div className="mt-1.5 text-[11.5px] text-[#98a2b3] line-clamp-2 leading-[1.45]">
                  {ap.goal}
                </div>

                {ap.lastSummary && (
                  <div className="mt-1.5 px-2 py-1 rounded-[6px] bg-[#0c0f13] border border-[#232a34]/70 text-[11px] text-[#8b95a6] line-clamp-2 leading-[1.45]">
                    {ap.lastSummary}
                  </div>
                )}

                {/* Controls bar */}
                <div className="mt-2 flex items-center justify-between gap-1.5 flex-wrap">
                  <div className="flex items-center gap-2.5">
                    {isStudio && ap.projectId !== project.id ? (
                      <button
                        type="button"
                        onClick={() => onSelectProject?.(ap.projectId)}
                        className="text-[11px] text-[#7aa7f7] hover:underline inline-flex items-center gap-1 cursor-pointer"
                      >
                        <ExternalLink className="w-3 h-3" />
                        <span>进入项目查看</span>
                      </button>
                    ) : (
                      <>
                        {(ap.buildThreadId || ap.activeThreadId) && (
                          <button
                            type="button"
                            onClick={() => onSelectThread(ap.buildThreadId || ap.activeThreadId!)}
                            className="text-[11px] text-[#7aa7f7] hover:underline inline-flex items-center gap-1 cursor-pointer"
                          >
                            <ExternalLink className="w-3 h-3" />
                            <span>研发会话</span>
                          </button>
                        )}
                        {ap.reviewThreadId && (
                          <button
                            type="button"
                            onClick={() => onSelectThread(ap.reviewThreadId!)}
                            className="text-[11px] text-[#58c08d] hover:underline inline-flex items-center gap-1 cursor-pointer"
                          >
                            <ExternalLink className="w-3 h-3" />
                            <span>体验官</span>
                          </button>
                        )}
                      </>
                    )}
                  </div>

                  {!readOnly && (
                    <div className="flex items-center gap-1">
                      {isRunning ? (
                        <button
                          type="button"
                          disabled={isBusy}
                          onClick={() =>
                            void runAction(ap.id, () => api.pauseAutopilot(ap.id), '已暂停（本轮结束后不再续跑）')
                          }
                          className="h-[22px] px-1.5 rounded-[5px] text-[10.5px] bg-[#171c23] border border-[#232a34] text-[#e2b04a] hover:border-[#e2b04a]/50 inline-flex items-center gap-1 cursor-pointer disabled:opacity-50"
                        >
                          <Pause className="w-2.5 h-2.5" />
                          <span>暂停</span>
                        </button>
                      ) : (
                        <button
                          type="button"
                          disabled={isBusy}
                          onClick={() =>
                            void runAction(ap.id, () => api.resumeAutopilot(ap.id), '已恢复通宵值守')
                          }
                          className="h-[22px] px-1.5 rounded-[5px] text-[10.5px] bg-[#171c23] border border-[#232a34] text-[#58c08d] hover:border-[#58c08d]/50 inline-flex items-center gap-1 cursor-pointer disabled:opacity-50"
                        >
                          <Play className="w-2.5 h-2.5" />
                          <span>继续</span>
                        </button>
                      )}
                      <button
                        type="button"
                        disabled={isBusy}
                        onClick={() => {
                          if (isEditing) {
                            setEditingId(null);
                          } else {
                            setEditingId(ap.id);
                            setEditGoal(ap.goal);
                            setEditReviewPrompt(ap.reviewPrompt || '');
                            setEditExtendMins(0);
                          }
                        }}
                        className="h-[22px] px-1.5 rounded-[5px] text-[10.5px] bg-[#171c23] border border-[#232a34] text-[#98a2b3] hover:text-[#e6eaf0] inline-flex items-center gap-1 cursor-pointer"
                      >
                        <Pencil className="w-2.5 h-2.5" />
                        <span>调方向</span>
                      </button>
                      <button
                        type="button"
                        disabled={isBusy}
                        onClick={() => {
                          if (!window.confirm(`确定立即停止通宵值守「${ap.title}」并终止当前轮次吗？`)) return;
                          void runAction(ap.id, () => api.stopAutopilot(ap.id), '已停止通宵值守');
                        }}
                        className="h-[22px] px-1.5 rounded-[5px] text-[10.5px] bg-[#171c23] border border-[#232a34] text-[#ef7a7a] hover:border-[#ef7a7a]/50 inline-flex items-center gap-1 cursor-pointer disabled:opacity-50"
                      >
                        <Square className="w-2.5 h-2.5" />
                        <span>停止</span>
                      </button>
                    </div>
                  )}
                </div>

                {/* Inline Steer / Extend box */}
                {isEditing && !readOnly && (
                  <div className="mt-2 pt-2 border-t border-[#232a34] space-y-2">
                    <textarea
                      rows={2}
                      value={editGoal}
                      onChange={(e) => setEditGoal(e.target.value)}
                      placeholder="总目标与制作标准…"
                      className="w-full px-2 py-1.5 rounded-[6px] bg-[#0c0f13] border border-[#232a34] text-[11.5px] text-[#e6eaf0] focus:border-[#7aa7f7] focus:outline-none"
                    />
                    <textarea
                      rows={2}
                      value={editReviewPrompt}
                      onChange={(e) => setEditReviewPrompt(e.target.value)}
                      placeholder="体验官审查侧重点（选填，留空则沿用设置面板默认体验官）…"
                      className="w-full px-2 py-1.5 rounded-[6px] bg-[#0c0f13] border border-[#232a34] text-[11px] text-[#e6eaf0] placeholder:text-[#8b95a6] focus:border-[#7aa7f7] focus:outline-none"
                    />
                    <div className="flex items-center justify-between gap-2">
                      <div className="flex items-center gap-1">
                        {[60, 120, 240].map((m) => (
                          <button
                            key={m}
                            type="button"
                            onClick={() => setEditExtendMins((v) => (v === m ? 0 : m))}
                            className={`h-[22px] px-1.5 rounded text-[10.5px] border cursor-pointer ${
                              editExtendMins === m
                                ? 'bg-[#7aa7f7]/15 border-[#7aa7f7]/50 text-[#7aa7f7]'
                                : 'bg-[#0c0f13] border-[#232a34] text-[#8b95a6] hover:text-[#e6eaf0]'
                            }`}
                          >
                            +{m / 60}h
                          </button>
                        ))}
                      </div>
                      <div className="flex items-center gap-1.5">
                        <button
                          type="button"
                          onClick={() => setEditingId(null)}
                          className="h-[22px] px-2 rounded text-[11px] text-[#8b95a6] hover:text-[#e6eaf0] cursor-pointer"
                        >
                          取消
                        </button>
                        <button
                          type="button"
                          disabled={isBusy}
                          onClick={() => void handleSaveSteer(ap.id)}
                          className="h-[22px] px-2.5 rounded text-[11px] font-medium bg-[#7aa7f7] text-[#07101c] cursor-pointer disabled:opacity-50"
                        >
                          保存
                        </button>
                      </div>
                    </div>
                  </div>
                )}
              </div>
            );
          })}
        </div>
      )}

      {/* Historical completed/stopped autopilots */}
      {historyList.length > 0 && (
        <div>
          <button
            type="button"
            onClick={() => setShowHistory((v) => !v)}
            className="flex items-center gap-1 text-[11px] text-[#8b95a6] hover:text-[#e6eaf0] cursor-pointer"
          >
            {showHistory ? <ChevronDown className="w-3 h-3" /> : <ChevronRight className="w-3 h-3" />}
            <span>历史值守记录 ({historyList.length})</span>
          </button>
          {showHistory && (
            <div className="mt-1.5 space-y-1">
              {historyList.slice(0, 6).map((ap) => (
                <div
                  key={ap.id}
                  className="px-2.5 py-1.5 rounded-[7px] bg-[#12161c]/70 border border-[#232a34]/70 flex items-center justify-between gap-2 text-[11.5px]"
                >
                  <div className="flex items-center gap-1.5 min-w-0">
                    {ap.status === 'completed' ? (
                      <CheckCircle2 className="w-3.5 h-3.5 text-[#58c08d] shrink-0" />
                    ) : (
                      <XCircle className="w-3.5 h-3.5 text-[#8b95a6] shrink-0" />
                    )}
                    {isStudio && ap.projectName && (
                      <span className="text-[10.5px] text-[#58c08d] shrink-0">{ap.projectName}</span>
                    )}
                    <span className="text-[#cfd6e2] truncate">{ap.title}</span>
                  </div>
                  <div className="flex items-center gap-2 shrink-0">
                    {!isStudio && ap.buildThreadId && (
                      <button
                        type="button"
                        onClick={() => onSelectThread(ap.buildThreadId!)}
                        className="text-[10.5px] text-[#7aa7f7] hover:underline cursor-pointer"
                      >
                        研发
                      </button>
                    )}
                    {!isStudio && ap.reviewThreadId && (
                      <button
                        type="button"
                        onClick={() => onSelectThread(ap.reviewThreadId!)}
                        className="text-[10.5px] text-[#58c08d] hover:underline cursor-pointer"
                      >
                        体验
                      </button>
                    )}
                    <span className="text-[10.5px] text-[#8b95a6] tabular-nums">
                      {ap.currentRound} 轮 · {ap.status === 'completed' ? '已完成' : '已停止'}
                    </span>
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
