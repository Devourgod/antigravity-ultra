import { useEffect, useRef, useState } from 'react';
import { ChevronDown, ChevronRight, Info, Loader2, RotateCcw, Save } from 'lucide-react';
import type { PromptsConfig, Settings } from '../types';
import { api } from '../api';

type PromptKey = keyof PromptsConfig;

interface PromptMeta {
  key: PromptKey;
  shortLabel: string;
  title: string;
  summary: string;
  whenUsed: string;
  beforeBlock: string;
  afterBlock: string;
}

const PROMPT_ITEMS: PromptMeta[] = [
  {
    key: 'coordinator',
    shortLabel: '协调器路由',
    title: '协调器（管家）路由与对话提示词',
    summary: '控制左侧主对话框里“管家”的说话风格、何时直答、何时复用旧会话 vs 开新会话，以及转交任务时如何补充背景信息。',
    whenUsed: '每次你在左侧主对话框给管家发消息时，作为 System Prompt 生效。',
    beforeBlock: `你是项目「{项目名称}」的协调器，只负责和用户自然对话、把任务路由到合适的工作会话，以及汇报进展。
目录：{项目根目录}
目标：{项目目标（如有）}
项目指令：{项目指令（如有，最多 1600 字）}`,
    afterBlock: `项目网页预览入口：[项目预览页](/p/{projectId}/index.html)（若存在 index.html）
{工作区状态账本（如有活跃 worktree/分支记录）}

当前项目会话脉搏：
{最近未归档会话的标题、状态、待办进度与最近摘要（前 8 条详述，其余单行精简）}

{MEMORY.md 总索引 + 所有置顶 [常驻] 记忆正文}

（另附函数调用工具声明：answer / dispatch / forward / verify / inspect / read_memory / write_memory / search_memory / search_history / start_autopilot / list_autopilots / stop_autopilot，支持同轮并行多动作调用，以及最近 14 条主对话记录）`,
  },
  {
    key: 'coordinatorReport',
    shortLabel: '管家汇报',
    title: '管家进展汇报提示词',
    summary: '控制后台工作会话完成、等待拍板、等待授权或异常时，管家主动发到左侧主对话里的总结口吻、长度与文档/试玩链接附带规则。',
    whenUsed: '工作会话结束或需要你介入时，后台触发管家汇报生效。',
    beforeBlock: `你是项目「{项目名称}」的贴身管家（协调器）。
本轮汇报关联的会话完整标题：{会话标题}`,
    afterBlock: `硬性输出约束：必须在句子里原样提到会话完整标题 {会话标题}（不要改字，不要在标题外加书名号或引号），只输出给用户看的最终汇报正文，不要输出 JSON。

--- User 消息（系统自动拼入） ---
会话标题：{会话标题}
事件类型：{completed / waiting_decision / waiting_permission / waiting_merge / failed}
本轮新产出/更新的可直达文档或试玩页（如有）
本轮最新摘要/结果：{会话本轮交付摘要，最多 2400 字}`,
  },
  {
    key: 'sessionWork',
    shortLabel: '工作会话',
    title: '工作会话（执行代理）工作原则',
    summary: '控制右侧具体干活的工作会话沟通口吻与记忆分工；各 AGU MCP 工具用法已直接写在工具 Schema 描述中，此处保持极简即可。',
    whenUsed: '每个工作会话首次启动（或重建 ACP 上下文）时拼入开场提示词；同会话内续聊沿用既有上下文，不再重复注入。',
    beforeBlock: `你是项目「{项目名称}」的工作会话，工作目录：{实际工作目录}。
项目目标：{项目目标（如有）}
项目约定：{项目指令（如有，最多 3000 字）}

{项目静态地图（AGENTS.md 等，如有）}
{MEMORY.md 总索引 + 置顶 [常驻] 记忆正文（含继承的工作室全局记忆）}

（任务计划直接用原生 update_steps，工作台会自动同步；AGU MCP 工具按会话角色由协议原生暴露，不再在文本里重复罗列）

（注：仅独立验收或体验官会话会自动附加「严禁修改业务源码」的只读约束）`,
    afterBlock: `（若重建上下文接续历史会话）
=== 早期对话脉络 ===
- 早期用户：{前几轮诉求摘要}
- 最近一次交付结论：{上轮报告摘要}

用户任务 / 本轮最新指令：
{你本轮发送的消息正文 + 上传图片/附件的本地路径}`,
  },
  {
    key: 'memoryScribe',
    shortLabel: '记忆沉淀',
    title: '会话后自动记忆沉淀（Scribe）提示词',
    summary: '控制每次工作会话完成后，后台如何把真实进展、核心文件与未做尾巴精炼归并到 modules/*.md 主题记忆文件及 MEMORY.md 总索引。',
    whenUsed: '工作会话完成（completed / waiting_merge）2 秒后，后台异步执行。',
    beforeBlock: `（你的规则正文直接作为 System Prompt 主体开头）`,
    afterBlock: `【系统自动追加 JSON 输出协议（防改坏解析）】
只输出这一个 JSON 对象，不要 Markdown 代码块外的多余文字：
{"op":"upsert","path":"modules/xxx.md","title":"简短中文主题名（不超过18字）","summary":"50-100字高密度总索引概览","body":"150-400字主题工作档案正文","reason":"一句话说明沉淀了什么"}
或：
{"op":"noop","reason":"无需沉淀的原因"}

--- User 消息（系统自动拼入） ---
项目：{项目名称} | 当前日期：{YYYY-MM-DD}
=== 现有主题记忆列表（含 path、[常驻] 标记、标题、摘要）===
=== 本次完成的工作会话 ===（会话 ID、标题、模式、用户诉求、本轮产出文档、最终交付总结）`,
  },
  {
    key: 'memoryCurator',
    shortLabel: '记忆整理',
    title: '记忆定期整理与合并（Curator）提示词',
    summary: '控制手动点击「立即整理」或 MEMORY.md 索引容量接近上限时，如何合并同模块碎片、压缩过长正文并淘汰过期记忆。',
    whenUsed: '手动触发记忆整理，或 MEMORY.md 索引超过 80% 预算自动触发时生效。',
    beforeBlock: `（你的规则正文直接作为 System Prompt 主体开头）`,
    afterBlock: `【系统自动追加 JSON 数组操作协议（防改坏解析）】
请输出一个 JSON 数组，最多 8 个操作，不要解释。操作格式：
{"op":"merge","from":["a.md","b.md"],"to":"modules/topic.md","title":"...","applies_when":"50-100字概览","body":"150-400字正文","reason":"..."}
{"op":"update","path":"a.md","title":"...","applies_when":"...","body":"...","reason":"..."}
{"op":"deprecate","path":"a.md","reason":"..."}
{"op":"add","path":"modules/new.md","title":"...","applies_when":"...","body":"...","reason":"..."}

--- User 消息（系统自动拼入） ---
所有现有主题记忆条目（含 path、[常驻] 标记、标题、适用概览、正文前 600 字）`,
  },
  {
    key: 'autopilotBuild',
    shortLabel: '值守研发',
    title: '通宵值守 · 研发主会话推进原则',
    summary: '控制通宵值守启动常驻「[值守研发]」会话时的默认推进纪律（如何落实核心制作标准、吸收体验官反馈后发散优化、发布试玩包与安全红线）。',
    whenUsed: '每次启动新通宵值守的常驻研发主会话时，自动拼入首轮任务说明；之后每轮都复用同一条研发会话上下文。',
    beforeBlock: `【AGU 通宵值守 · 持续研发主会话（第 1 / N 轮）】
项目：{项目名称} | 剩余值守时长：约 X 小时（预计截止 HH:MM）

### 总目标与核心标准
{你启动值守时填写的 goal}`,
    afterBlock: `（后续每一轮，AGU 会直接把独立体验官的 4~8 句体验感受作为新消息发回这条持续保留的研发会话，驱动它继续发散迭代，不会清空上下文或归档会话）`,
  },
  {
    key: 'autopilotReview',
    shortLabel: '值守体验官',
    title: '通宵值守 · 独立体验官审查视角（全局默认）',
    summary: '控制「[值守体验]」只读体验官以什么角度看画面、试玩和给反馈。优先级：本次启动值守单独沟通/填写的审查侧重点 ＞ 这里设置的全局默认 ＞ 内置玩家体验官底稿。',
    whenUsed: '通宵值守开启独立体验反馈时，每次体验官首次启动时注入（若本次任务单独填了专属 reviewPrompt，会置顶为最高优先级）。',
    beforeBlock: `【AGU 通宵值守 · 独立体验官会话（严格只读，不修改源码）】
项目：{项目名称} | 剩余值守时长：约 X 小时

### 用户最初定下的总目标与核心标准
{本次值守的 goal}

### 本次任务专属体验关注点（如你在对话或弹窗中单独指定，最高优先级）
{本次值守的 reviewPrompt}`,
    afterBlock: `### 研发会话刚交付的本轮说明
{研发本轮交付摘要}

（体验官的整段回复会直接转达给常驻的「[值守研发]」主会话）`,
  },
];

