package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"agu/internal/agent"
	"agu/internal/api"
	"agu/internal/bus"
	"agu/internal/config"
	"agu/internal/providers"
	"agu/internal/storage"
)

const version = "agu 2.0.0 (Antigravity Ultra)"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 || args[0] == "serve" {
		return serve(args)
	}
	switch args[0] {
	case "version":
		fmt.Println(version)
		return nil
	case "agent":
		return runAgent(args[1:])
	case "mcp-serve":
		return runMCP(args[1:])
	case "help", "-h", "--help":
		usage()
		return nil
	}
	return client(args)
}

func usage() {
	fmt.Print(`AGU (Antigravity Ultra) — 多会话 AI 协作工作台

用法:
  agu serve [--listen 127.0.0.1:17890] [--data-dir .local] [--mock] [--lan]
  agu agent --server http://host:17890 --token <节点令牌> [--name 机器名] [--root 项目ID=本地路径]
  agu status
  agu projects
  agu create --name 名称 --root 目录 [--goal 目标]
  agu chat --project ID --message "..."             # 发给协调器
  agu task --project ID --message "..." [--mode work|readonly|verify] [--isolated]
  agu threads --project ID [--all]
  agu show --thread ID
  agu verify --thread ID [--criteria "..."]
  agu merge|discard|cancel|retry|resolve|reopen --thread ID
`)
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	listen := fs.String("listen", "", "监听地址")
	dataDir := fs.String("data-dir", ".local", "数据目录")
	webDir := fs.String("web-dir", "", "前端构建目录")
	useMock := fs.Bool("mock", false, "使用本地模拟提供器与模拟 ACP 执行器")
	lan := fs.Bool("lan", false, "监听局域网，供手机访问（自动启用访问令牌）")
	if err := fs.Parse(args[min(len(args), 1):]); err != nil {
		return err
	}
	addr := firstNonEmpty(*listen, "127.0.0.1:17890")
	if *lan {
		_, lport, err := net.SplitHostPort(addr)
		if err != nil {
			return err
		}
		addr = "0.0.0.0:" + lport
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	isLoopback := host == "localhost" || (ip != nil && ip.IsLoopback())
	if err := os.MkdirAll(*dataDir, 0o700); err != nil {
		return err
	}

	cfg, err := config.Load(filepath.Join(*dataDir, "settings.json"))
	if err != nil {
		return err
	}
	cfg.Server.Listen = addr
	if !isLoopback {
		token, err := loadOrCreateToken(filepath.Join(*dataDir, "token"))
		if err != nil {
			return err
		}
		cfg.Server.Token = token
	}
	internalBuf := make([]byte, 24)
	if _, err := rand.Read(internalBuf); err != nil {
		return err
	}
	cfg.Server.InternalToken = hex.EncodeToString(internalBuf)
	if *webDir != "" {
		cfg.Server.WebDir = *webDir
	}
	cfg.Resolve(mustGetwd())

	store, err := storage.Open(filepath.Join(*dataDir, "agu.db"))
	if err != nil {
		return err
	}
	defer store.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if _, err := store.EnsureStudioProject(ctx, mustGetwd()); err != nil {
		log.Printf("ensure studio project: %v", err)
	}

	var prov providers.Provider
	apiKey := cfg.APIKey()
	switch {
	case *useMock || cfg.Provider == "mock":
		prov = providers.NewMock()
		cfg.Provider = "mock"
	case cfg.Provider == "agy":
		if _, err := providers.ResolveAgyBinary(""); err == nil {
			prov = providers.NewAgy("", cfg.Gemini.CoordinatorModel)
			cfg.Provider = "agy"
		} else if _, err := providers.ResolveClaudeBinary(""); err == nil {
			fmt.Fprintln(os.Stderr, "未检测到 agy，自动降级为 Claude Code CLI。")
			prov = providers.NewClaudeCLI("", cfg.Gemini.CoordinatorModel)
			cfg.Provider = "claude"
			cfg.CLI.Engine = "claude"
		} else if _, _, _, err := providers.ResolveCLIBinary("gemini"); err == nil {
			fmt.Fprintln(os.Stderr, "未检测到 agy，自动降级为 Gemini CLI（OAuth 订阅模式）。")
			prov = providers.NewGeminiCLI("gemini", cfg.CLI.AuthMode, apiKey, cfg.CLI.Model)
			cfg.Provider = "gemini-cli"
			cfg.CLI.Engine = "gemini-cli"
		} else {
			fmt.Fprintln(os.Stderr, "未检测到 agy、claude 或 gemini CLI，临时降级为 Mock 演示模式。")
			prov = providers.NewMock()
			cfg.Provider = "mock"
		}
	case cfg.Provider == "claude":
		bin := ""
		if cfg.CLI.Engine == "claude" {
			bin = cfg.CLI.Binary
		}
		if _, err := providers.ResolveClaudeBinary(bin); err == nil {
			prov = providers.NewClaudeCLI(bin, cfg.Gemini.CoordinatorModel)
			cfg.Provider = "claude"
		} else if _, err := providers.ResolveAgyBinary(""); err == nil {
			fmt.Fprintln(os.Stderr, "未检测到 claude，自动降级为 Antigravity CLI (agy)。")
			prov = providers.NewAgy("", cfg.Gemini.CoordinatorModel)
			cfg.Provider = "agy"
		} else {
			fmt.Fprintln(os.Stderr, "未检测到 claude 或 agy CLI，临时降级为 Mock 演示模式。")
			prov = providers.NewMock()
			cfg.Provider = "mock"
		}
	case cfg.Provider == "gemini":
		if apiKey == "" {
			fmt.Fprintln(os.Stderr, "未配置 GEMINI_API_KEY，自动切到本地 CLI 订阅模式。")
			if _, err := providers.ResolveAgyBinary(""); err == nil {
				prov = providers.NewAgy("", cfg.Gemini.CoordinatorModel)
				cfg.Provider = "agy"
			} else {
				prov = providers.NewGeminiCLI("gemini", cfg.CLI.AuthMode, "", cfg.CLI.Model)
				cfg.Provider = "gemini-cli"
			}
		} else {
			p, err := providers.NewGemini(ctx, apiKey)
			if err != nil {
				return err
			}
			prov = p
		}
	default:
		if _, _, _, err := providers.ResolveCLIBinary(cfg.CLI.Binary); err != nil {
			fmt.Fprintln(os.Stderr, "未检测到本地 Gemini CLI，临时降级为 Mock 演示模式。")
			prov = providers.NewMock()
			cfg.Provider = "mock"
		} else {
			prov = providers.NewGeminiCLI(cfg.CLI.Binary, cfg.CLI.AuthMode, apiKey, cfg.CLI.Model)
			cfg.Provider = "gemini-cli"
			if cfg.CLI.AuthMode == "oauth" && !agent.DetectGeminiOAuth() {
				fmt.Fprintln(os.Stderr, "提示：尚未检测到 Gemini CLI 的 Google OAuth 登录态，请在终端运行 `gemini` 完成一次登录。")
			}
		}
	}
	log.Printf("协调器引擎: %s | 会话 ACP 引擎: %s (model=%s)", prov.Name(), cfg.CLI.Engine, cfg.CLI.Model)

	hub := bus.New()
	rt := agent.New(store, cfg, prov, hub)
	if err := rt.Start(); err != nil {
		return err
	}
	defer rt.Close()

	app := api.New(store, rt, cfg, hub)
	previewAddr := cfg.Server.PreviewListen
	if *lan {
		if _, pp, err := net.SplitHostPort(previewAddr); err == nil {
			previewAddr = "0.0.0.0:" + pp
		}
	}
	preview := &http.Server{
		Addr:              previewAddr,
		Handler:           app.ExternalPreviewHandler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		if err := preview.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("preview: %v", err)
		}
	}()

	server := &http.Server{
		Addr:              cfg.Server.Listen,
		Handler:           app.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = preview.Shutdown(shutdown)
		_ = server.Shutdown(shutdown)
	}()

	fmt.Printf("%s\n数据目录: %s\n", version, *dataDir)
	if cfg.Server.Token == "" {
		fmt.Printf("工作台: http://%s\n", cfg.Server.Listen)
	} else {
		fmt.Println("工作台（局域网访问，需要令牌）：")
		for _, lip := range lanIPs() {
			fmt.Printf("  http://%s:%s/?token=%s\n", lip, port, cfg.Server.Token)
		}
	}
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func client(args []string) error {
	cmd := args[0]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	server := fs.String("server", "http://127.0.0.1:17890", "服务地址")
	token := fs.String("token", "", "访问令牌")
	project := fs.String("project", "", "项目 ID")
	thread := fs.String("thread", "", "会话 ID")
	name := fs.String("name", "", "项目名称")
	root := fs.String("root", "", "项目根目录")
	goal := fs.String("goal", "", "项目目标")
	message := fs.String("message", "", "消息内容")
	mode := fs.String("mode", "work", "会话模式 work|readonly|verify")
	isolated := fs.Bool("isolated", false, "强制隔离 git worktree")
	criteria := fs.String("criteria", "", "验收标准")
	all := fs.Bool("all", false, "包含已解决会话")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	base := strings.TrimRight(*server, "/")
	call := func(method, path string, body any) error {
		var r io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			r = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, base+path, r)
		if err != nil {
			return err
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if *token != "" {
			req.Header.Set("X-AGU-Token", *token)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		var pretty bytes.Buffer
		if json.Indent(&pretty, out, "", "  ") == nil {
			fmt.Println(pretty.String())
		} else {
			fmt.Println(string(out))
		}
		if res.StatusCode >= 400 {
			return fmt.Errorf("HTTP %d", res.StatusCode)
		}
		return nil
	}

	switch cmd {
	case "status":
		return call("GET", "/api/system/status", nil)
	case "projects":
		return call("GET", "/api/projects", nil)
	case "create":
		return call("POST", "/api/projects", map[string]string{"name": *name, "root": *root, "goal": *goal})
	case "chat":
		return call("POST", "/api/projects/"+*project+"/messages", map[string]string{"content": *message})
	case "task":
		return call("POST", "/api/projects/"+*project+"/threads", map[string]any{"task": *message, "mode": *mode, "isolated": *isolated})
	case "threads":
		q := ""
		if *all {
			q = "?includeResolved=1"
		}
		return call("GET", "/api/projects/"+*project+"/threads"+q, nil)
	case "show":
		return call("GET", "/api/threads/"+*thread, nil)
	case "verify":
		return call("POST", "/api/threads/"+*thread+"/verify", map[string]string{"criteria": *criteria})
	case "merge", "discard", "cancel", "retry", "resolve", "reopen":
		return call("POST", "/api/threads/"+*thread+"/"+cmd, map[string]any{})
	default:
		usage()
		return fmt.Errorf("未知命令: %s", cmd)
	}
}

func loadOrCreateToken(path string) (string, error) {
	if data, err := os.ReadFile(path); err == nil {
		if t := strings.TrimSpace(string(data)); t != "" {
			return t, nil
		}
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	token := hex.EncodeToString(b[:])
	return token, os.WriteFile(path, []byte(token+"\n"), 0o600)
}

func lanIPs() []string {
	var out []string
	ifaces, _ := net.Interfaces()
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok && ipnet.IP.To4() != nil {
				out = append(out, ipnet.IP.String())
			}
		}
	}
	if len(out) == 0 {
		out = []string{"127.0.0.1"}
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func mustGetwd() string {
	d, _ := os.Getwd()
	return d
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
