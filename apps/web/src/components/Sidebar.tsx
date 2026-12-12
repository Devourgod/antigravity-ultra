import { BookOpen, Compass, FolderKanban, Plus, Server, Settings, Shield, Trash2, Users, Volume2, VolumeX, X } from 'lucide-react';
import type { AuthStatus, NodeInfo, Project, StudioOverview, SystemStatus } from '../types';

interface SidebarProps {
  projects: Project[];
  currentProject?: Project;
  studioOverview?: StudioOverview | null;
  nodes?: NodeInfo[];
  connected: boolean;
  systemStatus?: SystemStatus;
  authStatus?: AuthStatus | null;
  mobileOpen: boolean;
  onCloseMobile: () => void;
  onSelectProject: (projectId: string) => void;
  onPrefetchProject?: (projectId: string) => void;
  onNewProject: () => void;
  onDeleteProject: (project: Project) => void;
  onOpenLibrary: () => void;
  onOpenSettings: (tab?: 'engine' | 'nodes' | 'prompts' | 'general' | 'memory') => void;
  onOpenTeam: () => void;
  soundEnabled: boolean;
  onOpenSound: () => void;
}

/* Slim left rail dedicated to Projects (matching Claude Projects 3-column layout: Left=Projects, Center=Butler Chat, Right=Threads & Context) */
export function Sidebar({
  projects,
  currentProject,
  studioOverview,
  nodes = [],
  connected,
  systemStatus,
  authStatus,
  mobileOpen,
  onCloseMobile,
  onSelectProject,
  onPrefetchProject,
  onNewProject,
  onDeleteProject,
  onOpenLibrary,
  onOpenSettings,
  onOpenTeam,
  soundEnabled,
  onOpenSound,
}: SidebarProps) {
  const isAdmin = !authStatus || Boolean(authStatus.user?.isAdmin);
  const authEnabled = Boolean(authStatus?.authEnabled);
  const userLabel = authEnabled
    ? authStatus?.user?.displayName || authStatus?.user?.username || '当前账号'
    : '开启多人权限';
  const engineName =
    systemStatus?.provider === 'agy'
      ? 'Antigravity (agy)'
      : systemStatus?.provider === 'claude'
        ? 'Claude Code (claude)'
        : systemStatus?.provider === 'codex'
          ? 'Codex CLI (codex)'
          : systemStatus?.provider === 'gemini-cli'
          ? 'Gemini CLI (OAuth)'
          : systemStatus?.provider === 'gemini'
            ? 'Gemini SDK'
            : 'Mock 演示';
  const remoteNodes = nodes.filter((n) => !n.isLocal && n.id !== 'local');
  const onlineRemoteCount = remoteNodes.filter((n) => n.online).length;
  const totalOnlineNodes = nodes.filter((n) => n.isLocal || n.online).length;

  const inner = (
    <aside className="relative w-[216px] h-full bg-[#12161c] border-r border-[#232a34] flex flex-col min-h-0 px-2.5 pt-4 pb-2.5 select-none">
      {/* Brand */}
      <div className="flex items-center gap-2.5 px-2 pb-4">
        <span
          className="w-7 h-7 rounded-[8px] flex items-center justify-center font-bold text-[13px] text-[#07101c] shrink-0"
          style={{ background: 'linear-gradient(135deg, #7aa7f7, #58c08d)' }}
        >
          A
        </span>
        <div className="min-w-0 flex-1">
          <div className="text-[13.5px] font-semibold tracking-[0.2px] text-[#e6eaf0] leading-tight">
            AGU
          </div>
          <div className="text-[11px] text-[#8b95a6] leading-tight mt-0.5">Antigravity Ultra</div>
        </div>
        <button
          type="button"
          onClick={onCloseMobile}
          title="收起侧栏"
          className="lg:hidden w-7 h-7 rounded-md flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23] cursor-pointer"
        >
          <X className="w-4 h-4" />
        </button>
      </div>

      {/* Quick actions + Studio HQ */}
      <div className="space-y-0.5 pb-3 border-b border-[#232a34]">
        {isAdmin && (() => {
          const studioId = studioOverview?.project?.id || 'prj_studio_hq';
          const isStudioActive = currentProject?.id === studioId;
          const totalRunning = (studioOverview?.projects || []).reduce((acc, p) => acc + (p.runningCount || 0), 0);
          const totalWaiting = (studioOverview?.projects || []).reduce((acc, p) => acc + (p.waitingCount || 0), 0);
          const gCount = studioOverview?.globalMemoryStats?.totalCount || 0;
          return (
            <button
              type="button"
              onMouseEnter={() => onPrefetchProject?.(studioId)}
              onClick={() => {
                onSelectProject(studioId);
                onCloseMobile();
              }}
              className={`w-full flex items-center gap-2 px-2.5 py-[7.5px] rounded-[8px] border text-left transition-colors cursor-pointer mb-1 ${
                isStudioActive
                  ? 'bg-[#171c23] border-[#7aa7f7]/55 text-[#e6eaf0] font-medium'
                  : 'bg-[#12161c] border-[#232a34]/80 text-[#cfd6e2] hover:bg-[#1e2630] hover:border-[#2f3a48]'
              }`}
            >
              <Compass
                className={`w-3.5 h-3.5 shrink-0 ${
                  isStudioActive ? 'text-[#7aa7f7]' : 'text-[#58c08d]'
                }`}
              />
              <div className="min-w-0 flex-1">
                <div className="text-[12.5px] leading-tight truncate">工作室总控</div>
                <div className="text-[10px] text-[#8b95a6] leading-tight mt-0.5 truncate">
                  {`跨项目统筹${gCount > 0 ? ` · 全局记忆 ${gCount}` : ''}`}
                </div>
              </div>
              {totalWaiting > 0 ? (
                <span className="text-[10px] px-1.5 py-0.5 rounded-full bg-[#e2b04a]/15 text-[#e2b04a] border border-[#e2b04a]/35 tabular-nums shrink-0">
                  {totalWaiting}
                </span>
              ) : totalRunning > 0 ? (
                <span className="text-[10px] px-1.5 py-0.5 rounded-full bg-[#7aa7f7]/15 text-[#7aa7f7] border border-[#7aa7f7]/35 tabular-nums shrink-0">
                  {totalRunning}
                </span>
              ) : null}
            </button>
          );
        })()}
        {isAdmin && (
          <button
            type="button"
            onClick={() => {
              onNewProject();
              onCloseMobile();
            }}
            className="w-full flex items-center gap-2 px-2.5 py-[7px] rounded-[7px] text-[12.5px] text-[#98a2b3] hover:text-[#e6eaf0] hover:bg-[#171c23] transition-colors cursor-pointer"
          >
            <Plus className="w-3.5 h-3.5 text-[#7aa7f7]" />
            <span>新建项目</span>
          </button>
        )}
        {currentProject && (
          <button
            type="button"
            onClick={() => {
              onOpenLibrary();
              onCloseMobile();
            }}
            className="w-full flex items-center gap-2 px-2.5 py-[7px] rounded-[7px] text-[12.5px] text-[#98a2b3] hover:text-[#e6eaf0] hover:bg-[#171c23] transition-colors cursor-pointer"
          >
            <BookOpen className="w-3.5 h-3.5 text-[#8b95a6]" />
            <span>资料与看板库</span>
          </button>
        )}
      </div>

      {/* Projects list */}
      <div className="px-2 pt-3.5 pb-1.5 text-[10.5px] tracking-[0.09em] uppercase text-[#8b95a6]">
        项目
      </div>
      <div className="flex-1 overflow-y-auto min-h-0 flex flex-col gap-0.5">
        {projects.length === 0 ? (
          <div className="px-2 py-4 text-[12px] text-[#8b95a6]">
            {isAdmin ? '还没有项目' : '暂未分配可访问的项目'}
          </div>
        ) : (
          projects.map((p) => {
            const isCurrent = currentProject?.id === p.id;
            return (
              <div
                key={p.id}
                className={`group flex items-center rounded-[7px] border transition-colors ${
                  isCurrent
                    ? 'bg-[#171c23] text-[#e6eaf0] border-[#232a34] font-medium'
                    : 'border-transparent text-[#98a2b3] hover:bg-[#1e2630] hover:text-[#e6eaf0]'
                }`}
              >
                <button
                  type="button"
                  onMouseEnter={() => onPrefetchProject?.(p.id)}
                  onFocus={() => onPrefetchProject?.(p.id)}
                  onPointerDown={() => onPrefetchProject?.(p.id)}
                  onClick={() => {
                    onSelectProject(p.id);
                    onCloseMobile();
                  }}
                  className="flex-1 min-w-0 flex items-center gap-2 pl-2.5 pr-1 py-[7.5px] text-[13px] text-left cursor-pointer"
                >
                  <FolderKanban
                    className={`w-3.5 h-3.5 shrink-0 ${
                      isCurrent ? 'text-[#7aa7f7]' : 'text-[#8b95a6]'
                    }`}
                  />
                  <span className="truncate flex-1">{p.name}</span>
                  {p.myRole === 'viewer' && (
                    <span className="text-[9.5px] px-1.5 py-0.5 rounded bg-[#0c0f13] border border-[#232a34] text-[#8b95a6] shrink-0">
                      只读
                    </span>
                  )}
                </button>
                {isAdmin && (
                  <button
                    type="button"
                    onClick={(e) => {
                      e.stopPropagation();
                      onDeleteProject(p);
                    }}
                    title={`删除项目「${p.name}」`}
                    className="w-6 h-6 mr-1 rounded-[5px] flex items-center justify-center shrink-0 text-[#8b95a6] hover:text-[#ef7a7a] hover:bg-[#ef7a7a]/15 opacity-0 group-hover:opacity-100 focus:opacity-100 transition-opacity cursor-pointer"
                  >
                    <Trash2 className="w-3.5 h-3.5" />
                  </button>
                )}
              </div>
            );
          })
        )}
      </div>

      {/* Multi-Node status shortcut */}
      {isAdmin && (
        <div className="mt-2 pt-2 border-t border-[#232a34]">
          <button
            type="button"
            onClick={() => {
              onOpenSettings('nodes');
              onCloseMobile();
            }}
            title="管理本机与远程执行节点"
            className="w-full flex items-center gap-2 px-2 py-1.5 rounded-[7px] text-left hover:bg-[#171c23] transition-colors cursor-pointer group"
          >
            <Server className="w-3.5 h-3.5 text-[#7aa7f7] shrink-0" />
            <div className="min-w-0 flex-1">
              <div className="text-[12px] text-[#cfd6e2] group-hover:text-[#e6eaf0] truncate leading-tight">
                执行节点
              </div>
              <div className="text-[10px] text-[#8b95a6] truncate leading-tight mt-0.5">
                {remoteNodes.length > 0
                  ? `本机 + ${onlineRemoteCount}/${remoteNodes.length} 台远程在线`
                  : '仅本机 · 可添加远程节点'}
              </div>
            </div>
            <span className="inline-flex items-center gap-1 text-[10px] px-1.5 py-0.5 rounded-full bg-[#0c0f13] border border-[#232a34] text-[#98a2b3] tabular-nums shrink-0">
              <span
                className={`w-1.5 h-1.5 rounded-full ${
                  remoteNodes.length > 0 && onlineRemoteCount === 0 ? 'bg-[#e2b04a]' : 'bg-[#58c08d]'
                }`}
              />
              <span>{Math.max(1, totalOnlineNodes)}</span>
            </span>
          </button>
        </div>
      )}

      {/* Team & Account button */}
      <div className="mt-1.5 pt-1.5 border-t border-[#232a34]">
        <button
          type="button"
          onClick={() => {
            onOpenTeam();
            onCloseMobile();
          }}
          className="w-full flex items-center gap-2 px-2 py-1.5 rounded-[7px] text-left hover:bg-[#171c23] transition-colors cursor-pointer group"
          title={authEnabled ? (isAdmin ? '成员、邀请与项目权限' : '我的账号与退出') : '初始化管理员，开启公网多账号登录'}
        >
          <span className="w-6 h-6 rounded-full bg-[#171c23] border border-[#2b3442] flex items-center justify-center text-[11px] font-semibold text-[#7aa7f7] shrink-0">
            {authEnabled ? (
              (userLabel.slice(0, 1) || 'U').toUpperCase()
            ) : (
              <Shield className="w-3.5 h-3.5 text-[#7aa7f7]" />
            )}
          </span>
          <div className="min-w-0 flex-1">
            <div className="text-[12px] text-[#e6eaf0] group-hover:text-[#7aa7f7] truncate leading-tight">
              {userLabel}
            </div>
            <div className="text-[10px] text-[#8b95a6] truncate leading-tight mt-0.5">
              {authEnabled ? (isAdmin ? '管理员 · 权限管理' : '账号与密码') : '单机模式 · 点击配置'}
            </div>
          </div>
          <Users className="w-3.5 h-3.5 text-[#8b95a6] shrink-0" />
        </button>
      </div>

      {/* Footer status & Settings */}
      <div className="mt-1.5 pt-2 px-1.5 border-t border-[#232a34] flex items-center justify-between gap-2">
        <div className="min-w-0">
          <div className="flex items-center gap-1.5 text-[10.5px] text-[#8b95a6]">
            <span
              className={`w-1.5 h-1.5 rounded-full shrink-0 ${
                connected ? 'bg-[#58c08d]' : 'bg-[#ef7a7a]'
              }`}
            />
            <span className="truncate">{connected ? '实时连接' : '重连中…'}</span>
          </div>
          <div className="text-[10.5px] text-[#98a2b3] pl-3 truncate mt-0.5">{engineName}</div>
        </div>
        <div className="flex items-center gap-0.5 shrink-0">
          <button
            type="button"
            onClick={() => {
              onOpenSound();
              onCloseMobile();
            }}
            title={soundEnabled ? '声音提醒已开启（点击设置）' : '声音提醒已关闭（点击设置）'}
            className={`w-7 h-7 rounded-[6px] flex items-center justify-center hover:bg-[#171c23] cursor-pointer transition-colors ${
              soundEnabled ? 'text-[#7aa7f7]' : 'text-[#8b95a6] hover:text-[#e6eaf0]'
            }`}
          >
            {soundEnabled ? <Volume2 className="w-3.5 h-3.5" /> : <VolumeX className="w-3.5 h-3.5" />}
          </button>
          {isAdmin && (
            <button
              type="button"
              onClick={() => {
                onOpenSettings('engine');
                onCloseMobile();
              }}
              title="引擎、节点、模型与项目设置"
              className="w-7 h-7 rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23] cursor-pointer"
            >
              <Settings className="w-3.5 h-3.5" />
            </button>
          )}
        </div>
      </div>
    </aside>
  );

  return (
    <>
      <div className="hidden lg:block h-full shrink-0">{inner}</div>
      {mobileOpen && (
        <div className="fixed inset-0 z-50 lg:hidden flex">
          <div className="fixed inset-0 bg-[#030508]/65" onClick={onCloseMobile} />
          <div className="relative z-10 h-full shadow-2xl">{inner}</div>
        </div>
      )}
    </>
  );
}
