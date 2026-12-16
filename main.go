// mock_server：可配置的缓存代理服务。
//
// 请求路径按规则匹配后转发到上游；首次请求走真实上游并把响应写入 SQLite，
// 之后相同缓存 Key 的请求直接返回缓存（响应头 X-Cache: HIT/MISS/BYPASS）。
// 管理界面与 REST API 挂在 /admin 下。
package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"mock_server/internal/admin"
	"mock_server/internal/builtin"
	"mock_server/internal/mcp"
	"mock_server/internal/proxy"
	"mock_server/internal/rule"
	"mock_server/internal/store"
)

//go:embed web
var webEmbed embed.FS

func main() {
	addr := flag.String("addr", "127.0.0.1:8080",
		"监听地址，格式 host:port；只改端口用 127.0.0.1:9000，局域网访问用 0.0.0.0:9000（首次会触发防火墙授权）")
	dbPath := flag.String("db", filepath.Join("data", "system.db"), "系统 SQLite 文件路径（分组/规则/日志/设置）；默认缓存库在同目录 cache.db，额外缓存库在设置页创建")
	maxBodyMB := flag.Int64("max-body", 32, "单次请求/响应体最大体积（MB）")
	upstreamTimeout := flag.Duration("upstream-timeout", 30*time.Second, "上游请求超时（如 30s、2m）：约束等待响应头与读取响应体的总时长，SSE 不受限")
	adminToken := flag.String("admin-token", os.Getenv("MOCK_ADMIN_TOKEN"),
		"管理端令牌；设置后 /admin/api/* 与 /admin/mcp 需带 Authorization: Bearer <token>（默认读环境变量 MOCK_ADMIN_TOKEN，为空表示不校验）")
	mcpStdio := flag.Bool("mcp", false, "以 MCP stdio 模式启动（通过标准输入输出提供 JSON-RPC 2.0 工具，不启动 HTTP 监听）")
	flag.Usage = usage
	flag.Parse()

	st, err := store.Open(*dbPath)
	if err != nil {
		log.Fatalf("打开数据库失败: %v", err)
	}
	// 已保存的运行配置（前端改过）默认优先，命令行显式参数覆盖它。
	effectiveAddr, effectiveMaxBodyMB, effectiveTimeout, effectiveToken := applySavedRuntimeConfig(st, *addr, *maxBodyMB, *upstreamTimeout, *adminToken)
	defer st.Close()
	if err := st.MigrateGroups(); err != nil {
		log.Printf("迁移规则分组失败（忽略）: %v", err)
	}
	if err := st.SeedIfEmpty(); err != nil {
		log.Printf("写入示例规则失败（忽略）: %v", err)
	}
	if err := builtin.EnsureSamples(st); err != nil {
		log.Printf("写入内置测试样例失败（忽略）: %v", err)
	}
	if n, err := rule.MigrateLegacyRules(st); err != nil {
		log.Printf("迁移旧规则失败（忽略）: %v", err)
	} else if n > 0 {
		log.Printf("已迁移 %d 条旧规则到新模型", n)
	}

	webFS, err := fs.Sub(webEmbed, "web")
	if err != nil {
		log.Fatalf("加载内嵌页面失败: %v", err)
	}

	px := proxy.New(st, proxy.Options{
		MaxBodyBytes:    effectiveMaxBodyMB << 20,
		UpstreamTimeout: effectiveTimeout,
	})
	adSrv := admin.NewServer(st, webFS)
	mcpSrv := mcp.New(st, adSrv)
	if *mcpStdio {
		if err := mcpSrv.ServeStdio(os.Stdin, os.Stdout); err != nil {
			log.Fatalf("MCP stdio 运行失败: %v", err)
		}
		return
	}
	adSrv.MountMCP(mcpSrv)
	tokenHolder := admin.NewTokenHolder(effectiveToken)
	admin.WithSettings(adSrv,
		func() string { return effectiveAddr },
		func(t string) { tokenHolder.Set(t) },
		func(maxBody int64, timeout time.Duration) { px.SetLimits(maxBody, timeout) },
	)
	var ad http.Handler = adSrv
	ad = admin.WithAuthHolder(tokenHolder, ad)
	stopPurge := startPurge(st)
	defer stopPurge()

	srv := &http.Server{
		Addr:              effectiveAddr,
		Handler:           newMux(ad, proxy.WithCORS(px)),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		log.Println("收到退出信号，正在关闭…")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	log.Printf("Mock Server 已启动")
	log.Printf("  管理界面: http://%s/admin/", effectiveAddr)
	log.Printf("  授权访问: %s", protectedNote(effectiveAddr, effectiveToken))
	log.Printf("  数据文件: %s", *dbPath)
	log.Printf("  代理示例: http://%s/redirect/demo/api/3000/0/0/1 （首次启动自带示例分组与规则）", effectiveAddr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("服务退出: %v", err)
	}
	log.Println("已退出")
}

// applySavedRuntimeConfig 合并已保存配置与命令行参数：
// 已保存值（前端改过）为默认，命令行显式给出的参数覆盖它。
// flag.Visit 只统计真正出现在命令行上的参数，因此未给 -addr 时可用已保存地址。
func applySavedRuntimeConfig(st *store.Store, cmdAddr string, cmdMaxBodyMB int64, cmdTimeout time.Duration, cmdToken string) (string, int64, time.Duration, string) {
	saved := st.GetRuntimeConfig()
	visited := map[string]bool{}
	flag.Visit(func(f *flag.Flag) { visited[f.Name] = true })

	addr := saved.Addr
	if visited["addr"] {
		addr = cmdAddr
	} else if addr == "" {
		addr = cmdAddr
	}
	maxBodyMB := saved.MaxBodyMB
	if visited["max-body"] {
		maxBodyMB = cmdMaxBodyMB
	} else if maxBodyMB <= 0 {
		maxBodyMB = cmdMaxBodyMB
	}
	timeout := time.Duration(saved.UpstreamTimeoutSec) * time.Second
	if visited["upstream-timeout"] {
		timeout = cmdTimeout
	} else if timeout <= 0 {
		timeout = cmdTimeout
	}
	token := cmdToken
	if !visited["admin-token"] && st.AdminToken() != "" {
		token = st.AdminToken()
	} else if visited["admin-token"] {
		token = cmdToken
	}
	return addr, maxBodyMB, timeout, token
}

// usage 打印命令行帮助；-h 与 --help 由 flag 包自动触发。
func usage() {
	out := flag.CommandLine.Output()
	name := filepath.Base(os.Args[0])
	fmt.Fprintf(out, "Mock Server — 可配置的缓存代理\n\n用法:\n  %s [选项]\n\n选项:\n", name)
	flag.PrintDefaults()
	fmt.Fprint(out, "  -h, --help\n        显示本帮助并退出\n")
	fmt.Fprintf(out, `
示例:
  %[1]s                              # 默认监听 127.0.0.1:8080
  %[1]s -addr 127.0.0.1:9000         # 改用 9000 端口（仅本机）
  %[1]s -addr 0.0.0.0:9000           # 改用 9000 端口并允许局域网访问
  %[1]s -addr 0.0.0.0:8080 -admin-token 换成口令   # 局域网访问且管理端需要令牌
  %[1]s -db D:\data\mock_server.db   # 指定数据库文件
  %[1]s -h                           # 显示本帮助（--help 等价）

提示:
  端口写在 -addr 的冒号后面，例如 -addr 127.0.0.1:9000；
  默认只监听本机，改成 0.0.0.0 才能被局域网访问；
  允许局域网访问时请设置管理令牌（-admin-token 或环境变量 MOCK_ADMIN_TOKEN），
  否则同一网络内任何人都能修改规则、查看缓存与日志；
  优先级：显式 -addr > 设置页保存的监听地址 > 默认 127.0.0.1:8080。
  scripts\start.bat 与 scripts\restart.bat 不再传 -addr，设置页保存的地址会生效；
  scripts\start-lan.bat 是显式局域网模式，固定使用 0.0.0.0:8080。
`, name)
}

// newMux 装配路由：/admin 走管理端（可选令牌校验），其余路径走缓存代理。
func newMux(ad, px http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /admin", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/admin/", http.StatusFound)
	})
	mux.Handle("/admin/", recoverWrap(ad))
	mux.Handle("/", recoverWrap(px))
	return mux
}

