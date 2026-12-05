// Package meta 定义插件元数据（manifest）、能力清单与模型/资源信息结构（PLUGIN_PROTOCOL §3/§5）。
package meta

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Manifest 插件元数据（控制面 initialize 上报，也用于清单/商店）。
type Manifest struct {
	ID           string       `json:"id"`
	Name         string       `json:"name"`
	Version      string       `json:"version"`
	Protocol     ProtocolRng  `json:"protocol"`
	Execution    Execution    `json:"execution"`
	Capabilities Capabilities `json:"capabilities,omitempty"`
	// DefaultChannels 声明安装后应存在的渠道实例；空表表示不自动创建。
	// initialize 返回同一份 Manifest，旧插件不带此字段仍可正常运行。
	DefaultChannels []DefaultChannel `json:"default_channels,omitempty"`
	// MultiChannels=true：允许用户自建多个渠道实例；与插件凭据添加无关。
	// 实例 ID 就是模型命名空间前缀（custom-api 这类「一个端点 = 一个前缀」的渠道；W3-44）。
	MultiChannels bool   `json:"multi_channels,omitempty"`
	Icon          string `json:"icon,omitempty"`
	Color         string `json:"color,omitempty"`
	Description   string `json:"description,omitempty"`
	// UI 声明本插件的 Web 面板入口（主面板 / 设置面板各 0～N 个 slot）。
	// 缺省（nil）表示无自定义 UI，gateway 不为其启动 serve 进程、不挂 /ext/<id>/*。
	UI *UI `json:"ui,omitempty"`
	// Tools 声明本插件提供的可选工具（供下游 agent 经 /tools/<plugin>/<tool> 调用）。
	// 空表 = 无工具。工具默认不启用（Tool.DefaultEnabled=false），由用户人审后在面板里开启。
	Tools []Tool `json:"tools,omitempty"`
}

// HasChannels 报告本插件是否声明渠道实例（default_channels 或 multi_channels）。
//
// 仅用于渠道实例创建/展示，不可用作凭据添加资格。插件凭据独立于渠道及池，
// 添加资格由插件 auth.methods 决定（工具插件也可持有凭据）。
func (m Manifest) HasChannels() bool {
	return len(m.DefaultChannels) > 0 || m.MultiChannels
}


// 插槽（slot）：宿主侧的插入点。插件通过**能力声明**（而非分类字段）注册到零个或多个插槽。
// 术语约定：宿主侧插入点叫「插槽/slot」，插件侧对应的声明叫「能力」——二者一一对应，
// 但视角不同（宿主决定有哪些插槽，插件决定注册哪些能力）。
//
// UI 因出现位置不同拆成两个平级插槽：主面板标签（仪表盘）与设置面板标签（配置界面）。
const (
	SlotHook      = "hook"      // 拦截器：conversation 含 hook.stream / request.prepare
	SlotModel     = "model"     // 模型服务：chat.generate / systemone.decide / images.generate（标准或准标准 API）
	SlotDashboard = "dashboard" // 仪表盘：ui.main 非空（主面板标签）
	SlotSettings  = "settings"  // 配置界面：ui.settings 非空（设置面板标签）
	SlotTool      = "tool"      // 工具：tools[] 非空
)

// Slots 返回本插件注册的插槽列表（按固定顺序：model/hook/dashboard/settings/tool）。
// 仅供展示/分组用；运行时事实仍是 capabilities 与结构化字段。
func (m Manifest) Slots() []string {
	var out []string
	if m.Capabilities.HasConversation("chat.generate") || m.Capabilities.HasControl("systemone.decide") || m.Capabilities.HasControl("images.generate") {
		out = append(out, SlotModel)
	}
	if m.Capabilities.HasConversation("hook.stream") || m.Capabilities.HasConversation("request.prepare") {
		out = append(out, SlotHook)
	}
	if m.UI != nil && len(m.UI.Main) > 0 {
		out = append(out, SlotDashboard)
	}
	if m.UI != nil && len(m.UI.Settings) > 0 {
		out = append(out, SlotSettings)
	}
	if len(m.Tools) > 0 {
		out = append(out, SlotTool)
	}
	return out
}

