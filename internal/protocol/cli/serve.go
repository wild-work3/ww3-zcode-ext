// Package cli 的 serve.go 提供插件「serve」命令的共享底座（UI Slot 平台化）：
//
//   - 绑定回环端口（只接受 127.0.0.1，端口缺省 0 = 系统分配）；
//   - 绑定成功后向 stdout 写**一条** JSONL 就绪帧（serve-ready），这是 gateway 得知
//     实际端口的唯一通道，绝不能用日志/stderr 猜端口；
//   - 跑 HTTP，直到收到 SIGINT/SIGTERM 或（可选）stdin 关闭。
//
// 就绪帧之后 stdout 不再输出任何业务内容（日志一律 stderr/文件），否则会污染
// gateway 用来读端口的那条管道。这也是「stdout 只走协议」红线在 serve 形态下的延伸。
package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

// ServeReadyOp 是 serve-ready 就绪帧的 op 值。
const ServeReadyOp = "serve-ready"

// ServeReady 是插件 `serve` 命令绑定成功后打到 stdout 的单条 JSONL 帧。
type ServeReady struct {
	V      int    `json:"v"`
	Op     string `json:"op"`
	Listen string `json:"listen"` // 实际监听地址，形如 127.0.0.1:PORT
}

// ListenLoopback 解析 --listen 参数并绑定回环监听。
//
// 安全硬约束：只接受 127.0.0.1（可省略 host 表示 127.0.0.1）；0.0.0.0/:: 一律拒绝，
// 插件的 Web 服务是给 gateway 反代用的，绝不能直接暴露到局域网/公网。
// port 缺省或 0 = 系统动态分配。返回 listener 与实际监听地址（端口已确定）。
func ListenLoopback(addr string) (net.Listener, string, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		// 只给了端口（如 ":0"）或只给了主机（"127.0.0.1"）
		if strings.HasPrefix(addr, ":") {
			host, port = "127.0.0.1", strings.TrimPrefix(addr, ":")
		} else {
			host, port = addr, "0"
		}
	}
	if host == "" {
		host = "127.0.0.1"
	}
	if host != "127.0.0.1" && host != "localhost" {
		return nil, "", fmt.Errorf("serve 只允许监听 127.0.0.1（收到 %q），插件 Web 服务仅经 gateway 反代", host)
	}
	if host == "localhost" {
		host = "127.0.0.1"
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(host, port))
	if err != nil {
		return nil, "", err
	}
	return ln, ln.Addr().String(), nil
}

// WriteReady 向 stdout 写一条 serve-ready 就绪帧并立即 flush。
func WriteReady(w interface{ Write([]byte) (int, error) }, listen string) error {
	b, err := json.Marshal(ServeReady{V: 1, Op: ServeReadyOp, Listen: listen})
	if err != nil {
		return err
	}
	if _, err := w.Write(append(b, '\n')); err != nil {
		return err
	}
	if f, ok := w.(interface{ Sync() error }); ok {
		_ = f.Sync()
	}
	return nil
}

// ServeWeb 跑插件 serve 命令的后半段：写就绪帧 → 起 HTTP → 等退出信号。
//
// handler 是插件自己的路由（`/` 下挂页面与 API）；log 可为 nil（不记退出日志）。
// 收到 SIGINT/SIGTERM 后优雅关闭 HTTP（shutdownTimeout 内），返回 nil。
// 注意：stdin 关闭**不会**触发退出——gateway 起 serve 时常把 stdin 置为 /dev/null，
// 若把 stdin EOF 当退出信号，进程会立刻自杀。
func ServeWeb(ln net.Listener, listen string, handler http.Handler, log *Logger, shutdownTimeout time.Duration) error {
	if err := WriteReady(os.Stdout, listen); err != nil {
		_ = ln.Close()
		return fmt.Errorf("写就绪帧失败: %w", err)
	}
	if shutdownTimeout <= 0 {
		shutdownTimeout = 3 * time.Second
	}
	srv := &http.Server{Handler: handler}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh
	if log != nil {
		log.Infof("serve 收到退出信号，优雅关闭")
	}
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	_ = srv.Shutdown(ctx)
	<-errCh // 收掉 Serve 的返回（ErrServerClosed 属正常）
	return nil
}