// startPurge 启动过期缓存清理：启动时清一次，之后每 10 分钟一次。
// 返回停止函数。过期条目不再依赖「被再次访问」才删除。
func startPurge(st *store.Store) func() {
	const interval = 10 * time.Minute
	purge := func() {
		n, err := st.PurgeExpired()
		if err != nil {
			// 迁移/搬移进行中会拒绝清理，属于预期跳过，不算失败。
			if !errors.Is(err, store.ErrMigrateBusy) {
				log.Printf("清理过期缓存失败（忽略）: %v", err)
			}
			return
		}
		if n > 0 {
			log.Printf("已清理 %d 条过期缓存", n)
		}
	}
	purge()
	t := time.NewTicker(interval)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-t.C:
				purge()
			case <-done:
				t.Stop()
				return
			}
		}
	}()
	return func() { close(done) }
}

// protectedNote 描述管理端是否受令牌保护，且是否暴露到本机之外。
func protectedNote(addr, token string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	local := host == "" || host == "127.0.0.1" || host == "::1" || strings.EqualFold(host, "localhost")
	switch {
	case token != "" && local:
		return "已启用管理令牌"
	case token != "":
		return "已启用管理令牌，且监听非本机地址（局域网内需带令牌访问）"
	case local:
		return "未启用管理令牌（仅本机监听，默认行为）"
	default:
		return "警告：未启用管理令牌却监听 " + addr + "，同一网络内任何人都能访问管理接口，建议加 -admin-token"
	}
}

// recoverWrap 捕获 handler panic，返回 500 而不是断开连接。
func recoverWrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if p := recover(); p != nil {
				log.Printf("panic: %v\n%s", p, debug.Stack())
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error": fmt.Sprintf("internal error: %v", p),
				})
			}
		}()
		next.ServeHTTP(w, r)
	})
}
