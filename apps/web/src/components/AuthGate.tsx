import { useEffect, useState } from 'react';
import { KeyRound, Loader2, ShieldCheck, Ticket, UserPlus } from 'lucide-react';
import type { AuthStatus, Invite } from '../types';
import { api, setAuthToken } from '../api';

interface AuthGateProps {
  authStatus: AuthStatus;
  inviteToken?: string;
  onClearInvite?: () => void;
  onAuthenticated: () => Promise<void>;
}

export function AuthGate({
  authStatus,
  inviteToken,
  onClearInvite,
  onAuthenticated,
}: AuthGateProps) {
  const [invite, setInvite] = useState<Invite | null>(null);
  const [inviteLoading, setInviteLoading] = useState(Boolean(inviteToken));
  const [inviteErr, setInviteErr] = useState('');

  const [username, setUsername] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [password, setPassword] = useState('');
  const [confirmPwd, setConfirmPwd] = useState('');
  const [lanToken, setLanToken] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [err, setErr] = useState('');

  useEffect(() => {
    if (!inviteToken) {
      setInvite(null);
      setInviteLoading(false);
      setInviteErr('');
      return;
    }
    let alive = true;
    setInviteLoading(true);
    setInviteErr('');
    api
      .getInvite(inviteToken)
      .then((inv) => {
        if (!alive) return;
        setInvite(inv);
      })
      .catch((ex) => {
        if (!alive) return;
        setInviteErr(ex instanceof Error ? ex.message : '邀请链接无效或已过期');
      })
      .finally(() => {
        if (alive) setInviteLoading(false);
      });
    return () => {
      alive = false;
    };
  }, [inviteToken]);

  const handleLogin = async (e: React.FormEvent) => {
    e.preventDefault();
    setErr('');
    setSubmitting(true);
    try {
      await api.authLogin({ username: username.trim(), password });
      await onAuthenticated();
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : '登录失败');
    } finally {
      setSubmitting(false);
    }
  };

  const handleAcceptInvite = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!inviteToken) return;
    if (password.length < 6) {
      setErr('密码至少需要 6 位');
      return;
    }
    if (password !== confirmPwd) {
      setErr('两次输入的密码不一致');
      return;
    }
    setErr('');
    setSubmitting(true);
    try {
      await api.acceptInvite({
        token: inviteToken,
        username: username.trim(),
        displayName: displayName.trim() || undefined,
        password,
      });
      onClearInvite?.();
      await onAuthenticated();
    } catch (ex) {
      setErr(ex instanceof Error ? ex.message : '激活邀请失败');
    } finally {
      setSubmitting(false);
    }
  };

  const handleLanToken = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!lanToken.trim()) return;
    setErr('');
    setSubmitting(true);
    try {
      setAuthToken(lanToken.trim());
      const me = await api.authMe();
      if (!me.authenticated) {
        setAuthToken('');
        setErr('访问令牌不正确，请核对终端输出');
        return;
      }
      await onAuthenticated();
    } catch (ex) {
      setAuthToken('');
      setErr(ex instanceof Error ? ex.message : '验证令牌失败');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="min-h-full w-full bg-[#0c0f13] text-[#e6eaf0] flex items-center justify-center p-4">
      <div className="w-full max-w-[420px] rounded-[16px] bg-[#12161c] border border-[#232a34] shadow-2xl shadow-black/70 overflow-hidden">
        {/* Brand header */}
        <div className="px-6 pt-6 pb-4 border-b border-[#232a34] flex items-center gap-3">
          <span
            className="w-9 h-9 rounded-[10px] flex items-center justify-center font-bold text-[15px] text-[#07101c] shrink-0"
            style={{ background: 'linear-gradient(135deg, #7aa7f7, #58c08d)' }}
          >
            A
          </span>
          <div className="min-w-0">
            <div className="text-[15px] font-semibold tracking-[0.2px] text-[#e6eaf0] leading-tight">
              AGU · Antigravity Ultra
            </div>
            <div className="text-[12px] text-[#8b95a6] mt-0.5">
              {inviteToken
                ? '受邀加入项目协作'
                : authStatus.authEnabled
                  ? '请登录你的工作台账号'
                  : '请输入访问令牌进入工作台'}
            </div>
          </div>
        </div>

        <div className="p-6">
          {inviteToken ? (
            inviteLoading ? (
              <div className="py-10 flex flex-col items-center gap-2 text-[12.5px] text-[#8b95a6]">
                <Loader2 className="w-5 h-5 animate-spin text-[#7aa7f7]" />
                <span>正在校验邀请链接…</span>
              </div>
            ) : inviteErr || !invite ? (
              <div className="space-y-4">
                <div className="rounded-[10px] border border-[#ef7a7a]/35 bg-[#ef7a7a]/10 px-3.5 py-3 text-[13px] text-[#ef7a7a]">
                  {inviteErr || '邀请链接无效、已过期或已被使用'}
                </div>
                {onClearInvite && (
                  <button
                    type="button"
                    onClick={onClearInvite}
                    className="w-full py-2 rounded-[8px] text-[13px] font-medium bg-[#171c23] border border-[#232a34] hover:border-[#8b95a6] text-[#e6eaf0] cursor-pointer"
                  >
                    返回账号登录
                  </button>
                )}
              </div>
            ) : (
              <form onSubmit={(e) => void handleAcceptInvite(e)} className="space-y-4">
                <div className="rounded-[10px] bg-[#0c0f13] border border-[#232a34] p-3 space-y-2">
                  <div className="flex items-center gap-1.5 text-[12px] text-[#7aa7f7] font-medium">
                    <Ticket className="w-3.5 h-3.5 shrink-0" />
                    <span>
                      来自 {invite.createdBy || '管理员'} 的一次性邀请
                      {invite.role === 'admin' ? '（全局管理员）' : ''}
                    </span>
                  </div>
                  {invite.note && <div className="text-[12px] text-[#98a2b3]">{invite.note}</div>}
                  {invite.projects && invite.projects.length > 0 && (
                    <div className="flex flex-wrap gap-1.5 pt-0.5">
                      {invite.projects.map((g) => (
                        <span
                          key={g.projectId}
                          className={`text-[11px] px-2 py-0.5 rounded-full border ${
                            g.role === 'member'
                              ? 'bg-[#7aa7f7]/10 border-[#7aa7f7]/35 text-[#7aa7f7]'
                              : 'bg-[#171c23] border-[#232a34] text-[#98a2b3]'
                          }`}
                        >
                          {g.projectName || g.projectId} · {g.role === 'member' ? '协作者' : '只读'}
                        </span>
                      ))}
                    </div>
                  )}
                </div>

                <div className="space-y-3">
                  <div>
                    <label className="block text-[12px] text-[#98a2b3] mb-1">用户名</label>
                    <input
                      required
                      autoFocus
                      autoComplete="username"
                      value={username}
                      onChange={(e) => setUsername(e.target.value)}
                      placeholder="3~32 位字母/数字/下划线，如 zhangsan"
                      className="w-full px-3 py-2 rounded-[8px] bg-[#0c0f13] border border-[#232a34] focus:border-[#7aa7f7]/60 outline-none text-[13.5px] text-[#e6eaf0]"
                    />
                  </div>
                  <div>
                    <label className="block text-[12px] text-[#98a2b3] mb-1">显示昵称（可选）</label>
                    <input
                      value={displayName}
                      onChange={(e) => setDisplayName(e.target.value)}
                      placeholder="在对话中展示的名字，如 张三"
                      className="w-full px-3 py-2 rounded-[8px] bg-[#0c0f13] border border-[#232a34] focus:border-[#7aa7f7]/60 outline-none text-[13.5px] text-[#e6eaf0]"
                    />
                  </div>
                  <div>
                    <label className="block text-[12px] text-[#98a2b3] mb-1">设置密码（至少 6 位）</label>
                    <input
                      required
                      type="password"
                      autoComplete="new-password"
                      value={password}
                      onChange={(e) => setPassword(e.target.value)}
                      placeholder="至少 6 位"
                      className="w-full px-3 py-2 rounded-[8px] bg-[#0c0f13] border border-[#232a34] focus:border-[#7aa7f7]/60 outline-none text-[13.5px] text-[#e6eaf0]"
                    />
                  </div>
                  <div>
                    <label className="block text-[12px] text-[#98a2b3] mb-1">确认密码</label>
                    <input
                      required
                      type="password"
                      autoComplete="new-password"
                      value={confirmPwd}
                      onChange={(e) => setConfirmPwd(e.target.value)}
                      placeholder="再次输入密码"
                      className="w-full px-3 py-2 rounded-[8px] bg-[#0c0f13] border border-[#232a34] focus:border-[#7aa7f7]/60 outline-none text-[13.5px] text-[#e6eaf0]"
                    />
                  </div>
                </div>

                {err && <div className="text-[12px] text-[#ef7a7a]">{err}</div>}

                <button
                  type="submit"
                  disabled={submitting}
                  className="w-full py-2.5 rounded-[8px] text-[13px] font-semibold bg-[#7aa7f7] hover:brightness-105 text-[#07101c] disabled:opacity-50 inline-flex items-center justify-center gap-1.5 cursor-pointer"
                >
                  {submitting ? <Loader2 className="w-4 h-4 animate-spin" /> : <UserPlus className="w-4 h-4" />}
                  <span>创建账号并进入工作台</span>
                </button>
              </form>
            )
          ) : authStatus.authEnabled ? (
            <form onSubmit={(e) => void handleLogin(e)} className="space-y-4">
              <div className="space-y-3">
                <div>
                  <label className="block text-[12px] text-[#98a2b3] mb-1">用户名</label>
                  <input
                    required
                    autoFocus
                    autoComplete="username"
                    value={username}
                    onChange={(e) => setUsername(e.target.value)}
                    placeholder="输入用户名"
                    className="w-full px-3 py-2 rounded-[8px] bg-[#0c0f13] border border-[#232a34] focus:border-[#7aa7f7]/60 outline-none text-[13.5px] text-[#e6eaf0]"
                  />
                </div>
                <div>
                  <label className="block text-[12px] text-[#98a2b3] mb-1">密码</label>
                  <input
                    required
                    type="password"
                    autoComplete="current-password"
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    placeholder="输入密码"
                    className="w-full px-3 py-2 rounded-[8px] bg-[#0c0f13] border border-[#232a34] focus:border-[#7aa7f7]/60 outline-none text-[13.5px] text-[#e6eaf0]"
                  />
                </div>
              </div>
              {err && <div className="text-[12px] text-[#ef7a7a]">{err}</div>}
              <button
                type="submit"
                disabled={submitting}
                className="w-full py-2.5 rounded-[8px] text-[13px] font-semibold bg-[#7aa7f7] hover:brightness-105 text-[#07101c] disabled:opacity-50 inline-flex items-center justify-center gap-1.5 cursor-pointer"
              >
                {submitting ? <Loader2 className="w-4 h-4 animate-spin" /> : <ShieldCheck className="w-4 h-4" />}
                <span>登录</span>
              </button>
              <p className="text-[11.5px] text-[#8b95a6] text-center leading-relaxed">
                没有账号？请联系管理员为你创建账号或发送一次性邀请链接。
              </p>
            </form>
          ) : (
            <form onSubmit={(e) => void handleLanToken(e)} className="space-y-4">
              <div>
                <label className="block text-[12px] text-[#98a2b3] mb-1.5">局域网访问令牌</label>
                <input
                  required
                  autoFocus
                  value={lanToken}
                  onChange={(e) => setLanToken(e.target.value)}
                  placeholder="粘贴启动日志中的 token"
                  className="w-full px-3 py-2 rounded-[8px] bg-[#0c0f13] border border-[#232a34] focus:border-[#7aa7f7]/60 outline-none text-[13px] font-mono text-[#e6eaf0]"
                />
              </div>
              {err && <div className="text-[12px] text-[#ef7a7a]">{err}</div>}
              <button
                type="submit"
                disabled={submitting}
                className="w-full py-2.5 rounded-[8px] text-[13px] font-semibold bg-[#7aa7f7] hover:brightness-105 text-[#07101c] disabled:opacity-50 inline-flex items-center justify-center gap-1.5 cursor-pointer"
              >
                {submitting ? <Loader2 className="w-4 h-4 animate-spin" /> : <KeyRound className="w-4 h-4" />}
                <span>验证令牌并进入</span>
              </button>
              <p className="text-[11.5px] text-[#8b95a6] text-center leading-relaxed">
                进入后可在左下角「账号与权限」中初始化管理员账号，开启多人登录与项目级权限隔离。
              </p>
            </form>
          )}
        </div>
      </div>
    </div>
  );
}
