import { useCallback, useEffect, useState } from 'react';
import {
  Check,
  Copy,
  KeyRound,
  Link2,
  Loader2,
  LogOut,
  Plus,
  Shield,
  Trash2,
  UserCheck,
  UserPlus,
  Users,
  UserX,
  X,
} from 'lucide-react';
import type { AdminUser, AuthStatus, Invite, InviteProjectGrant, Project } from '../types';
import { api, setAuthToken } from '../api';

interface TeamModalProps {
  authStatus: AuthStatus;
  projects: Project[];
  onClose: () => void;
  onAuthChanged: () => Promise<void>;
  onToast: (msg: string) => void;
}

export function TeamModal({
  authStatus,
  projects,
  onClose,
  onAuthChanged,
  onToast,
}: TeamModalProps) {
  const isAdmin = Boolean(authStatus.user?.isAdmin);
  const authEnabled = authStatus.authEnabled;
  const [tab, setTab] = useState<'members' | 'invites' | 'account'>(
    !authEnabled ? 'account' : isAdmin ? 'members' : 'account',
  );

  // First-time Admin setup (when !authEnabled)
  const [setupUser, setSetupUser] = useState('admin');
  const [setupDisplay, setSetupDisplay] = useState('管理员');
  const [setupPwd, setSetupPwd] = useState('');
  const [setupPwd2, setSetupPwd2] = useState('');
  const [setupBusy, setSetupBusy] = useState(false);
  const [setupErr, setSetupErr] = useState('');

  // Admin: users & invites
  const [users, setUsers] = useState<AdminUser[]>([]);
  const [invites, setInvites] = useState<Invite[]>([]);
  const [loading, setLoading] = useState(false);

  // Create user form
  const [showAddUser, setShowAddUser] = useState(false);
  const [newUsername, setNewUsername] = useState('');
  const [newDisplay, setNewDisplay] = useState('');
  const [newPwd, setNewPwd] = useState('');
  const [newGlobalRole, setNewGlobalRole] = useState<'user' | 'admin'>('user');
  const [newUserGrants, setNewUserGrants] = useState<Record<string, '' | 'member' | 'viewer'>>({});
  const [userFormErr, setUserFormErr] = useState('');
  const [userFormBusy, setUserFormBusy] = useState(false);

  // Reset password inline
  const [resetUserId, setResetUserId] = useState<string | null>(null);
  const [resetPwd, setResetPwd] = useState('');

  // Create invite form
  const [invRole, setInvRole] = useState<'user' | 'admin'>('user');
  const [invNote, setInvNote] = useState('');
  const [invHours, setInvHours] = useState(168);
  const [invGrants, setInvGrants] = useState<Record<string, '' | 'member' | 'viewer'>>({});
  const [invBusy, setInvBusy] = useState(false);
  const [createdInviteUrl, setCreatedInviteUrl] = useState('');
  const [copiedUrl, setCopiedUrl] = useState(false);

  // Change own password
  const [curPwd, setCurPwd] = useState('');
  const [nextPwd, setNextPwd] = useState('');
  const [nextPwd2, setNextPwd2] = useState('');
  const [pwdBusy, setPwdBusy] = useState(false);
  const [pwdMsg, setPwdMsg] = useState('');
  const [pwdErr, setPwdErr] = useState('');

  const loadAdminData = useCallback(async () => {
    if (!authEnabled || !isAdmin) return;
    setLoading(true);
    try {
      const [uList, iList] = await Promise.all([api.adminListUsers(), api.adminListInvites()]);
      setUsers(uList);
      setInvites(iList);
    } catch (ex) {
      onToast(ex instanceof Error ? ex.message : '加载成员列表失败');
    } finally {
      setLoading(false);
    }
  }, [authEnabled, isAdmin, onToast]);

  useEffect(() => {
    void loadAdminData();
  }, [loadAdminData]);

  const handleSetupAdmin = async (e: React.FormEvent) => {
    e.preventDefault();
    if (setupPwd.length < 6) {
      setSetupErr('密码至少需要 6 位');
      return;
    }
    if (setupPwd !== setupPwd2) {
      setSetupErr('两次输入的密码不一致');
      return;
    }
    setSetupErr('');
    setSetupBusy(true);
    try {
      await api.authSetup({
        username: setupUser.trim(),
        displayName: setupDisplay.trim() || setupUser.trim(),
        password: setupPwd,
      });
      await onAuthChanged();
      onToast('已启用多账号与项目权限管理');
      setTab('members');
    } catch (ex) {
      setSetupErr(ex instanceof Error ? ex.message : '初始化失败');
    } finally {
      setSetupBusy(false);
    }
  };

  const handleCreateUser = async (e: React.FormEvent) => {
    e.preventDefault();
    setUserFormErr('');
    setUserFormBusy(true);
    try {
      const grants: InviteProjectGrant[] = [];
      if (newGlobalRole !== 'admin') {
        for (const [pid, role] of Object.entries(newUserGrants)) {
          if (role === 'member' || role === 'viewer') {
            grants.push({ projectId: pid, role });
          }
        }
      }
      await api.adminCreateUser({
        username: newUsername.trim(),
        displayName: newDisplay.trim() || undefined,
        password: newPwd,
        role: newGlobalRole,
        projects: grants,
      });
      setNewUsername('');
      setNewDisplay('');
      setNewPwd('');
      setNewGlobalRole('user');
      setNewUserGrants({});
      setShowAddUser(false);
      onToast('已创建新账号');
      await loadAdminData();
    } catch (ex) {
      setUserFormErr(ex instanceof Error ? ex.message : '创建账号失败');
    } finally {
      setUserFormBusy(false);
    }
  };

  const handleSetMemberRole = async (userId: string, projectId: string, role: '' | 'member' | 'viewer') => {
    try {
      await api.adminSetProjectMember(projectId, userId, role);
      setUsers((prev) =>
        prev.map((u) => {
          if (u.id !== userId) return u;
          const next = { ...u.projects };
          if (role) next[projectId] = role;
          else delete next[projectId];
          return { ...u, projects: next };
        }),
      );
      onToast('项目权限已更新');
    } catch (ex) {
      onToast(ex instanceof Error ? ex.message : '更新权限失败');
    }
  };

  const handleToggleDisabled = async (u: AdminUser) => {
    try {
      await api.adminUpdateUser(u.id, { disabled: !u.disabled });
      onToast(u.disabled ? `已恢复「${u.displayName}」` : `已禁用「${u.displayName}」并注销其会话`);
      await loadAdminData();
    } catch (ex) {
      onToast(ex instanceof Error ? ex.message : '操作失败');
    }
  };

  const handleResetPassword = async (u: AdminUser) => {
    if (resetPwd.length < 6) {
      onToast('新密码至少需要 6 位');
      return;
    }
    try {
      await api.adminUpdateUser(u.id, { password: resetPwd });
      setResetUserId(null);
      setResetPwd('');
      onToast(`已重置「${u.displayName}」的密码`);
    } catch (ex) {
      onToast(ex instanceof Error ? ex.message : '重置密码失败');
    }
  };

  const handleDeleteUser = async (u: AdminUser) => {
    if (!window.confirm(`确定删除账号「${u.displayName} (@${u.username})」？其当前登录态将立即失效。`)) return;
    try {
      await api.adminDeleteUser(u.id);
      onToast(`已删除账号「${u.displayName}」`);
      await loadAdminData();
    } catch (ex) {
      onToast(ex instanceof Error ? ex.message : '删除失败');
    }
  };

  const handleCreateInvite = async (e: React.FormEvent) => {
    e.preventDefault();
    setInvBusy(true);
    try {
      const grants: InviteProjectGrant[] = [];
      if (invRole !== 'admin') {
        for (const [pid, role] of Object.entries(invGrants)) {
          if (role === 'member' || role === 'viewer') {
            grants.push({ projectId: pid, role });
          }
        }
      }
      const res = await api.adminCreateInvite({
        role: invRole,
        projects: grants,
        note: invNote.trim(),
        expireHours: invHours,
      });
      const url = `${window.location.origin}/?invite=${encodeURIComponent(res.token)}`;
      setCreatedInviteUrl(url);
      setCopiedUrl(false);
      setInvNote('');
      await loadAdminData();
      onToast('已生成一次性邀请链接');
    } catch (ex) {
      onToast(ex instanceof Error ? ex.message : '生成邀请链接失败');
    } finally {
      setInvBusy(false);
    }
  };

  const handleCopyInviteUrl = async () => {
    if (!createdInviteUrl) return;
    try {
      await navigator.clipboard.writeText(createdInviteUrl);
      setCopiedUrl(true);
      onToast('邀请链接已复制到剪贴板');
      setTimeout(() => setCopiedUrl(false), 2000);
    } catch {
      onToast('请手动选中并复制链接');
    }
  };

  const handleChangeOwnPassword = async (e: React.FormEvent) => {
    e.preventDefault();
    setPwdMsg('');
    setPwdErr('');
    if (nextPwd.length < 6) {
      setPwdErr('新密码至少 6 位');
      return;
    }
    if (nextPwd !== nextPwd2) {
      setPwdErr('两次输入的新密码不一致');
      return;
    }
    setPwdBusy(true);
    try {
      await api.authChangePassword({ currentPassword: curPwd, newPassword: nextPwd });
      setCurPwd('');
      setNextPwd('');
      setNextPwd2('');
      setPwdMsg('密码修改成功');
    } catch (ex) {
      setPwdErr(ex instanceof Error ? ex.message : '修改密码失败');
    } finally {
      setPwdBusy(false);
    }
  };

  const handleLogout = async () => {
    try {
      await api.authLogout();
    } catch {
      // ignore network error; still clear local session state
    } finally {
      setAuthToken('');
      try {
        await onAuthChanged();
      } catch {
        // ignore post-logout refresh errors
      }
      onClose();
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center p-4 sm:p-8">
      <div className="fixed inset-0 bg-[#030508]/72 backdrop-blur-[3px]" onClick={onClose} />
      <div className="relative z-10 w-full max-w-[820px] max-h-[86vh] flex flex-col rounded-[14px] bg-[#12161c] border border-[#232a34] shadow-2xl shadow-black/70 overflow-hidden">
        {/* Header */}
        <div className="px-[18px] py-3.5 border-b border-[#232a34] flex items-center justify-between gap-3 shrink-0">
          <div className="flex items-center gap-2 min-w-0">
            <Users className="w-4 h-4 text-[#7aa7f7] shrink-0" />
            <h2 className="text-[13.5px] font-semibold text-[#e6eaf0] truncate">
              {!authEnabled ? '启用多人账号与项目权限' : isAdmin ? '账号、邀请与项目权限' : '我的账号'}
            </h2>
          </div>
          <button
            type="button"
            onClick={onClose}
            className="w-7 h-7 rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23] cursor-pointer"
          >
            <X className="w-4 h-4" />
          </button>
        </div>

        {/* Tabs when multi-user & admin */}
        {authEnabled && isAdmin && (
          <div className="px-4 py-2 border-b border-[#232a34] bg-[#0f1318] flex items-center gap-1.5 shrink-0 overflow-x-auto">
            {[
              { id: 'members' as const, label: '成员与项目权限', icon: Users },
              { id: 'invites' as const, label: '一次性邀请链接', icon: Link2 },
              { id: 'account' as const, label: '我的账号', icon: KeyRound },
            ].map((t) => {
              const Icon = t.icon;
              return (
                <button
                  key={t.id}
                  type="button"
                  onClick={() => setTab(t.id)}
                  className={`px-3 py-1.5 rounded-[7px] text-[12.5px] inline-flex items-center gap-1.5 border whitespace-nowrap cursor-pointer ${
                    tab === t.id
                      ? 'bg-[#171c23] border-[#2b3442] text-[#e6eaf0] font-medium'
                      : 'border-transparent text-[#8b95a6] hover:text-[#e6eaf0] hover:bg-[#171c23]/50'
                  }`}
                >
                  <Icon className="w-3.5 h-3.5 text-[#7aa7f7]" />
                  <span>{t.label}</span>
                </button>
              );
            })}
          </div>
        )}

        {/* Body */}
        <div className="flex-1 overflow-y-auto p-5 bg-[#0c0f13] min-h-0">
          {!authEnabled ? (
            <form onSubmit={(e) => void handleSetupAdmin(e)} className="max-w-[520px] mx-auto space-y-4">
              <div className="rounded-[10px] bg-[#12161c] border border-[#7aa7f7]/30 p-3.5 space-y-1.5">
                <div className="flex items-center gap-1.5 text-[13px] font-medium text-[#e6eaf0]">
                  <Shield className="w-4 h-4 text-[#7aa7f7]" />
                  <span>准备开启公网协作？先创建首个管理员账号</span>
                </div>
                <p className="text-[12px] text-[#98a2b3] leading-relaxed">
                  当前仅使用单机令牌模式。创建管理员后，所有远程浏览器都需要账号密码登录，你可以在这里为每位同事单独分配可访问的项目及「协作者 / 只读」权限；原有项目、会话和记忆会完整保留。
                </p>
              </div>

              <div className="grid sm:grid-cols-2 gap-3">
                <div>
                  <label className="block text-[12px] text-[#98a2b3] mb-1">管理员用户名</label>
                  <input
                    required
                    value={setupUser}
                    onChange={(e) => setSetupUser(e.target.value)}
                    placeholder="admin"
                    className="w-full px-3 py-2 rounded-[8px] bg-[#12161c] border border-[#232a34] focus:border-[#7aa7f7]/60 outline-none text-[13px] text-[#e6eaf0]"
                  />
                </div>
                <div>
                  <label className="block text-[12px] text-[#98a2b3] mb-1">显示昵称</label>
                  <input
                    value={setupDisplay}
                    onChange={(e) => setSetupDisplay(e.target.value)}
                    placeholder="例如：主理人"
                    className="w-full px-3 py-2 rounded-[8px] bg-[#12161c] border border-[#232a34] focus:border-[#7aa7f7]/60 outline-none text-[13px] text-[#e6eaf0]"
                  />
                </div>
              </div>
              <div className="grid sm:grid-cols-2 gap-3">
                <div>
                  <label className="block text-[12px] text-[#98a2b3] mb-1">设置密码（至少 6 位）</label>
                  <input
                    required
                    type="password"
                    value={setupPwd}
                    onChange={(e) => setSetupPwd(e.target.value)}
                    className="w-full px-3 py-2 rounded-[8px] bg-[#12161c] border border-[#232a34] focus:border-[#7aa7f7]/60 outline-none text-[13px] text-[#e6eaf0]"
                  />
                </div>
                <div>
                  <label className="block text-[12px] text-[#98a2b3] mb-1">确认密码</label>
                  <input
                    required
                    type="password"
                    value={setupPwd2}
                    onChange={(e) => setSetupPwd2(e.target.value)}
                    className="w-full px-3 py-2 rounded-[8px] bg-[#12161c] border border-[#232a34] focus:border-[#7aa7f7]/60 outline-none text-[13px] text-[#e6eaf0]"
                  />
                </div>
              </div>
              {setupErr && <div className="text-[12px] text-[#ef7a7a]">{setupErr}</div>}
              <div className="flex justify-end pt-1">
                <button
                  type="submit"
                  disabled={setupBusy}
                  className="px-4 py-2 rounded-[8px] text-[12.5px] font-semibold bg-[#7aa7f7] hover:brightness-105 text-[#07101c] disabled:opacity-50 inline-flex items-center gap-1.5 cursor-pointer"
                >
                  {setupBusy && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
                  <span>创建管理员并开启多账号</span>
                </button>
              </div>
            </form>
          ) : tab === 'members' && isAdmin ? (
            <div className="space-y-4">
              <div className="flex items-center justify-between gap-2 flex-wrap">
                <div className="text-[12px] text-[#98a2b3]">
                  共 {users.length} 个账号 · 为普通成员勾选可访问的项目与角色（即时生效）
                </div>
                <button
                  type="button"
                  onClick={() => setShowAddUser((v) => !v)}
                  className="px-3 py-1.5 rounded-[7px] text-[12px] font-medium bg-[#7aa7f7] hover:brightness-105 text-[#07101c] inline-flex items-center gap-1 cursor-pointer"
                >
                  <Plus className="w-3.5 h-3.5" />
                  <span>直接创建账号</span>
                </button>
              </div>

              {showAddUser && (
                <form
                  onSubmit={(e) => void handleCreateUser(e)}
                  className="rounded-[11px] bg-[#12161c] border border-[#7aa7f7]/35 p-4 space-y-3"
                >
                  <div className="text-[12.5px] font-semibold text-[#e6eaf0] flex items-center gap-1.5">
                    <UserPlus className="w-3.5 h-3.5 text-[#7aa7f7]" />
                    <span>新建成员账号</span>
                  </div>
                  <div className="grid sm:grid-cols-4 gap-2.5">
                    <input
                      required
                      value={newUsername}
                      onChange={(e) => setNewUsername(e.target.value)}
                      placeholder="用户名（英文字母/数字）"
                      className="px-2.5 py-1.5 rounded-[7px] bg-[#0c0f13] border border-[#232a34] text-[12.5px] text-[#e6eaf0] outline-none"
                    />
                    <input
                      value={newDisplay}
                      onChange={(e) => setNewDisplay(e.target.value)}
                      placeholder="显示昵称（可选）"
                      className="px-2.5 py-1.5 rounded-[7px] bg-[#0c0f13] border border-[#232a34] text-[12.5px] text-[#e6eaf0] outline-none"
                    />
                    <input
                      required
                      type="password"
                      value={newPwd}
                      onChange={(e) => setNewPwd(e.target.value)}
                      placeholder="初始密码（≥6位）"
                      className="px-2.5 py-1.5 rounded-[7px] bg-[#0c0f13] border border-[#232a34] text-[12.5px] text-[#e6eaf0] outline-none"
                    />
                    <select
                      value={newGlobalRole}
                      onChange={(e) => setNewGlobalRole(e.target.value as 'user' | 'admin')}
                      className="px-2.5 py-1.5 rounded-[7px] bg-[#0c0f13] border border-[#232a34] text-[12.5px] text-[#e6eaf0] outline-none"
                    >
                      <option value="user">普通成员（按项目授权）</option>
                      <option value="admin">全局管理员（全部项目）</option>
                    </select>
                  </div>

                  {newGlobalRole === 'user' && projects.length > 0 && (
                    <div className="space-y-1.5">
                      <div className="text-[11.5px] text-[#8b95a6]">初始可访问项目：</div>
                      <div className="grid sm:grid-cols-2 gap-2">
                        {projects.map((p) => (
                          <div
                            key={p.id}
                            className="flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-[7px] bg-[#0c0f13] border border-[#232a34]"
                          >
                            <span className="text-[12px] text-[#e6eaf0] truncate">{p.name}</span>
                            <select
                              value={newUserGrants[p.id] || ''}
                              onChange={(e) =>
                                setNewUserGrants((prev) => ({
                                  ...prev,
                                  [p.id]: e.target.value as '' | 'member' | 'viewer',
                                }))
                              }
                              className="px-2 py-0.5 rounded bg-[#171c23] border border-[#232a34] text-[11.5px] text-[#e6eaf0] outline-none"
                            >
                              <option value="">无权限</option>
                              <option value="member">协作者</option>
                              <option value="viewer">只读</option>
                            </select>
                          </div>
                        ))}
                      </div>
                    </div>
                  )}

                  {userFormErr && <div className="text-[12px] text-[#ef7a7a]">{userFormErr}</div>}
                  <div className="flex justify-end gap-2">
                    <button
                      type="button"
                      onClick={() => setShowAddUser(false)}
                      className="px-3 py-1 rounded-[7px] text-[12px] bg-[#171c23] border border-[#232a34] text-[#98a2b3] cursor-pointer"
                    >
                      取消
                    </button>
                    <button
                      type="submit"
                      disabled={userFormBusy}
                      className="px-3.5 py-1 rounded-[7px] text-[12px] font-semibold bg-[#7aa7f7] text-[#07101c] disabled:opacity-50 cursor-pointer"
                    >
                      {userFormBusy ? '创建中…' : '确认创建'}
                    </button>
                  </div>
                </form>
              )}

              {loading ? (
                <div className="py-10 flex justify-center text-[#8b95a6]">
                  <Loader2 className="w-5 h-5 animate-spin" />
                </div>
              ) : (
                <div className="space-y-2.5">
                  {users.map((u) => {
                    const isSelf = u.id === authStatus.user?.id;
                    return (
                      <div
                        key={u.id}
                        className="rounded-[10px] bg-[#12161c] border border-[#232a34] p-3.5 space-y-2.5"
                      >
                        <div className="flex items-center gap-2.5 flex-wrap">
                          <div className="min-w-0 flex-1 flex items-center gap-2 flex-wrap">
                            <span className="text-[13.5px] font-medium text-[#e6eaf0]">{u.displayName}</span>
                            <span className="text-[11.5px] font-mono text-[#8b95a6]">@{u.username}</span>
                            <span
                              className={`text-[10.5px] px-2 py-0.5 rounded-full border ${
                                u.role === 'admin'
                                  ? 'bg-[#7aa7f7]/12 border-[#7aa7f7]/35 text-[#7aa7f7]'
                                  : 'bg-[#171c23] border-[#232a34] text-[#98a2b3]'
                              }`}
                            >
                              {u.role === 'admin' ? '管理员' : '普通成员'}
                            </span>
                            {isSelf && (
                              <span className="text-[10.5px] px-1.5 py-0.5 rounded bg-[#58c08d]/15 text-[#58c08d]">
                                当前账号
                              </span>
                            )}
                            {u.disabled && (
                              <span className="text-[10.5px] px-1.5 py-0.5 rounded bg-[#ef7a7a]/15 text-[#ef7a7a]">
                                已禁用
                              </span>
                            )}
                          </div>
                          <div className="flex items-center gap-1 shrink-0">
                            <button
                              type="button"
                              onClick={() => {
                                setResetUserId((cur) => (cur === u.id ? null : u.id));
                                setResetPwd('');
                              }}
                              title="重置密码"
                              className="px-2 py-1 rounded-[6px] text-[11.5px] text-[#98a2b3] hover:text-[#e6eaf0] hover:bg-[#171c23] inline-flex items-center gap-1 cursor-pointer"
                            >
                              <KeyRound className="w-3 h-3" />
                              <span>改密</span>
                            </button>
                            {!isSelf && (
                              <>
                                <button
                                  type="button"
                                  onClick={() => void handleToggleDisabled(u)}
                                  title={u.disabled ? '恢复启用' : '禁用该账号'}
                                  className="px-2 py-1 rounded-[6px] text-[11.5px] text-[#98a2b3] hover:text-[#e6eaf0] hover:bg-[#171c23] inline-flex items-center gap-1 cursor-pointer"
                                >
                                  {u.disabled ? (
                                    <>
                                      <UserCheck className="w-3 h-3 text-[#58c08d]" />
                                      <span>启用</span>
                                    </>
                                  ) : (
                                    <>
                                      <UserX className="w-3 h-3 text-[#e2b04a]" />
                                      <span>禁用</span>
                                    </>
                                  )}
                                </button>
                                <button
                                  type="button"
                                  onClick={() => void handleDeleteUser(u)}
                                  title="删除账号"
                                  className="w-7 h-7 rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#ef7a7a] hover:bg-[#ef7a7a]/10 cursor-pointer"
                                >
                                  <Trash2 className="w-3.5 h-3.5" />
                                </button>
                              </>
                            )}
                          </div>
                        </div>

                        {resetUserId === u.id && (
                          <div className="flex items-center gap-2 pt-1">
                            <input
                              type="password"
                              value={resetPwd}
                              onChange={(e) => setResetPwd(e.target.value)}
                              placeholder="输入新密码（至少 6 位）"
                              className="flex-1 px-2.5 py-1 rounded-[7px] bg-[#0c0f13] border border-[#232a34] text-[12px] text-[#e6eaf0] outline-none"
                            />
                            <button
                              type="button"
                              onClick={() => void handleResetPassword(u)}
                              className="px-3 py-1 rounded-[7px] text-[12px] font-medium bg-[#7aa7f7] text-[#07101c] cursor-pointer"
                            >
                              确认重置
                            </button>
                          </div>
                        )}

                        {/* Per-project permission matrix */}
                        {u.role === 'admin' ? (
                          <div className="text-[11.5px] text-[#8b95a6]">拥有全部项目的管理与写入权限</div>
                        ) : projects.length > 0 ? (
                          <div className="grid sm:grid-cols-2 lg:grid-cols-3 gap-2 pt-1 border-t border-[#232a34]/70">
                            {projects.map((p) => {
                              const currentRole = (u.projects?.[p.id] || '') as '' | 'member' | 'viewer';
                              return (
                                <div
                                  key={p.id}
                                  className="flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-[7px] bg-[#0c0f13] border border-[#232a34]"
                                >
                                  <span className="text-[12px] text-[#cfd6e2] truncate" title={p.name}>
                                    {p.name}
                                  </span>
                                  <select
                                    value={currentRole}
                                    onChange={(e) =>
                                      void handleSetMemberRole(
                                        u.id,
                                        p.id,
                                        e.target.value as '' | 'member' | 'viewer',
                                      )
                                    }
                                    className={`px-2 py-0.5 rounded text-[11px] border outline-none cursor-pointer ${
                                      currentRole === 'member'
                                        ? 'bg-[#7aa7f7]/12 border-[#7aa7f7]/40 text-[#7aa7f7]'
                                        : currentRole === 'viewer'
                                          ? 'bg-[#58c08d]/12 border-[#58c08d]/40 text-[#58c08d]'
                                          : 'bg-[#171c23] border-[#232a34] text-[#8b95a6]'
                                    }`}
                                  >
                                    <option value="">无权限</option>
                                    <option value="member">协作者</option>
                                    <option value="viewer">只读</option>
                                  </select>
                                </div>
                              );
                            })}
                          </div>
                        ) : null}
                      </div>
                    );
                  })}
                </div>
              )}
            </div>
          ) : tab === 'invites' && isAdmin ? (
            <div className="space-y-5">
              <form
                onSubmit={(e) => void handleCreateInvite(e)}
                className="rounded-[11px] bg-[#12161c] border border-[#232a34] p-4 space-y-3.5"
              >
                <div className="text-[13px] font-semibold text-[#e6eaf0]">生成一次性邀请链接</div>
                <div className="grid sm:grid-cols-3 gap-2.5">
                  <div>
                    <label className="block text-[11.5px] text-[#8b95a6] mb-1">账号级别</label>
                    <select
                      value={invRole}
                      onChange={(e) => setInvRole(e.target.value as 'user' | 'admin')}
                      className="w-full px-2.5 py-1.5 rounded-[7px] bg-[#0c0f13] border border-[#232a34] text-[12.5px] text-[#e6eaf0] outline-none"
                    >
                      <option value="user">普通成员（按项目授权）</option>
                      <option value="admin">全局管理员</option>
                    </select>
                  </div>
                  <div>
                    <label className="block text-[11.5px] text-[#8b95a6] mb-1">有效期</label>
                    <select
                      value={invHours}
                      onChange={(e) => setInvHours(Number(e.target.value))}
                      className="w-full px-2.5 py-1.5 rounded-[7px] bg-[#0c0f13] border border-[#232a34] text-[12.5px] text-[#e6eaf0] outline-none"
                    >
                      <option value={24}>24 小时</option>
                      <option value={168}>7 天（推荐）</option>
                      <option value={720}>30 天</option>
                    </select>
                  </div>
                  <div>
                    <label className="block text-[11.5px] text-[#8b95a6] mb-1">备注（可选）</label>
                    <input
                      value={invNote}
                      onChange={(e) => setInvNote(e.target.value)}
                      placeholder="例如：发给美术体验预览"
                      className="w-full px-2.5 py-1.5 rounded-[7px] bg-[#0c0f13] border border-[#232a34] text-[12.5px] text-[#e6eaf0] outline-none"
                    />
                  </div>
                </div>

                {invRole === 'user' && projects.length > 0 && (
                  <div className="space-y-1.5">
                    <div className="text-[11.5px] text-[#8b95a6]">被邀请人加入后自动获得的项目权限：</div>
                    <div className="grid sm:grid-cols-2 gap-2">
                      {projects.map((p) => (
                        <div
                          key={p.id}
                          className="flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-[7px] bg-[#0c0f13] border border-[#232a34]"
                        >
                          <span className="text-[12px] text-[#e6eaf0] truncate">{p.name}</span>
                          <select
                            value={invGrants[p.id] || ''}
                            onChange={(e) =>
                              setInvGrants((prev) => ({
                                ...prev,
                                [p.id]: e.target.value as '' | 'member' | 'viewer',
                              }))
                            }
                            className="px-2 py-0.5 rounded bg-[#171c23] border border-[#232a34] text-[11.5px] text-[#e6eaf0] outline-none"
                          >
                            <option value="">不授予</option>
                            <option value="member">协作者（可对话/操作）</option>
                            <option value="viewer">只读（仅浏览/预览）</option>
                          </select>
                        </div>
                      ))}
                    </div>
                  </div>
                )}

                <div className="flex justify-end">
                  <button
                    type="submit"
                    disabled={invBusy}
                    className="px-3.5 py-1.5 rounded-[7px] text-[12px] font-semibold bg-[#7aa7f7] hover:brightness-105 text-[#07101c] disabled:opacity-50 inline-flex items-center gap-1.5 cursor-pointer"
                  >
                    {invBusy ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <Link2 className="w-3.5 h-3.5" />}
                    <span>生成一次性邀请链接</span>
                  </button>
                </div>

                {createdInviteUrl && (
                  <div className="rounded-[9px] bg-[#0c0f13] border border-[#58c08d]/45 p-3 space-y-2">
                    <div className="text-[11.5px] text-[#58c08d] font-medium">
                      邀请链接已生成（仅显示这一次，请立即复制发送给对方）：
                    </div>
                    <div className="flex items-center gap-2">
                      <input
                        readOnly
                        value={createdInviteUrl}
                        onFocus={(e) => e.currentTarget.select()}
                        className="flex-1 px-2.5 py-1.5 rounded-[7px] bg-[#12161c] border border-[#232a34] text-[11.5px] font-mono text-[#e6eaf0] outline-none"
                      />
                      <button
                        type="button"
                        onClick={() => void handleCopyInviteUrl()}
                        className="px-3 py-1.5 rounded-[7px] text-[12px] font-medium bg-[#58c08d]/20 border border-[#58c08d]/40 text-[#58c08d] inline-flex items-center gap-1 shrink-0 cursor-pointer"
                      >
                        {copiedUrl ? <Check className="w-3.5 h-3.5" /> : <Copy className="w-3.5 h-3.5" />}
                        <span>{copiedUrl ? '已复制' : '复制'}</span>
                      </button>
                    </div>
                  </div>
                )}
              </form>

              <div className="space-y-2">
                <div className="text-[12px] font-medium text-[#98a2b3]">邀请记录 ({invites.length})</div>
                {invites.length === 0 ? (
                  <div className="text-[12px] text-[#8b95a6] py-3">暂无邀请记录</div>
                ) : (
                  invites.map((inv) => {
                    const expired = !inv.usedAt && Date.parse(inv.expiresAt) < Date.now();
                    return (
                      <div
                        key={inv.id}
                        className="flex items-center gap-3 px-3 py-2.5 rounded-[9px] bg-[#12161c] border border-[#232a34]"
                      >
                        <div className="min-w-0 flex-1 space-y-1">
                          <div className="flex items-center gap-2 flex-wrap">
                            <span
                              className={`text-[10.5px] px-2 py-0.5 rounded-full border ${
                                inv.usedAt
                                  ? 'bg-[#58c08d]/12 border-[#58c08d]/35 text-[#58c08d]'
                                  : expired
                                    ? 'bg-[#ef7a7a]/10 border-[#ef7a7a]/30 text-[#ef7a7a]'
                                    : 'bg-[#7aa7f7]/12 border-[#7aa7f7]/35 text-[#7aa7f7]'
                              }`}
                            >
                              {inv.usedAt ? `已激活 (@${inv.usedBy})` : expired ? '已过期' : '待使用'}
                            </span>
                            {inv.note && <span className="text-[12px] text-[#e6eaf0]">{inv.note}</span>}
                            <span className="text-[11px] text-[#8b95a6]">
                              {inv.role === 'admin' ? '全局管理员' : `含 ${inv.projects?.length || 0} 个项目`}
                            </span>
                          </div>
                          {inv.projects && inv.projects.length > 0 && (
                            <div className="flex flex-wrap gap-1">
                              {inv.projects.map((g) => (
                                <span
                                  key={g.projectId}
                                  className="text-[10.5px] px-1.5 py-0.5 rounded bg-[#0c0f13] border border-[#232a34] text-[#98a2b3]"
                                >
                                  {g.projectName || g.projectId} · {g.role === 'member' ? '协作者' : '只读'}
                                </span>
                              ))}
                            </div>
                          )}
                        </div>
                        <button
                          type="button"
                          onClick={async () => {
                            await api.adminDeleteInvite(inv.id);
                            await loadAdminData();
                            onToast('已撤销邀请');
                          }}
                          title="撤销/删除该邀请"
                          className="w-7 h-7 rounded-[6px] flex items-center justify-center text-[#8b95a6] hover:text-[#ef7a7a] hover:bg-[#ef7a7a]/10 cursor-pointer shrink-0"
                        >
                          <Trash2 className="w-3.5 h-3.5" />
                        </button>
                      </div>
                    );
                  })
                )}
              </div>
            </div>
          ) : (
            /* My Account tab */
            <div className="max-w-[520px] space-y-5">
              <div className="rounded-[10px] bg-[#12161c] border border-[#232a34] p-4 flex items-center justify-between gap-3">
                <div className="min-w-0">
                  <div className="text-[14px] font-semibold text-[#e6eaf0]">
                    {authStatus.user?.displayName || authStatus.user?.username || '当前账号'}
                  </div>
                  <div className="text-[12px] text-[#8b95a6] mt-0.5">
                    @{authStatus.user?.username} · {isAdmin ? '全局管理员' : '项目协作账号'}
                  </div>
                </div>
                <button
                  type="button"
                  onClick={() => void handleLogout()}
                  className="px-3 py-1.5 rounded-[7px] text-[12px] border border-[#ef7a7a]/40 bg-[#ef7a7a]/10 hover:bg-[#ef7a7a]/20 text-[#ef7a7a] inline-flex items-center gap-1.5 cursor-pointer"
                >
                  <LogOut className="w-3.5 h-3.5" />
                  <span>退出登录</span>
                </button>
              </div>

              {!isAdmin && (
                <div className="space-y-2">
                  <div className="text-[12px] font-medium text-[#98a2b3]">可访问的项目 ({projects.length})</div>
                  <div className="space-y-1.5">
                    {projects.map((p) => (
                      <div
                        key={p.id}
                        className="flex items-center justify-between px-3 py-2 rounded-[8px] bg-[#12161c] border border-[#232a34]"
                      >
                        <span className="text-[12.5px] text-[#e6eaf0] truncate">{p.name}</span>
                        <span className="text-[11px] px-2 py-0.5 rounded-full border border-[#232a34] text-[#98a2b3]">
                          {p.myRole === 'member' ? '协作者' : '只读 Viewer'}
                        </span>
                      </div>
                    ))}
                  </div>
                </div>
              )}

              {authStatus.user?.authKind === 'session' && (
                <form
                  onSubmit={(e) => void handleChangeOwnPassword(e)}
                  className="rounded-[10px] bg-[#12161c] border border-[#232a34] p-4 space-y-3"
                >
                  <div className="text-[13px] font-medium text-[#e6eaf0]">修改登录密码</div>
                  <div>
                    <label className="block text-[11.5px] text-[#8b95a6] mb-1">当前密码</label>
                    <input
                      required
                      type="password"
                      value={curPwd}
                      onChange={(e) => setCurPwd(e.target.value)}
                      className="w-full px-3 py-1.5 rounded-[7px] bg-[#0c0f13] border border-[#232a34] text-[12.5px] text-[#e6eaf0] outline-none"
                    />
                  </div>
                  <div className="grid sm:grid-cols-2 gap-2.5">
                    <div>
                      <label className="block text-[11.5px] text-[#8b95a6] mb-1">新密码（至少 6 位）</label>
                      <input
                        required
                        type="password"
                        value={nextPwd}
                        onChange={(e) => setNextPwd(e.target.value)}
                        className="w-full px-3 py-1.5 rounded-[7px] bg-[#0c0f13] border border-[#232a34] text-[12.5px] text-[#e6eaf0] outline-none"
                      />
                    </div>
                    <div>
                      <label className="block text-[11.5px] text-[#8b95a6] mb-1">确认新密码</label>
                      <input
                        required
                        type="password"
                        value={nextPwd2}
                        onChange={(e) => setNextPwd2(e.target.value)}
                        className="w-full px-3 py-1.5 rounded-[7px] bg-[#0c0f13] border border-[#232a34] text-[12.5px] text-[#e6eaf0] outline-none"
                      />
                    </div>
                  </div>
                  {pwdMsg && <div className="text-[12px] text-[#58c08d]">{pwdMsg}</div>}
                  {pwdErr && <div className="text-[12px] text-[#ef7a7a]">{pwdErr}</div>}
                  <div className="flex justify-end">
                    <button
                      type="submit"
                      disabled={pwdBusy}
                      className="px-3.5 py-1.5 rounded-[7px] text-[12px] font-semibold bg-[#7aa7f7] text-[#07101c] disabled:opacity-50 cursor-pointer"
                    >
                      {pwdBusy ? '保存中…' : '更新密码'}
                    </button>
                  </div>
                </form>
              )}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
