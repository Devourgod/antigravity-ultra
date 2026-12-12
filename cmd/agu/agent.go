package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"sort"
	"strings"
	"syscall"

	"agu/internal/nodes"
)

// rootMapFlag implements flag.Value for repeatable `--root key=path` arguments.
type rootMapFlag map[string]string

func (m *rootMapFlag) String() string {
	if m == nil || len(*m) == 0 {
		return ""
	}
	keys := make([]string, 0, len(*m))
	for k := range *m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+(*m)[k])
	}
	return strings.Join(parts, ",")
}

func (m *rootMapFlag) Set(value string) error {
	idx := strings.IndexByte(value, '=')
	if idx <= 0 {
		return fmt.Errorf("--root 格式无效 %q，应为 项目ID或名称=本地路径（例如 --root prj_xxx=D:\\AI\\YMXC）", value)
	}
	key := strings.TrimSpace(value[:idx])
	path := strings.TrimSpace(value[idx+1:])
	if key == "" || path == "" {
		return fmt.Errorf("--root 格式无效 %q，项目标识与路径均不能为空", value)
	}
	if *m == nil {
		*m = make(map[string]string)
	}
	(*m)[key] = path
	return nil
}

func runAgent(args []string) error {
	fs := flag.NewFlagSet("agent", flag.ContinueOnError)
	server := fs.String("server", "", "中心节点地址（也可用环境变量 AGU_SERVER，例如 http://192.168.1.10:17890）")
	token := fs.String("token", "", "远程节点令牌（也可用环境变量 AGU_NODE_TOKEN）")
	name := fs.String("name", "", "本机显示名称（默认取主机名）")
	defaultEngine := fs.String("default-engine", "", "默认 CLI 引擎（agy | claude | codex | gemini-cli）")
	workspace := fs.String("workspace", "", "可选：默认工作区总目录（未单独映射的项目将自动在此下创建子目录，也可用环境变量 AGU_WORKSPACE）")
	noAutoUpdate := fs.Bool("no-auto-update", false, "禁用自动热更新（默认开启：检测到主控有新版二进制时在空闲期自动下载替换并重启）")
	agyBin := fs.String("agy-bin", "", "可选：指定本地 agy 可执行文件路径")
	claudeBin := fs.String("claude-bin", "", "可选：指定本地 claude 可执行文件路径")
	codexBin := fs.String("codex-bin", "", "可选：指定本地 codex 可执行文件路径")
	geminiBin := fs.String("gemini-bin", "", "可选：指定本地 gemini 可执行文件路径")
	claudeConfigDir := fs.String("claude-config-dir", "", "可选：指定 Claude Code 的 CLAUDE_CONFIG_DIR 目录")
	var roots rootMapFlag
	fs.Var(&roots, "root", "可重复传入：项目目录映射 key=本地路径（例如 --root prj_xxx=D:\\AI\\YMXC）")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	serverURL := strings.TrimSpace(firstNonEmpty(*server, os.Getenv("AGU_SERVER")))
	nodeToken := strings.TrimSpace(firstNonEmpty(*token, os.Getenv("AGU_NODE_TOKEN")))
	if serverURL == "" {
		return errors.New("请通过 --server 或环境变量 AGU_SERVER 指定 AGU 中心节点地址，例如：\n  agu agent --server http://192.168.1.10:17890 --token <节点令牌>")
	}
	if nodeToken == "" {
		return errors.New("请通过 --token 或环境变量 AGU_NODE_TOKEN 指定远程节点令牌（可在 AGU 工作台「设置 -> 节点管理」中添加节点获取）")
	}

	hostname, _ := os.Hostname()
	nodeName := strings.TrimSpace(firstNonEmpty(*name, hostname))
	wsRoot := strings.TrimSpace(firstNonEmpty(*workspace, os.Getenv("AGU_WORKSPACE")))

	fmt.Printf("%s — 远程执行节点 (Agent)\n", version)
	fmt.Printf("中心节点: %s\n", serverURL)
	fmt.Printf("节点名称: %s (%s/%s)\n", nodeName, runtime.GOOS, runtime.GOARCH)
	if strings.TrimSpace(*defaultEngine) != "" {
		fmt.Printf("默认引擎: %s\n", strings.TrimSpace(*defaultEngine))
	}
	if wsRoot != "" {
		fmt.Printf("默认工作区总目录: %s\n", wsRoot)
	}
	if len(roots) > 0 {
		fmt.Printf("本地项目映射: %s\n", roots.String())
	}
	fmt.Println("正在建立反向 WebSocket 长连接（按 Ctrl+C 退出）...")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	err := nodes.RunAgent(ctx, nodes.AgentConfig{
		ServerURL:       serverURL,
		Token:           nodeToken,
		Name:            nodeName,
		DefaultEngine:   strings.TrimSpace(*defaultEngine),
		WorkspaceRoot:     wsRoot,
		DisableAutoUpdate: *noAutoUpdate,
		AgyBin:            strings.TrimSpace(*agyBin),
		ClaudeBin:       strings.TrimSpace(*claudeBin),
		CodexBin:        strings.TrimSpace(*codexBin),
		GeminiBin:       strings.TrimSpace(*geminiBin),
		ClaudeConfigDir: strings.TrimSpace(*claudeConfigDir),
		Version:         version,
		ProjectRoots:    map[string]string(roots),
	})
	if err != nil {
		return err
	}
	fmt.Println("AGU 远程执行节点已停止。")
	return nil
}