// UI 插件（或 core/gateway 等内建组件）向宿主注册的 Web 面板入口。
//
// 只有声明了至少一个 slot 的插件才需要实现 `serve` 命令；gateway 据此在
// 主界面/设置界面生成标签，并用 iframe 嵌入 /ext/<id>/<entry>。
// 资源必须自包含：页面内的 CSS/JS/font 一律用**相对文档路径**（../assets/x.js），
// 禁止根绝对路径（/assets/x.js）——反代会剥前缀，根绝对路径会落到宿主而非插件。
type UI struct {
	Main     []Slot `json:"main,omitempty"`     // 主面板标签（0~N）
	Settings []Slot `json:"settings,omitempty"` // 设置面板标签（0~N）
}

// HasAny 报告是否声明了任意 UI slot。
func (u *UI) HasAny() bool {
	return u != nil && (len(u.Main) > 0 || len(u.Settings) > 0)
}

// Slot 一个标签入口。ID 在同一插件的同一位置唯一；Title 是纯文本标签（非 HTML）；
// Entry 是插件 HTTP 根下的**纯相对路径**（可含子目录，如 ui/index.html），不带协议/
// 前导斜杠/反斜杠/query/片段/路径穿越段。宿主拼成 /ext/<id>/<entry>。
type Slot struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Entry string `json:"entry"`
}

