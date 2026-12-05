# AGU 公网协作部署指南 — 方案二：国内/海外公网 VPS + frp + Caddy（低延迟直连）

适合国内团队协作（需要稳定低延迟、不依赖 Cloudflare 线路）的场景。只需一台廉价公网 VPS + 1 个域名，**单端口转发 `17890`** 即可完整支持主工作台、SSE 实时流和所有 HTML/图片预览。

## 前置准备

1. 一台带公网 IP 的 VPS，防火墙放行 `80/tcp`、`443/tcp`（Caddy HTTPS）与 `7000/tcp`（frp 隧道）。注意：**不要**对外放行 `17890`，只允许 VPS 本机 Caddy 反代访问。
2. 域名 A 记录 `agu.example.com` 指向该 VPS 公网 IP。
3. 在本机 AGU 左下角 **「开启多人权限」** 创建首个管理员账号。

## 部署步骤

### 1. 公网 VPS 侧（安装 frps + Caddy）

1. 将 `frps.toml.example` 复制为 `/etc/frp/frps.toml`，修改 `auth.token` 为高强度随机密码并启动 `frps`。
2. 将 `Caddyfile.example` 写入 `/etc/caddy/Caddyfile`，修改域名为你的 `agu.example.com` 并 `systemctl reload caddy`。
   - Caddy 会自动申请并续期 HTTPS 证书。
   - `flush_interval -1` 确保 AGU 的 SSE 实时流（打字机效果与工具进度）毫秒级触达。
   - AGU 自身已内置 Gzip 压缩（会自动跳过 SSE 流与二进制图片），无需额外折腾压缩配置。

### 2. 本机 AGU 侧（运行 AGU + frpc）

1. 将 `frpc.toml.example` 复制为本机 `frpc.toml`，填入 `serverAddr`（VPS IP）和一致的 `auth.token`。
2. 启动 AGU 与 `frpc`：

```powershell
.\bin\agu.exe serve --data-dir .local
.\frpc.exe -c .\frpc.toml
```

现在团队成员访问 `https://agu.example.com` 即可使用账号密码或一次性邀请链接登录协作！
