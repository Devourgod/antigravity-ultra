# AGU 公网协作部署指南 — 方案一：Cloudflare Tunnel（零公网 IP / 零 VPS）

适合本机在家里/公司内网运行 AGU，希望零成本获得 **HTTPS 加密 + 单域名公网访问**，并且不想折腾公网服务器与 SSL 证书的场景。

## 前置准备

1. 一个托管在 Cloudflare DNS 的域名（如 `example.com`）。
2. 在运行 AGU 的 Windows/macOS/Linux 机器上安装 `cloudflared`：
   - Windows：`winget install Cloudflare.cloudflared`
3. 先在本地打开 AGU，点击左下角 **「开启多人权限」** 创建首个管理员账号，并按需创建同事账号或一次性邀请链接。

## 快速上手（约 5 分钟）

### 1. 登录并创建隧道

```powershell
cloudflared tunnel login
cloudflared tunnel create agu-workbench
```

记住输出中的 `<TUNNEL_UUID>` 和凭证 JSON 文件路径（通常在 `C:\Users\<你>\.cloudflared\<UUID>.json`）。

### 2. 绑定子域名 DNS

```powershell
cloudflared tunnel route dns agu-workbench agu.example.com
```

### 3. 复制并修改配置文件

将本目录的 `config.yml.example` 复制为 `C:\Users\<你>\.cloudflared\config.yml`，填入你的 `<TUNNEL_UUID>`、凭证路径和域名 `agu.example.com`。

### 4. 启动 AGU 与隧道

```powershell
# AGU 只需监听本机 127.0.0.1:17890（若同时需要局域网直连可加 --lan）
.\bin\agu.exe serve --data-dir .local

# 另开终端启动隧道（也可用 cloudflared service install 注册为系统服务）
cloudflared tunnel run agu-workbench
```

现在同事只需在浏览器访问 `https://agu.example.com` 即可登录协作：
- 主界面、实时 SSE 流、图片缩略图、以及所有 HTML 网页预览（`/p/`、`/w/`、`/b/`）全部走**单域名单端口**开箱即用。
- 所有 JSON 与大体积单文件 HTML 均已自动开启 Gzip 压缩，公网体验流畅。

## 进阶安全建议（可选）

- **第二道门禁（Cloudflare Access）**：在 Cloudflare Zero Trust 后台给 `agu.example.com` 增加邮箱一次性验证码（OTP）白名单，即便未登录 AGU 前也能在边缘节点拦住陌生扫描流量。
- **独立预览子域名（隔离 localStorage）**：如果你在同一台机器预览多个互不信任的 HTML 原型，可以额外把 `preview.example.com` 指向 `http://127.0.0.1:17891`，并在 AGU 的 **设置 → 公网预览独立域名** 中填入 `https://preview.example.com`。
