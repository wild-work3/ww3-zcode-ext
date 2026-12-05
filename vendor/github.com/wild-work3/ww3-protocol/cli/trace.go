package cli

// trace.go 统一的**调试级别**开关（W3-59 引入落盘，W3-87 收敛为三级）。
//
// 为什么需要：联调时「模型答错了 / 上游 401 / 为什么没走这个渠道」这类问题，
// 只看一行 `model=xx msgs=3` 的摘要根本复盘不了。旧版靠用户手工抓包；
// ww3 的多进程架构里抓包更麻烦（gateway → core → 插件三层 stdio），
// 因此提供一条统一的开关：一次开启，全链生效。
//
// 三级（取代早期的 `--trace` + `--debug` 两个布尔开关）：
//
//	off      —— 什么都不额外记录（缺省）
//	on       —— 提高日志级别：路由/换号/降级原因、上游状态码、首字节与总耗时、
//	            重试次数、错误分类。**不含正文与凭据**，可以建议终端用户长期开着、
//	            出问题时把 <data>/logs/ 回传。
//	verbose  —— 在 on 的基础上再落**完整报文**：入站请求体、上游 HTTP 请求/响应、
//	            流式帧、各层判定，写 <data>/logs/trace@<name>@<YYYYMMDD>.jsonl。
//	            体积大、含明文凭据（Authorization/Cookie），仅临时排障用。
//
// 为什么要分三级而不是两个开关：两者本是同一条「调试详细度」轴上的两档，
// 拆成两个布尔就会出现「开了 trace 却关着 debug」这种自相矛盾的组合（实测配置 UI 上
// 用户确实会这么点）。三级只有一个事实，UI 也就是一个下拉框。
//
// 开关形式：`--trace off|on|verbose`（任意位置），或环境变量 `WW3_TRACE=off|on|verbose`。
// **旧写法仍然接受**（不静默失效）：裸 `--trace` 视同 `verbose`（保持 W3-59 的语义），
// `--debug` 视同 `on`（保持 W3-84 的语义），`WW3_DEBUG=1` 也映射为 `on`。
// 但**弃用**：帮助文本、文档与配置 UI 都不再列出它们。
//
// **不做脱敏**（用户 m00670 定案）：脱敏要对 body 做一遍 JSON 反序列化+再序列化，
// 在 30MiB 级别的请求体上是实打实的开销，而这个级别本来就是排障时临时打开、
// 面向本机个人使用的。头信息按原样落盘（Authorization/Cookie 会有明文）。
// 若需要「可长期留存的审计日志」，那是另一套东西，不要复用本开关。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// traceFieldCap 单个字段/正文体的落盘上限（字节）。
const traceFieldCap = 512 << 10

// TraceLevel 调试详细度（三级，见文件头）。
type TraceLevel int

const (
	TraceOff     TraceLevel = iota // 都不额外记录
	TraceOn                        // 只提日志级别，不含正文与凭据
	TraceVerbose                   // 再加完整报文落盘（含明文凭据）
)

// String 便于日志/帮助里显示。
func (l TraceLevel) String() string {
	switch l {
	case TraceOn:
		return "on"
	case TraceVerbose:
		return "verbose"
	default:
		return "off"
	}
}

// ParseTraceLevel 解析开关值。空串/未知值返回 TraceOff 与 false（调用方据此报错）。
func ParseTraceLevel(s string) (TraceLevel, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "off", "0", "false", "no":
		return TraceOff, true
	case "on", "1", "true", "yes":
		return TraceOn, true
	case "verbose", "2", "all":
		return TraceVerbose, true
	}
	return TraceOff, false
}

// traceLvl 进程级开关。初值读环境变量，并兼容历史变量（见文件头「旧写法仍然接受」）。
var traceLvl = envTraceLevel()

func envTraceLevel() TraceLevel {
	if v := os.Getenv("WW3_TRACE"); v != "" {
		// 历史形态 WW3_TRACE=1 等价于 verbose（W3-59 原本就是「落完整报文」）。
		if v == "1" || strings.EqualFold(v, "true") {
			return TraceVerbose
		}
		if l, ok := ParseTraceLevel(v); ok {
			return l
		}
	}
	if v := os.Getenv("WW3_DEBUG"); v == "1" || strings.EqualFold(v, "true") {
		return TraceOn // 历史 WW3_DEBUG=1 → on（W3-84 原本就是「只提日志级别」）
	}
	return TraceOff
}

// TraceLevelOf 当前调试级别。
func TraceLevelOf() TraceLevel { return traceLvl }

// TraceEnabled 是否需要落完整报文（等价于 level == verbose）。
// 保留这个名字是因为大量调用点只关心「要不要挂 Tracer」。
func TraceEnabled() bool { return traceLvl >= TraceVerbose }

// DebugEnabled 是否需要提日志级别（等价于 level >= on）。
func DebugEnabled() bool { return traceLvl >= TraceOn }

// SetTraceLevel 设置级别并把同一个值导出给子进程（契约要求「一次开启全链生效」）。
func SetTraceLevel(l TraceLevel) {
	traceLvl = l
	_ = os.Setenv("WW3_TRACE", l.String())
	// 历史变量必须同步清掉，否则子进程的 envTraceLevel 会把它当成有效值，
	// 出现「父进程 off 但子进程 on」这类无法解释的现象。
	if l == TraceOff {
		_ = os.Unsetenv("WW3_DEBUG")
	}
}

// SetTrace 兼容旧调用（W3-59 的布尔语义）：true = verbose。
//
// Deprecated: 新代码用 SetTraceLevel。
func SetTrace(on bool) {
	if on {
		SetTraceLevel(TraceVerbose)
		return
	}
	SetTraceLevel(TraceOff)
}

// SetDebug 兼容旧调用（W3-84 的布尔语义）：true = on。
//
// Deprecated: 新代码用 SetTraceLevel。
func SetDebug(on bool) {
	if on && traceLvl < TraceOn {
		SetTraceLevel(TraceOn)
		return
	}
	if !on && traceLvl == TraceOn {
		SetTraceLevel(TraceOff)
	}
}

// Tracer 一个组件的 trace 写入器（并发安全，每行 fsync）。仅在 verbose 级别下非 nil。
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

// Trace 返回组件的 tracer；级别不是 verbose 或 dataDir 为空时返回 nil
// （调用方直接链式调用即可，nil 接收者全部安全）。
func Trace(dataDir, name string) *Tracer {
	if !TraceEnabled() || dataDir == "" {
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

// DebugfIf 在级别 >= on 时写一条 DEBUG 级日志；未开启时直接返回（nil 接收者也安全）。
//
// 这是给各组件用的便捷入口：不需要自己判 DebugEnabled 再分支。
func (l *Logger) DebugfIf(format string, a ...any) {
	if !DebugEnabled() {
		return
	}
	l.Debugf(format, a...)
}

// RequestID 生成一个短请求 ID（trace 里用来把多行串起来）。
func RequestID() string {
	return fmt.Sprintf("%x", time.Now().UnixNano())
}
