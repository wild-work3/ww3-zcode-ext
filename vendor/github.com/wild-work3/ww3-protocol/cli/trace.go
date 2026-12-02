package cli

// trace.go 请求/响应落盘（诊断用，W3-59）。
//
// 为什么需要：联调时「模型答错了 / 上游 401 / 为什么没走这个渠道」这类问题，
// 只看一行 `model=xx msgs=3` 的摘要根本复盘不了。旧版靠用户手工抓包；
// ww3 的多进程架构里抓包更麻烦（gateway → core → 插件三层 stdio）。
// 因此提供统一的落盘通道：每个请求一份 JSONL，按时间顺序记录入站请求、
// 上游 HTTP 请求/响应、流式帧、以及各层的判定（路由/降级/错误分类）。
//
// 开关：环境变量 `WW3_TRACE=1`（或各组件自己的 `--trace`）。**默认关闭**——
// 它写完整请求体与模型输出正文，持续开启会产生磁盘噪音，属于排障工具。
// `--trace` 是**契约级调试开关**：gateway 打开后会把它传给 core，core 再通过
// `WW3_TRACE=1` 传给所有渠道/拦截器插件，因此一次开启即全链生效。
//
// **不做脱敏**（用户 m00670 定案）：脱敏要对 body 做一遍 JSON 反序列化+再序列化，
// 在 30MiB 级别的请求体上是实打实的开销，而这个开关本来就是排障时临时打开、
// 面向本机个人使用的。头信息按原样落盘（Authorization/Cookie 会有明文）。
// 若需要「可长期留存的审计日志」，那是另一套东西，不要复用本开关。
//
// 单个字段上限 traceFieldCap：超长（base64 图片、超大 tool 结果）截断并标注总长度，
// 避免一个 1.6MB 截图把日志撑爆。截断直接作用在**原始字节**上，不做编解码。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

// traceFieldCap 单个字段/正文体的落盘上限（字节）。
const traceFieldCap = 512 << 10

// traceOn 进程级开关（初值读环境变量；`--trace` / SetTrace 可再次打开）。
var traceOn = os.Getenv("WW3_TRACE") == "1" || os.Getenv("WW3_TRACE") == "true"

// TraceEnabled 当前进程是否开启请求/响应落盘。
func TraceEnabled() bool { return traceOn }

// SetTrace 运行时开关（`--trace` 用；同时导出 WW3_TRACE 让子进程继承）。
//
// 契约要求「一次开启全链生效」：插件都是 core 的子进程，`exec` 默认继承父进程环境，
// 所以这里把环境变量写下去，core 拉起的渠道/拦截器插件即自动开启。
func SetTrace(on bool) {
	traceOn = on
	if on {
		_ = os.Setenv("WW3_TRACE", "1")
	} else {
		_ = os.Unsetenv("WW3_TRACE")
	}
}

// Tracer 一个组件的 trace 写入器（并发安全，每行 fsync）。
//
// name 用来区分来源（gateway / core / workbuddy …），进文件名，便于多进程混写后过滤。
type Tracer struct {
	mu   sync.Mutex
	name string
	f    *os.File
	day  string
	dir  string
	buf  bytes.Buffer // 复用拼行缓冲，避免每次分配
}

// Trace 返回组件的 tracer；未开启或 dataDir 为空时返回 nil（调用方直接链式调用即可）。
func Trace(dataDir, name string) *Tracer {
	if !traceOn || dataDir == "" {
		return nil
	}
	t := &Tracer{name: name, dir: filepath.Join(dataDir, SubLogs)}
	if err := os.MkdirAll(t.dir, 0o755); err != nil {
		return nil
	}
	return t
}

// writeLine 写一行（调用方持锁；buf 内容视为完整 JSON 对象）。
//
// 按日滚动：跨天第一次写入时换文件。每行 fsync，强杀进程后仍能取证。
func (t *Tracer) writeLine(b []byte) {
	day := time.Now().Format("20060102")
	if t.f == nil || t.day != day {
		if t.f != nil {
			_ = t.f.Close()
		}
		p := filepath.Join(t.dir, "trace@"+t.name+"@"+day+".jsonl")
		f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			t.f = nil
			return
		}
		t.f, t.day = f, day
	}
	_, _ = t.f.Write(b)
	_ = t.f.Sync()
}

// appendJSON 把一个值序列化进缓冲；失败时写 null（不影响整行）。
func appendJSON(buf *bytes.Buffer, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		buf.WriteString("null")
		return
	}
	buf.Write(b)
}

