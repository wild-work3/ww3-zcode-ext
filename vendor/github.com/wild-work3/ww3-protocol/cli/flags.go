// Package cli 的 flags.go 提供 ww3 各组件（gateway/core/渠道插件/拦截器插件）统一的命令行外壳（W3-21 定案）。
//
// 形态：
//
//	custom-api-ext.exe models --base-url https://... --api-key sk-...
//	custom-api-ext.exe call --data D:/plugins/custom-api
//
// 两条硬约定（见 protocol/docs/PLUGIN_CLI.md）：
//  1. 第一个位置参数是**裸命令名**（不带减号），不是 `-mode xxx`；
//  2. 开关一律写双短横线 `--data`，不提供单短横线简写。
//
// 为什么自己包一层而不是直接用 flag：需要在命令之间隔离开关（`--flow` 只属于
// `status` 命令），并且要让“传了本命令不认的开关”直接报错，而不是被静默忽略。
//
// 帮助（W3-57）：`--help` 必须是一份**人类可读的详细手册**，内容由外壳从已注册的
// 命令与开关里**自动聚合**出来（跨命令开关表、契约命令清单、示例、约定条目），
// 这样 22 个组件不必各写一份 README 也不会互相漂移。帮助与 `--version` 走 **stdout**
// （可重定向/分页），错误与「未知命令」提示走 **stderr**；`call` 的 --help
// 分支在碰协议之前就已返回，不违背「stdout 只输出协议消息」那条红线。
package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// ErrHelp 表示用户请求帮助或版本（调用方应直接 exit 0，不要当失败）。
var ErrHelp = errors.New("help")

// Command 是一个子命令。
type Command struct {
	Name     string   // 裸命令名
	Short    string   // 一行说明（出现在命令列表里）
	Doc      string   // 详细段落（`<exe> <cmd> --help` 里显示，可多行；可空）
	Examples []string // 手工示例命令；为空则用 exampleLine 从已注册开关合成
	FS       *flag.FlagSet
	app      *App
}

// App 是一个可执行文件的命令集。
type App struct {
	Name  string    // 可执行文件名（帮助里显示；实际以 os.Args[0] 基名为准，见 disp()）
	Short string    // 一行用途
	Def   string    // 缺省命令：argv 未给命令名时使用
	Out   io.Writer // 错误、诊断、日志 → stderr
	Help  io.Writer // 帮助与 --version → stdout（nil 时用 os.Stdout）
	cmds  []*Command
	ver   func() string // --version 输出行（未注册则不认这个开关）
}

// SetVersion 注册 `--version`：任意位置出现即把版本行打到 **stdout** 并结束（返回 ErrHelp，
// 调用方 exit 0）。
//
// 为什么做在外壳里：各 main 的开关都是按命令隔离的，`--version` 属于「不给命令名也要能查」
// 的全局信息，写进 serve 的 FlagSet 就变成 `serve --version` 这种别扭形态。
// 插件侧一律用 SetManifestVersion 从自己的 manifest 取身份，不必手抄版本串。
func (a *App) SetVersion(fn func() string) { a.ver = fn }

// SetManifestVersion 用插件自身的 manifest 元数据注册 --version（W3-57）。
// 壳包保持零业务依赖，故只收基本字段，由各 main 从 channel/hook.Manifest() 拆开传入。
func (a *App) SetManifestVersion(id, version string, pmin, pmax int) {
	a.SetVersion(func() string {
		return fmt.Sprintf("%s %s｜IPC 协议 %d-%d", id, version, pmin, pmax)
	})
}

// NewApp 创建命令集；def 为缺省命令名（通常为协议本体 "call"）。
func NewApp(name, short, def string) *App {
	return &App{Name: name, Short: short, Def: def, Out: os.Stderr}
}

// Cmd 声明一个子命令并返回它（后续用 c.Str/c.Int 注册开关）。
func (a *App) Cmd(name, short string) *Command {
	c := &Command{Name: name, Short: short, app: a}
	c.FS = flag.NewFlagSet(name, flag.ContinueOnError)
	c.FS.SetOutput(a.Out)
	// 开关一律双短横线（W3-21）：flag 包默认用单短横线渲染 help，这里改掉，
	// 否则文档说 --data、帮助里写 -data，内部调用方照帮助写就会两端不一致。
	// 输出流在调用时才解析（Help→stdout / Out→stderr），便于测试替换与命令级帮助复用。
	c.FS.Usage = func() { a.cmdUsage(c) }
	a.cmds = append(a.cmds, c)
	return c
}

