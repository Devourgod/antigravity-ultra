---
name: ui-check
description: 用浏览器检查工作台在桌面与手机宽度下的入口、布局和横向溢出
---
# UI 检查步骤

1. 用 `mcp__playwright__browser_navigate` 打开目标地址。局域网地址需要带访问令牌：地址形如 `http://<局域网IP>:17890/?token=<.local/token 里的值>`。
2. 用 `mcp__playwright__browser_resize` 把视口设为 360×780，再用 `mcp__playwright__browser_snapshot` 读取页面结构。
3. 检查三件事：
   - 手机顶栏的四个入口是否都在（项目列表、会话列表、资料库、更多）；
   - 侧栏抽屉能否打开、遮罩是否出现；
   - `document.documentElement.scrollWidth` 是否大于 `window.innerWidth`（横向溢出）。
4. 再用 1280×720 验一遍桌面布局，确认没有回归。
5. 报告：打开地址、两种宽度的结论、发现的溢出或缺失元素。只读检查，不修改文件。