// appendRaw 写入一个值：合法 JSON 原样写；否则当**字符串转义**后写；超长则截断并标注。
//
// **必须保证输出是合法 JSON**：上游返回的 HTML 错误页含裸换行，直接写会打断 JSONL
// 的「一行一条」结构，整份 trace 就没法按行 grep/管道处理。
// 正常路径只做一次 json.Valid 扫描（请求/响应体本来就是 JSON），不做反序列化。
func appendRaw(buf *bytes.Buffer, b []byte) {
	n := len(b)
	if n == 0 {
		buf.WriteString(`""`)
		return
	}
	if n > traceFieldCap {
		b = b[:traceFieldCap]
	}
	isJSON := json.Valid(b)
	switch {
	case isJSON && n <= traceFieldCap:
		buf.Write(b) // 正常路径：零编解码
	case isJSON:
		buf.WriteString(`{"_json_head":`)
		buf.Write(b)
		buf.WriteString(`,"_truncated_bytes":`)
		buf.WriteString(strconv.Itoa(n))
		buf.WriteString(`}`)
	case n <= traceFieldCap:
		buf.Write(strconv.AppendQuote(buf.AvailableBuffer(), string(b)))
	default:
		buf.WriteString(`{"_text_head":`)
		buf.Write(strconv.AppendQuote(buf.AvailableBuffer(), string(b)))
		buf.WriteString(`,"_truncated_bytes":`)
		buf.WriteString(strconv.Itoa(n))
		buf.WriteString(`}`)
	}
}

// appendField 写 `,"key":` + 原始 JSON 值。
func appendField(buf *bytes.Buffer, key string, raw []byte) {
	buf.WriteString(`,"`)
	buf.WriteString(key)
	buf.WriteString(`":`)
	appendRaw(buf, raw)
}

// appendObjField 写 `,"key":` + 序列化后的值。
func appendObjField(buf *bytes.Buffer, key string, v any) {
	buf.WriteString(`,"`)
	buf.WriteString(key)
	buf.WriteString(`":`)
	appendJSON(buf, v)
}

// header 开始一行：{"ts":...,"src":...。
func (t *Tracer) begin(buf *bytes.Buffer) {
	buf.Reset()
	buf.WriteString(`{"ts":"`)
	buf.WriteString(time.Now().Format(time.RFC3339Nano))
	buf.WriteString(`","src":"`)
	buf.WriteString(t.name)
	buf.WriteString(`"`)
}

// Req 记一次入站请求（gateway 的 /v1、core 的 chat.generate、插件的 IPC invoke 等）。
//
// headers 原样落盘（不脱敏，见文件头说明）；body 按原始字节写入。
func (t *Tracer) Req(method, path string, headers map[string]string, raw []byte) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	buf := &t.buf
	t.begin(buf)
	buf.WriteString(`,"event":"request"`)
	appendObjField(buf, "method", method)
	appendObjField(buf, "path", path)
	if len(headers) > 0 {
		appendObjField(buf, "headers", headers)
	}
	appendField(buf, "body", raw)
	buf.WriteString("}\n")
	t.writeLine(buf.Bytes())
}

// Resp 记一次响应（上游 HTTP 响应或下游最终结果）。
func (t *Tracer) Resp(status int, headers map[string]string, raw []byte, extra map[string]any) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	buf := &t.buf
	t.begin(buf)
	buf.WriteString(`,"event":"response"`)
	appendObjField(buf, "status", status)
	if len(headers) > 0 {
		appendObjField(buf, "headers", headers)
	}
	if len(raw) > 0 {
		appendField(buf, "body", raw)
	}
	for k, v := range extra {
		appendObjField(buf, k, v)
	}
	buf.WriteString("}\n")
	t.writeLine(buf.Bytes())
}

// Event 记一条判定（路由决策、错误分类、降级、耗时）。
func (t *Tracer) Event(name string, data map[string]any) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	buf := &t.buf
	t.begin(buf)
	buf.WriteString(`,"event":"event"`)
	appendObjField(buf, "name", name)
	for k, v := range data {
		appendObjField(buf, k, v)
	}
	buf.WriteString("}\n")
	t.writeLine(buf.Bytes())
}

// Frame 记一条流式增量帧（原始 JSON 直接写入，不编解码）。
func (t *Tracer) Frame(name string, raw []byte) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	buf := &t.buf
	t.begin(buf)
	buf.WriteString(`,"event":"frame"`)
	appendObjField(buf, "name", name)
	appendField(buf, "data", raw)
	buf.WriteString("}\n")
	t.writeLine(buf.Bytes())
}

// Error 记一次失败（含分类与可读原因）。
func (t *Tracer) Error(kind, scope, msg string, extra map[string]any) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	buf := &t.buf
	t.begin(buf)
	buf.WriteString(`,"event":"error"`)
	appendObjField(buf, "kind", kind)
	appendObjField(buf, "scope", scope)
	appendObjField(buf, "message", msg)
	for k, v := range extra {
		appendObjField(buf, k, v)
	}
	buf.WriteString("}\n")
	t.writeLine(buf.Bytes())
}

// Close 关闭文件。
func (t *Tracer) Close() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.f != nil {
		_ = t.f.Close()
		t.f = nil
	}
}

// RequestID 生成一个短请求 ID（trace 里用来把多行串起来）。
func RequestID() string {
	return fmt.Sprintf("%x", time.Now().UnixNano())
}