// Str 注册一个字符串开关（调用时必须写 --name value）。
func (c *Command) Str(name, def, usage string) *string {
	return c.FS.String(name, def, usage)
}

// Int 注册一个整数开关。
func (c *Command) Int(name string, def int, usage string) *int {
	return c.FS.Int(name, def, usage)
}

// Bool 注册一个布尔开关（`--name` 即 true）。
func (c *Command) Bool(name string, def bool, usage string) *bool {
	return c.FS.Bool(name, def, usage)
}

// listValue 让同一个开关可以**重复出现**，按给出顺序累积成切片（W3-30 的 `--ref`）。
// 刻意不做逗号切分：data URI 与部分预签名 URL 本身合法含逗号（`base64,iVBOR…`），切分会拆坏值。
type listValue struct{ dst *[]string }

func (l listValue) String() string     { return strings.Join(*l.dst, ", ") }
func (l listValue) Set(v string) error { *l.dst = append(*l.dst, v); return nil }

// StrList 注册一个可重复的字符串开关：`--ref a.png --ref b.jpg` → ["a.png","b.jpg"]。
// 返回切片指针供调用方读取；一次都没给时为空切片（非 nil）。
func (c *Command) StrList(name, usage string) *[]string {
	dst := new([]string)
	c.FS.Var(listValue{dst}, name, usage)
	return dst
}

// Commands 返回已声明的命令（按注册序）。
func (a *App) Commands() []*Command { return a.cmds }

func (a *App) errW() io.Writer {
	if a.Out == nil {
		return os.Stderr
	}
	return a.Out
}

func (a *App) helpW() io.Writer {
	if a.Help == nil {
		return os.Stdout
	}
	return a.Help
}

// disp 是帮助里显示的程序名：优先用真实调用的文件名（去扩展名），这样
// `chatglm-cli.exe --help` 与 `glm-ext.exe --help` 头部写的是用户敲的那个名字，
// 而不是各仓 NewApp 里手写的字符串（W3-57 D6：曾出现 glm2cli/chatgpt 与实际 exe 不一致）。
func (a *App) disp() string {
	if len(os.Args) > 0 {
		if base := filepath.Base(os.Args[0]); base != "" && base != "." && base != string(filepath.Separator) {
			if e := strings.ToLower(filepath.Ext(base)); e == ".exe" || e == ".cmd" || e == ".bat" {
				base = base[:len(base)-len(e)]
			}
			if base != "" && !strings.HasPrefix(base, "-") {
				return base
			}
		}
	}
	return a.Name
}

// flagRow 是跨命令聚合出的一行开关说明。
type flagRow struct {
	name string
	uses []string // 各命令给出的 usage 文案（去重后拼接）
	cmds []string // 接受该开关的命令（含缺省命令标记）
}

// flagRows 扫描全部命令的 FlagSet，按开关名聚合成跨命令开关表。
// 目的：让顶层 `--help` 一份表就讲清所有开关的适用面，各组件不必手写第二份文档。
func (a *App) flagRows() []flagRow {
	idx := map[string]*flagRow{}
	var order []string
	for _, c := range a.cmds {
		c.FS.VisitAll(func(f *flag.Flag) {
			r := idx[f.Name]
			if r == nil {
				r = &flagRow{name: f.Name}
				idx[f.Name] = r
				order = append(order, f.Name)
			}
			if f.Usage != "" && !contains(r.uses, f.Usage) {
				r.uses = append(r.uses, f.Usage)
			}
			r.cmds = append(r.cmds, c.Name)
		})
	}
	rows := make([]flagRow, 0, len(order))
	for _, n := range order { // VisitAll 已按名字排序，order 即字典序
		rows = append(rows, *idx[n])
	}
	return rows
}

// contractCmds 是 PLUGIN_CLI §2 规定必须实现的命令（W3-65：`stdio` 已删除，4→3）。
var contractCmds = []string{"call", "manifest", "ping"}