// ValidEntry 校验 entry 是否是合法相对路径：非空、无前导 "/"、无 "\\"、无 "?" "#"、
// 无协议、无 ".." 或 "." 段、无空段（a//b）。
func ValidEntry(e string) bool {
	if e == "" || strings.HasPrefix(e, "/") {
		return false
	}
	if strings.ContainsAny(e, "\\?#") || strings.Contains(e, "://") {
		return false
	}
	for _, seg := range strings.Split(e, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// DefaultChannel 是插件自带的渠道实例模板。Config 仅含可公开的默认值，不含凭据。
type DefaultChannel struct {
	ID     string         `json:"id"`
	Name   string         `json:"name"`
	Config map[string]any `json:"config,omitempty"`
	// Anonymous 声明本实例**没有凭据也能工作**（匿名/免费池通道，W3-87）。
	//
	// 这是**能力事实**，不是展示偏好：它说「这个实例未登录也可调用」。
	// 装上插件、渠道实例被 core 补建出来之后即可直接使用。
	//
	// 仅描述实例无凭据可用，不决定插件能否添加凭据。
	// 模型级免费由 models.list 的 pricing 表达。
	Anonymous bool `json:"anonymous,omitempty"`

	// Free 是旧 manifest 的读取兼容字段；free:true 表示匿名实例，
	// 不表示插件不能添加凭据。新插件请使用 Anonymous。
	// Deprecated: use Anonymous.
	Free bool `json:"free,omitempty"`
}

// ProtocolRng 协议版本兼容区间。
type ProtocolRng struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

// Execution 进程执行模式（PLUGIN_PROTOCOL §3.1，W3-20 定案；W3-65 收敛为单形态）。
//
// 只有 "call" 一个合法值：一个 invoke 一个进程，写完 result 即退出，无常驻。
// 字段留空视同 "call"（老插件与手写 manifest 的便利，不构成承诺）。
//
// 早期的 "stdio"（常连 JSONL RPC 循环）已按 W3-65 删除：core 从不使用它，
// 它只服务于测试/调试，而名字与 core 自身的 `ipc` 运行形态混淆。
type Execution struct {
	Control      string `json:"control"`               // 只能 "call"（留空同 call）
	Conversation string `json:"conversation"`          // 只能 "call"（留空同 call）
	MaxWorkers   int    `json:"max_workers,omitempty"` // 调用方并发上限提示（0=不限）
}

// Capabilities 按角色分组的能力集。
type Capabilities struct {
	Control      []string `json:"control,omitempty"`
	Conversation []string `json:"conversation,omitempty"`
}

// HasControl 报告是否声明某控制面能力。
func (c Capabilities) HasControl(m string) bool { return contains(c.Control, m) }

// HasConversation 报告是否声明某会话面能力。
func (c Capabilities) HasConversation(m string) bool { return contains(c.Conversation, m) }

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// Tool 插件声明的一个可选工具（供下游 agent 经 /tools/<plugin>/<tool> 调用）。
//
// 工具不是新 RPC 层，而是覆盖在既有控制面方法（capabilities.control）上的**元数据装饰层**：
// 它把“某个方法”重新包装成一个有描述、有参数 Schema、默认关闭的 agent 工具。
// 执行路径**只有一条**：`RT.Call(plugin, method, params)` —— 因此并发配额、超时、
// errkind 分类、trace、日志全部自动继承，不存在任何旁路。
//
// 淘汰的旧设计（勿恢复）：exec{kind:rpc|cli|http|doc} 四分类。`cli` 会 spawn 插件自身命令、
// 绕开并发信号量与 errkind；`http` 从未实现；`doc` 不是执行形态而是“没有执行体”。
// 契约：protocol/docs/PLUGIN_TOOLS.md（W3-66 / W3-67）。
//
// W3-30 的 systemone.decide / images.generate 是标准可选能力，**不走**本机制（它们有自己的
// /v1/* 端点与 capabilities.control 声明）。
type Tool struct {
	ID              string          `json:"id"`                         // ^[a-z][a-z0-9-]{1,40}$，插件内唯一
	Description     string          `json:"description"`                // 注入目录/手册/OpenAPI 用的描述
	Params          json.RawMessage `json:"params,omitempty"`           // 参数 JSON Schema（顶层必为 object）
	Method          string          `json:"method"`                     // 必填：控制面方法名，必须在 capabilities.control 声明
	Output          string          `json:"output,omitempty"`           // json | text（空 = json：原样回 result）
	TimeoutSeconds  int             `json:"timeout_seconds,omitempty"`  // 0 = 用调用方默认
	DefaultEnabled  bool            `json:"default_enabled,omitempty"`  // 旧 manifest 兼容；新声明使用 enable_policy
	EnablePolicy    string          `json:"enable_policy,omitempty"`    // required | default_on | default_off；空值兼容旧 default_enabled
	AccountRequired bool            `json:"account_required,omitempty"` // core 绑定渠道并注入 uid/config
}

// EffectiveEnablePolicy 兼容旧 manifest；新策略优先于 default_enabled。
func (t Tool) EffectiveEnablePolicy() string {
	if t.EnablePolicy != "" {
		return t.EnablePolicy
	}
	if t.DefaultEnabled {
		return ToolRequiredDefaultOn
	}
	return ToolRequiredDefaultOff
}

const (
	ToolRequired           = "required"
	ToolRequiredDefaultOn  = "default_on"
	ToolRequiredDefaultOff = "default_off"
)

// Tool 的 Output 取值（空串视同 json）。
//
// 只有两种：rpc 的 result 本来就是 JSON。`text` 表示“result 是 JSON 字符串，解包成纯文本回”。
// 曾经的 file / stream 从未实现，已删——要流式请走 capabilities.conversation。
const (
	ToolOutputJSON = "json"
	ToolOutputText = "text"
)

// ValidToolID 校验工具 id：^[a-z][a-z0-9-]{1,40}$（总长 2~41）。
func ValidToolID(id string) bool {
	if len(id) < 2 || len(id) > 41 {
		return false
	}
	if id[0] < 'a' || id[0] > 'z' {
		return false
	}
	for i := 1; i < len(id); i++ {
		c := id[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// Validate 校验单个工具的声明一致性（id / description / method 必填 / output / params Schema）。
// 能力级一致性（method ∈ capabilities.control）由调用方（core/conformance）
// 在拿到完整 manifest 后校验，此处只做结构级校验。
func (t Tool) Validate() error {
	if !ValidToolID(t.ID) {
		return fmt.Errorf("工具 id 非法（要求 ^[a-z][a-z0-9-]{1,40}$）: %q", t.ID)
	}
	if strings.TrimSpace(t.Description) == "" {
		return fmt.Errorf("工具 %s 缺少 description", t.ID)
	}
	if strings.TrimSpace(t.Method) == "" {
		return fmt.Errorf("工具 %s 缺少 method（必须指向一个 capabilities.control 方法）", t.ID)
	}
	if t.Output != "" {
		switch t.Output {
		case ToolOutputJSON, ToolOutputText:
		default:
			return fmt.Errorf("工具 %s: output 非法 %q（应 json|text）", t.ID, t.Output)
		}
	}
	switch t.EnablePolicy {
	case "", ToolRequired, ToolRequiredDefaultOn, ToolRequiredDefaultOff:
	default:
		return fmt.Errorf("工具 %s: enable_policy 非法 %q（应 required|default_on|default_off）", t.ID, t.EnablePolicy)
	}
	if t.TimeoutSeconds < 0 {
		return fmt.Errorf("工具 %s: timeout_seconds 不能为负", t.ID)
	}
	if len(t.Params) > 0 {
		var v any
		if err := json.Unmarshal(t.Params, &v); err != nil {
			return fmt.Errorf("工具 %s: params 不是合法 JSON: %v", t.ID, err)
		}
		if _, ok := v.(map[string]any); !ok {
			return fmt.Errorf("工具 %s: params 必须是 JSON 对象（Schema）", t.ID)
		}
	}
	return nil
}

// ModelInfo 模型信息（models.list，PLUGIN_PROTOCOL §5.2）。允许 null 的字段用指针/零值区分。
type ModelInfo struct {
	ID           string        `json:"id"`
	Name         string        `json:"name,omitempty"`
	Context      *int          `json:"context,omitempty"`
	InputPrice   *float64      `json:"input_price,omitempty"`
	OutputPrice  *float64      `json:"output_price,omitempty"`
	Capabilities Capabilities2 `json:"capabilities,omitempty"`
	// MaxTokens 上游声明的**单次响应输出上限**（tokens）；nil = 未声明，消费方不得编造。
	// 与 Context（输入上下文）不是一个概念：OpenRouter 称 max_completion_tokens，
	// OpenAI 官方 /models 根本不返回，故多数渠道为 nil。下游用于 /v1/models 的
	// max_output_tokens 字段（缺该字段时客户端只按自己的默认值截断）。
	MaxTokens *int `json:"max_tokens,omitempty"`

	// 思考档位（W3-32，迁移旧版 provider.ModelInfo 的 issue #96 能力）。
	//
	// Efforts 是上游目录**显式声明**的可选档位枚举（wire 值原样，如
	// ["none","low","medium","high","xhigh"]）。nil = 上游未声明 → 消费方
	// **不得自行编造**（与 Context 的「未知不声明」哲学一致）。
	// 空切片与 nil 语义相同（上游给了空表等同没声明）。
	//
	// 跨渠道唯一通用值只有 "off"（关思考）；其余枚举由渠道自定，见 CleanEfforts。
	Efforts []string `json:"efforts,omitempty"`
	// DefaultEffort 上游声明的默认档位；必须落在 Efforts 内，否则视为未声明（空）。
	DefaultEffort string `json:"default_effort,omitempty"`
	// CanDisableThinking 该模型思考能否真正关闭。三态：nil = 上游未声明；
	// false = **假关**（关掉照样思考照样计费，gemini-ext 实测 195 token）或不可关；
	// true = 确认可关。消费方据此把 "off" 解释成「请求了但可能无效」。
	CanDisableThinking *bool `json:"can_disable_thinking,omitempty"`

	// Pricing 模型倍率（W3-60 二轮对齐旧版费率页；随 models.list 目录一并上报）。
	// nil = 上游目录无计价信息 → 面板显 unknown，绝不臆造。详见 Pricing。
	Pricing *Pricing `json:"pricing,omitempty"`
}

// Pricing 模型倍率（旧版 dev provider.ModelPricing 的 ww3 形态，随目录逐模型上报）。
// 语义与旧版一致：Rate 是**相对计价倍数**（多为「每次请求消耗的积分/倍率」，如
// workbuddy 目录的 credits、lobsterai 的 multiplier），**不是 ¥/k 绝对单价**——
// 那类字段是 InputPrice/OutputPrice（多数渠道上游根本不提供，保持 nil）。
//
// Explicit 沿用旧版 ModelPricing 的口径：上游目录**缺倍率字段**（如 workbuddy 的
// auto 类模型根本没有 credits）时置 false，此时 Rate 无意义，消费方必须显 unknown、
// 不得当「免费」；nil/true = 来自上游显式字段（零值兼容：老实现未设视为 true）。
type Pricing struct {
	Rate     float64 `json:"rate"`               // 倍率值；Explicit=false 时无意义
	Note     string  `json:"note,omitempty"`     // 促销/标签文案（如「限时免费」，上游 badge 去色后的文本）
	Color    string  `json:"color,omitempty"`    // 上游 badge 附带颜色（形如 "#FF0000"），无则空
	Explicit *bool   `json:"explicit,omitempty"` // nil/true = 显式倍率；false = 缺字段，Rate 不可采信
}

// Priced 报告该倍率是否可采信（Explicit 为 nil 或 true）。
func (p *Pricing) Priced() bool { return p != nil && (p.Explicit == nil || *p.Explicit) }

// Free 报告上游是否明确标注免费（显式倍率且为 0）。
func (p *Pricing) Free() bool { return p.Priced() && p.Rate == 0 }

// CleanEfforts 规范化上游声明档位表：去空白、去重保序、丢空串；
// 全部无效时返回 nil（「上游没给合法列表就不编档」）。
// 与旧版 dev provider.CleanEfforts 同口径。
func CleanEfforts(raw []string) []string {
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, s := range raw {
		if s = strings.TrimSpace(s); s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// Capabilities2 模型能力标记（勿臆造：未探测就不置 true）。
type Capabilities2 struct {
	Tools     bool `json:"tools,omitempty"`
	Vision    bool `json:"vision,omitempty"`
	Reasoning bool `json:"reasoning,omitempty"`
}

// ResourceItem 额度/积分项（旧版 provider.ResourceItem 语义，IPC_CHAT §5 / AGENTS §7.3）。
type ResourceItem struct {
	Name     string   `json:"name"`
	Total    *float64 `json:"total,omitempty"`
	Used     *float64 `json:"used,omitempty"`
	Remain   *float64 `json:"remain,omitempty"`
	Unit     string   `json:"unit,omitempty"` // 空=credits；"token"
	Usable   bool     `json:"usable,omitempty"`
	InfoOnly bool     `json:"info_only,omitempty"`
	Key      string   `json:"key,omitempty"`       // 稳定 ID 供 stat 差分对账
	ExpireAt string   `json:"expire_at,omitempty"` // YYYY-MM-DD 墙钟日 或 RFC3339；空=未下发
}

// AccountInfo 账号视图（accounts.list）。
// Prefixes 是该账号可服务的模型命名空间前缀（workbuddy 系一插件双前缀 workbuddy/workbuddyai），
// core 据此在模型解析时把 `workbuddyai/gpt-5.5` 路由到正确的渠道/账号。
type AccountInfo struct {
	UID       string   `json:"uid"`
	Nickname  string   `json:"nickname,omitempty"`
	Status    string   `json:"status,omitempty"` // ok | cooling | disabled | session_dead
	LoginKind string   `json:"login_kind,omitempty"`
	ExpiresAt string   `json:"expires_at,omitempty"`
	ChannelID string   `json:"channel_id,omitempty"`
	Region    string   `json:"region,omitempty"`
	Credits   *float64 `json:"credits,omitempty"`
	Unit      string   `json:"unit,omitempty"`
	Prefixes  []string `json:"prefixes,omitempty"`
	// AuthFile 是凭据标识（<data>/auths/<auth_file>.json，无后缀）。
	// 它是账号在主程序与插件之间的唯一稳定标示（UID 可能跨区重名，见 PLUGIN_CLI §5.2）。
	AuthFile string `json:"auth_file,omitempty"`
}