function normText(s?: string): string {
  return (s || '').replace(/\r\n/g, '\n').trim();
}

export function PromptSettingsPane({
  settings,
  onSettingsUpdated,
}: {
  settings: Settings | null;
  onSettingsUpdated: (updated: Settings) => void;
}) {
  const [activeKey, setActiveKey] = useState<PromptKey>('coordinator');
  const [draft, setDraft] = useState<PromptsConfig>({});
  const [showStructure, setShowStructure] = useState(false);
  const [saving, setSaving] = useState(false);
  const [msg, setMsg] = useState('');
  const [err, setErr] = useState('');

  const defaults = settings?.defaultPrompts || {};
  const savedOverrides = settings?.prompts || {};

  const prevServerRef = useRef<PromptsConfig | null>(null);

  // Sync draft when server settings first arrive or update, without clobbering keys the user is actively editing
  useEffect(() => {
    if (!settings) return;
    const defs = settings.defaultPrompts || {};
    const cur = settings.prompts || {};
    const incoming: PromptsConfig = {
      coordinator: cur.coordinator || defs.coordinator || '',
      coordinatorReport: cur.coordinatorReport || defs.coordinatorReport || '',
      sessionWork: cur.sessionWork || defs.sessionWork || '',
      memoryScribe: cur.memoryScribe || defs.memoryScribe || '',
      memoryCurator: cur.memoryCurator || defs.memoryCurator || '',
      autopilotBuild: cur.autopilotBuild || defs.autopilotBuild || '',
      autopilotReview: cur.autopilotReview || defs.autopilotReview || '',
    };
    const prevServer = prevServerRef.current;
    prevServerRef.current = incoming;
    if (!prevServer) {
      setDraft(incoming);
      return;
    }
    setDraft((prev) => {
      const next: PromptsConfig = { ...prev };
      for (const it of PROMPT_ITEMS) {
        const k = it.key;
        const wasClean = normText(prev[k]) === normText(prevServer[k]);
        if (wasClean) {
          next[k] = incoming[k];
        }
      }
      return next;
    });
  }, [settings]);

  if (!settings) {
    return (
      <div className="py-12 flex justify-center text-[#8b95a6]">
        <Loader2 className="w-5 h-5 animate-spin" />
      </div>
    );
  }

  const activeMeta = PROMPT_ITEMS.find((p) => p.key === activeKey) || PROMPT_ITEMS[0];
  const currentValue = draft[activeKey] ?? '';
  const defaultValue = defaults[activeKey] ?? '';
  const isCustomizedInDraft = normText(currentValue) !== '' && normText(currentValue) !== normText(defaultValue);

  const isKeyDirty = (k: PromptKey) => {
    const effectiveSaved = savedOverrides[k] || defaults[k] || '';
    return normText(draft[k]) !== normText(effectiveSaved);
  };
  const anyDirty = PROMPT_ITEMS.some((it) => isKeyDirty(it.key));

  const isKeyCustomized = (k: PromptKey) =>
    normText(draft[k]) !== '' && normText(draft[k]) !== normText(defaults[k]);

  const handleResetActive = () => {
    setDraft((prev) => ({ ...prev, [activeKey]: defaultValue }));
    setMsg('');
    setErr('');
  };

  const handleSave = async () => {
    setSaving(true);
    setMsg('');
    setErr('');
    try {
      const payloadPrompts: PromptsConfig = {};
      for (const item of PROMPT_ITEMS) {
        const val = normText(draft[item.key]);
        const def = normText(defaults[item.key]);
        payloadPrompts[item.key] = val === def ? '' : val;
      }
      const updated = await api.patchSettings({ prompts: payloadPrompts });
      onSettingsUpdated(updated);
      setMsg('系统提示词已保存并热生效（下一轮调用立即启用）。');
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : '保存提示词失败');
    } finally {
      setSaving(false);
    }
  };

  return (
    <div className="max-w-[680px] space-y-4">
      <div>
        <h3 className="text-[15px] font-semibold text-[#e6eaf0]">系统提示词（全局）</h3>
        <p className="text-[12.5px] text-[#98a2b3] mt-1 leading-relaxed">
          直接修改协调器、工作会话与记忆整理的核心行为规则，保存后热生效（无需重启）。动态上下文与 JSON 格式协议由系统自动拼接，单项目差异规则请继续写在「指令与记忆」。
        </p>
      </div>

      {/* 5 prompt selector pills */}
      <div className="flex flex-wrap gap-1.5">
        {PROMPT_ITEMS.map((item) => {
          const active = item.key === activeKey;
          const customized = isKeyCustomized(item.key);
          const dirty = isKeyDirty(item.key);
          return (
            <button
              key={item.key}
              type="button"
              onClick={() => {
                setActiveKey(item.key);
                setMsg('');
                setErr('');
              }}
              className={`px-3 py-1.5 rounded-[8px] text-[12px] border inline-flex items-center gap-1.5 transition-colors cursor-pointer ${
                active
                  ? 'bg-[#7aa7f7]/15 border-[#7aa7f7]/55 text-[#eef3fa] font-medium'
                  : 'bg-[#12161c] border-[#232a34] text-[#98a2b3] hover:text-[#e6eaf0] hover:border-[#344050]'
              }`}
            >
              <span>{item.shortLabel}</span>
              {dirty ? (
                <span
                  title="有未保存修改"
                  className="w-1.5 h-1.5 rounded-full bg-[#e2b04a] shrink-0"
                />
              ) : customized ? (
                <span
                  title="已自定义"
                  className="w-1.5 h-1.5 rounded-full bg-[#7aa7f7] shrink-0"
                />
              ) : null}
            </button>
          );
        })}
      </div>

      {/* Active prompt header */}
      <div className="rounded-[10px] border border-[#232a34] bg-[#12161c] p-3.5 space-y-3">
        <div className="flex items-start justify-between gap-3">
          <div className="min-w-0">
            <div className="flex items-center gap-2 flex-wrap">
              <span className="text-[13.5px] font-semibold text-[#e6eaf0]">{activeMeta.title}</span>
              <span
                className={`text-[10.5px] px-2 py-0.5 rounded-full border ${
                  isCustomizedInDraft
                    ? 'bg-[#7aa7f7]/12 border-[#7aa7f7]/40 text-[#7aa7f7]'
                    : 'bg-[#171c23] border-[#232a34] text-[#8b95a6]'
                }`}
              >
                {isCustomizedInDraft ? '已自定义' : '系统默认'}
              </span>
            </div>
            <p className="text-[11.5px] text-[#98a2b3] mt-1 leading-relaxed">{activeMeta.summary}</p>
            <p className="text-[11px] text-[#7c8799] mt-0.5">触发时机：{activeMeta.whenUsed}</p>
          </div>
          <button
            type="button"
            disabled={!isCustomizedInDraft}
            onClick={handleResetActive}
            title="将当前提示词恢复为 AGU 内置默认值"
            className="shrink-0 h-[28px] px-2.5 rounded-[7px] text-[11.5px] border border-[#232a34] bg-[#0c0f13] hover:border-[#7aa7f7]/50 text-[#98a2b3] hover:text-[#e6eaf0] inline-flex items-center gap-1 cursor-pointer disabled:opacity-40 disabled:cursor-default"
          >
            <RotateCcw className="w-3 h-3" />
            <span>恢复默认</span>
          </button>
        </div>

        {/* Collapsible transparent assembly guide */}
        <div className="rounded-[8px] border border-[#232a34] bg-[#0c0f13] overflow-hidden">
          <button
            type="button"
            onClick={() => setShowStructure((v) => !v)}
            className="w-full px-3 py-2 flex items-center justify-between gap-2 text-left text-[11.5px] text-[#98a2b3] hover:text-[#e6eaf0] hover:bg-[#141922] transition-colors cursor-pointer"
          >
            <span className="inline-flex items-center gap-1.5 min-w-0">
              <Info className="w-3.5 h-3.5 text-[#7aa7f7] shrink-0" />
              <span className="truncate">
                查看完整拼接格式（系统如何自动拼入前后动态上下文与输出协议）
              </span>
            </span>
            {showStructure ? (
              <ChevronDown className="w-3.5 h-3.5 shrink-0 text-[#8b95a6]" />
            ) : (
              <ChevronRight className="w-3.5 h-3.5 shrink-0 text-[#8b95a6]" />
            )}
          </button>

          {showStructure && (
            <div className="px-3 pb-3 pt-1.5 border-t border-[#232a34] space-y-2.5 text-[11px]">
              <div>
                <div className="text-[#7aa7f7] font-medium mb-1">① 系统自动前置拼接</div>
                <pre className="p-2 rounded-[6px] bg-[#12161c] border border-[#232a34]/80 font-mono text-[10.5px] text-[#98a2b3] whitespace-pre-wrap leading-relaxed">
                  {activeMeta.beforeBlock}
                </pre>
              </div>
              <div className="px-2.5 py-1.5 rounded-[6px] border border-[#7aa7f7]/35 bg-[#7aa7f7]/[0.07] text-[#cfe0ff] font-medium">
                ② 你的规则正文（即下方文本框内可自由编辑的部分）
              </div>
              <div>
                <div className="text-[#58c08d] font-medium mb-1">③ 系统自动后置拼接 / 输出协议</div>
                <pre className="p-2 rounded-[6px] bg-[#12161c] border border-[#232a34]/80 font-mono text-[10.5px] text-[#98a2b3] whitespace-pre-wrap leading-relaxed">
                  {activeMeta.afterBlock}
                </pre>
              </div>
            </div>
          )}
        </div>

        {/* Editable prompt textarea */}
        <div>
          <textarea
            value={currentValue}
            onChange={(e) => {
              setDraft((prev) => ({ ...prev, [activeKey]: e.target.value }));
              setMsg('');
              setErr('');
            }}
            onKeyDown={(e) => {
              if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') {
                e.preventDefault();
                if (!saving) void handleSave();
              }
            }}
            rows={13}
            spellCheck={false}
            placeholder="留空保存将自动使用系统默认提示词…"
            className="w-full px-3 py-2.5 rounded-[8px] bg-[#0c0f13] border border-[#232a34] focus:border-[#7aa7f7]/55 text-[12.5px] leading-[1.65] font-mono text-[#e6eaf0] outline-none resize-y min-h-[240px]"
          />
          <div className="mt-1.5 flex items-center justify-between text-[11px] text-[#8b95a6]">
            <span>支持 Ctrl+S 快捷保存；清空或恢复默认后保存即回退内置版本</span>
            <span className="tabular-nums">{currentValue.length} / 12000 字</span>
          </div>
        </div>
      </div>

      {msg && <div className="text-[12px] text-[#58c08d]">{msg}</div>}
      {err && <div className="text-[12px] text-[#ef7a7a]">{err}</div>}

      <div className="flex items-center justify-between gap-2 pt-1">
        <span className="text-[11.5px] text-[#8b95a6]">
          {anyDirty ? '当前有未保存的提示词改动' : '所有提示词已与服务端同步'}
        </span>
        <button
          type="button"
          disabled={saving || !anyDirty}
          onClick={() => void handleSave()}
          className="px-4 py-1.5 rounded-[7px] text-[12px] font-semibold bg-[#7aa7f7] hover:brightness-105 text-[#07101c] disabled:opacity-45 inline-flex items-center gap-1.5 cursor-pointer disabled:cursor-default"
        >
          {saving ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Save className="w-3.5 h-3.5" />}
          <span>保存提示词</span>
        </button>
      </div>
    </div>
  );
}