// cmdDocDefault 是外壳内置的契约命令说明：这几条命令语义由契约冻结，各插件重复描述
// 只会漂移，故由外壳统一补（W3-57 D3：`call` 的「业务参数走 stdin」以前无处可见）。
func cmdDocDefault(name string) (doc string, notes []string) {
	switch name {
	case "call":
		return "一次性协议形态：stdin 读**一帧** invoke，stdout 输出该请求的事件流与一帧 result 后退出。core 一律用这个形态调用插件。",
			[]string{
				"业务参数一律来自 stdin invoke 帧的 `params`；本命令只认 `--data`，不接受任何业务开关（PLUGIN_CLI §3）。",
				"invoke 帧骨架：{\"v\":1,\"id\":\"<请求ID>\",\"op\":\"invoke\",\"method\":\"<方法名>\",\"params\":{…}}",
				"stdout 只输出协议帧；日志走 stderr 与 `<data>/logs/`。",
			}
	case "manifest":
		return "输出插件 manifest（身份/版本/协议区间/能力/执行形态），`--out` 指定落盘文件；打包插件目录与注册表登记都取这份输出。", nil
	case "ping":
		return "控制面连通性自检：spawn 自身走真实 IPC 调 ping（无 CLI 捷径），用于分层联调的第一环。", nil
	}
	return "", nil
}

// Usage 打印整个命令集帮助（走 stdout）。
func (a *App) Usage() {
	w, n := a.helpW(), a.disp()
	fmt.Fprintf(w, "%s —— %s\n", n, a.Short)
	if a.ver != nil {
		fmt.Fprintf(w, "版本：%s\n", a.ver())
	}
	fmt.Fprintf(w, "\n用法：%s <command> [--switch value ...]\n", n)

	fmt.Fprintf(w, "\n命令：\n")
	for _, c := range a.cmds {
		mark := " "
		if c.Name == a.Def {
			mark = "*"
		}
		fmt.Fprintf(w, " %s %-12s %s\n", mark, c.Name, c.Short)
	}
	fmt.Fprintf(w, "\n（* 为缺省命令：不给命令名时使用；`%s <command> --help` 看某条命令的全部开关）\n", n)

	// 契约命令清单：缺哪条一眼就能看出；可选的 systemone/images 不属于本表（D7 暂缓）。
	// 一条都没注册则整段略过：gateway/core 不是插件，PLUGIN_CLI §2 对它们不适用，
	// 写「缺少 call manifest ping」只会误导（W3-57）。
	var have, miss []string
	for _, m := range contractCmds {
		if a.find(m) != nil {
			have = append(have, m)
		} else {
			miss = append(miss, m)
		}
	}
	if len(have) > 0 {
		fmt.Fprintf(w, "\n契约命令（PLUGIN_CLI §2）：%s", strings.Join(have, " "))
		if len(miss) > 0 {
			fmt.Fprintf(w, "；**缺少 %s**", strings.Join(miss, " "))
		}
		fmt.Fprintf(w, "，其余为本程序自定义命令\n")
	}

	if rows := a.flagRows(); len(rows) > 0 {
		fmt.Fprintf(w, "\n开关（汇总全部命令，括号内为接受该开关的命令）：\n")
		for _, r := range rows {
			use := strings.Join(r.uses, "；")
			fmt.Fprintf(w, "  --%-*s %s\n", 16, r.name, wrapHead(use, 46))
			fmt.Fprintf(w, "     %s\n", cmdList(r.cmds))
		}
	}

	fmt.Fprintf(w, "\n约定：\n")
	fmt.Fprintf(w, "· 开关一律双短横线（`--data`），无单短横线简写；本命令不认的开关、多余位置参数一律直接报错。\n")
	fmt.Fprintf(w, "· 取值优先级：命令行开关 > WW3_* 环境变量（--help 里标注的 $WW3_*）> 内置默认值；CLI/env 覆盖不落盘。\n")
	if a.find("call") != nil {
		fmt.Fprintf(w, "· 数据目录：`--data` > $WW3_DATA > 本程序所在目录（绝不回退当前工作目录）；其下固定子目录 auths/ logs/ stats/。\n")
		fmt.Fprintf(w, "· stdout 只输出协议帧或命令正文；日志、汇总行、诊断一律走 stderr 与 <data>/logs/（每行 fsync）。\n")
		fmt.Fprintf(w, "· 凭据只由插件读写 <data>/auths/，绝不经 IPC 或命令行传递；日志落盘前一律脱敏。\n")
	}
	fmt.Fprintf(w, "· 帮助：`--help` / `-h` / `help`（也可 `%s help <command>`）；输出走 stdout 可重定向。\n", n)
	fmt.Fprintf(w, "· 调试：`--trace off|on|verbose`（缺省 off）。on 只提日志级别（可以长期开，不含凭据与正文）；verbose 再加完整报文落盘（含明文凭据，仅临时排障）。任意位置可用，全链透传。\n")
	if a.ver != nil {
		fmt.Fprintf(w, "· 版本：`--version` 在任意位置可用（含不给命令名）。\n")
	}
	fmt.Fprintf(w, "· 退出码：0 成功（含 --help/--version）；2 用法错误（未知命令、未知开关、多余位置参数）；其余由各命令自行定义。\n")

	fmt.Fprintf(w, "\n示例：\n")
	fmt.Fprintf(w, "  %s --help\n", n)
	for _, m := range contractCmds {
		if c := a.find(m); c != nil {
			fmt.Fprintf(w, "  %s\n", c.exampleLine(n))
		}
	}
	if c := a.find(a.Def); c != nil && !isContract(c.Name) {
		fmt.Fprintf(w, "  %s\n", c.exampleLine(n))
	}
}

// cmdUsage 打印单条命令的详细帮助（走 stdout）。
func (a *App) cmdUsage(c *Command) {
	w, n := a.helpW(), a.disp()
	fmt.Fprintf(w, "用法：%s %s [选项]\n\n", n, c.Name)
	if s := strings.TrimSpace(c.Short); s != "" {
		fmt.Fprintf(w, "%s\n", s)
	}
	doc, notes := cmdDocDefault(c.Name)
	if c.Doc != "" {
		doc = c.Doc
	}
	if doc != "" {
		fmt.Fprintf(w, "\n说明：%s\n", doc)
	}

	var rows []flagRow
	c.FS.VisitAll(func(f *flag.Flag) { rows = append(rows, flagRow{name: f.Name, uses: []string{f.Usage}}) })
	if len(rows) > 0 {
		fmt.Fprintf(w, "\n选项：\n")
		for _, r := range rows {
			f := c.FS.Lookup(r.name)
			switch f.Value.(type) {
			case listValue:
				fmt.Fprintf(w, "  --%-*s %s（可重复传，按给出顺序累积）\n", 16, r.name, r.uses[0])
			default:
				if f.DefValue != "" && f.DefValue != "false" && f.DefValue != "0" {
					fmt.Fprintf(w, "  --%-*s %s（默认 %q）\n", 16, r.name, r.uses[0], f.DefValue)
					continue
				}
				fmt.Fprintf(w, "  --%-*s %s\n", 16, r.name, r.uses[0])
			}
		}
	} else {
		fmt.Fprintf(w, "\n选项：无\n")
	}

	fmt.Fprintf(w, "\n示例：\n")
	if len(c.Examples) > 0 {
		for _, e := range c.Examples {
			fmt.Fprintf(w, "  %s\n", e)
		}
	} else {
		fmt.Fprintf(w, "  %s\n", c.exampleLine(n))
	}
	if len(notes) > 0 {
		fmt.Fprintf(w, "\n注意：\n")
		for _, s := range notes {
			fmt.Fprintf(w, "· %s\n", s)
		}
	}
}

// exampleLine 合成一条示例命令行：带上本命令里「无默认值」的开关（至多 3 个）作为必填提示位。
func (c *Command) exampleLine(n string) string {
	parts := []string{n, c.Name}
	if c.Name == "call" {
		// 输入是 stdin 一帧 invoke，示例必须把管道写出来才有指导意义
		if d := c.FS.Lookup("data"); d != nil {
			return fmt.Sprintf(`echo '{"v":1,"id":"1","op":"invoke","method":"ping","params":{}}' | %s %s --data <数据目录>`, n, c.Name)
		}
		return fmt.Sprintf(`echo '{"v":1,"id":"1","op":"invoke","method":"ping","params":{}}' | %s %s`, n, c.Name)
	}
	used := 0
	c.FS.VisitAll(func(f *flag.Flag) {
		if used >= 3 {
			return
		}
		if f.DefValue == "false" || f.DefValue == "true" {
			parts = append(parts, "--"+f.Name)
			used++
			return
		}
		if f.DefValue != "" {
			return
		}
		if _, ok := f.Value.(listValue); ok {
			parts = append(parts, "--"+f.Name, "<值>", "--"+f.Name, "<值>")
			used++
			return
		}
		parts = append(parts, "--"+f.Name, "<值>")
		used++
	})
	return strings.Join(parts, " ")
}

// Parse 解析 argv（不含程序名）。
//
// 无可识别的命令时用 Def；命令名后的一切交给该命令自己的 FlagSet。
// `--help` / `-h` / `help` / 无参数且 Def 为空 → 返回 ErrHelp。
func (a *App) Parse(args []string) (*Command, error) {
	if len(args) == 0 {
		if a.Def == "" {
			a.Usage()
			return nil, ErrHelp
		}
		return a.findRun(a.Def)
	}
	switch args[0] {
	case "--help", "-h", "help":
		if len(args) > 1 { // `help <command>` 直接给该命令的手册
			if c := a.find(args[1]); c != nil {
				a.cmdUsage(c)
				return nil, ErrHelp
			}
		}
		a.Usage()
		return nil, ErrHelp
	}
	// `--trace off|on|verbose` 是**全组件通用调试级别**（W3-59 → W3-87 三级化）：任意位置出现
	// 即生效，并通过 WW3_TRACE 环境变量向子进程传播，因此 gateway 打开后 core 与所有渠道/
	// 拦截器插件都会跟着开。它不写进各命令的 FlagSet（否则每个命令都要重复注册，且
	// `x.exe --trace` 这种不带命令名的写法会落到缺省命令解析里）。
	//
	// 历史写法仍被接受（不静默失效，见 trace.go 文件头）：裸 `--trace` = verbose，
	// `--debug` = on。但它们已弃用，帮助与文档不再列出。
	args, err := a.parseTraceArgs(args)
	if err != nil {
		return nil, err
	}
	if len(args) == 0 { // 只给了调试开关：落到缺省命令
		if a.Def == "" {
			a.Usage()
			return nil, ErrHelp
		}
		return a.findRun(a.Def)
	}
	// --version 不看命令：`wild-work3 --version` 与 `wild-work3 serve --version` 都要能查
	if a.ver != nil {
		for _, s := range args {
			if s == "--version" {
				fmt.Fprintln(a.helpW(), a.ver())
				return nil, ErrHelp
			}
		}
	}
	// 第一个位置参数是命令名；以 "-" 开头说明没给命令名（用缺省命令）。
	name := args[0]
	rest := args[1:]
	if strings.HasPrefix(name, "-") {
		if a.Def == "" {
			a.Usage()
			return nil, fmt.Errorf("缺少命令名")
		}
		name, rest = a.Def, args
	}
	c, err := a.findRun(name)
	if err != nil {
		return nil, err
	}
	c.FS.SetOutput(a.errW()) // 解析错误走 stderr，帮助走 stdout（两者在 Cmd() 之后可能被子命令改过）
	if err := c.FS.Parse(rest); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil, ErrHelp
		}
		return nil, err
	}
	if c.FS.NArg() > 0 {
		return nil, fmt.Errorf("命令 %s 不接受位置参数，多余: %v", name, c.FS.Args())
	}
	return c, nil
}

// findRun 按名字解析到已注册命令（走 Parse 路径，命令名后可带 --help/未知开关）。
func (a *App) findRun(name string) (*Command, error) {
	c := a.find(name)
	if c == nil {
		fmt.Fprintf(a.errW(), "未知命令: %s\n\n", name)
		a.Usage()
		return nil, fmt.Errorf("未知命令: %s", name)
	}
	return c, nil
}

// find 返回命令，未注册返回 nil（内部用于帮助渲染，不打印错误）。
func (a *App) find(name string) *Command {
	for _, c := range a.cmds {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func isContract(name string) bool { return contains(contractCmds, name) }

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// cmdList 渲染「(call, manifest, …)」，超过 6 个折叠成「… +N 个命令」。
func cmdList(cmds []string) string {
	if len(cmds) == 0 {
		return "(无)"
	}
	if len(cmds) <= 6 {
		return "(" + strings.Join(cmds, ", ") + ")"
	}
	return "(" + strings.Join(cmds[:5], ", ") + fmt.Sprintf(", … +%d 个命令)", len(cmds)-5)
}

// wrapHead 保留说明文案首行并把后续行缩进对齐，避免多行 usage 把表格冲乱。
func wrapHead(s string, width int) string {
	s = strings.ReplaceAll(s, "\r", "")
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	rs := []rune(s)
	if len(rs) > width {
		return string(rs[:width]) + "…"
	}
	return s
}

// Name 返回所选命令名（便于 switch）。
func (c *Command) CmdName() string { return c.Name }

// ConfigArg 解析 --config 的取值：以 "@" 开头则读该文件内容，否则原样返回。
//
// 目的：渠道配置里常有长 JSON（headers、schema），命令行里内联很难看；
// `--config @cfg.json` 让脚本可读。
func ConfigArg(v string) string {
	if !strings.HasPrefix(v, "@") {
		return v
	}
	b, err := os.ReadFile(strings.TrimPrefix(v, "@"))
	if err != nil {
		return v // 读不到就按原样返回，让上层 JSON 解析报出可读错误
	}
	return string(b)
}
