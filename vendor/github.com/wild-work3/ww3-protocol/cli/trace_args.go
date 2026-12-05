package cli

import (
	"fmt"
	"strings"
)

// parseTraceArgs 从参数里摘出调试级别开关并应用（W3-87）。
//
// 三种写法都要认，且**任意位置**都能出现：
//
//	--trace off|on|verbose   ← 现行写法（三级）
//	--trace                  ← 历史写法，视同 verbose（W3-59 语义）
//	--debug                  ← 历史写法（已弃用），视同 on（W3-84 语义）
//
// 值不合法时返回错误而不是静默退化成某个级别——「以为开了 verbose 结果只开了 on」
// 会让用户拿到一份缺报文的日志却以为够了。
func (a *App) parseTraceArgs(args []string) ([]string, error) {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--trace":
			if i+1 < len(args) {
				if lvl, ok := ParseTraceLevel(args[i+1]); ok {
					SetTraceLevel(lvl)
					i++
					continue
				}
				// 明确写了非开关值时必须报错；裸 --trace 保持旧版 verbose 语义。
				if !strings.HasPrefix(args[i+1], "-") {
					return nil, fmt.Errorf("无效的 --trace 级别 %q（应为 off/on/verbose）", args[i+1])
				}
			}
			SetTraceLevel(TraceVerbose)
		case "--debug":
			// 兼容位：只提升到 on，不降低已经是 verbose 的级别。
			if TraceLevelOf() < TraceOn {
				SetTraceLevel(TraceOn)
			}
		default:
			out = append(out, args[i])
		}
	}
	return out, nil
}
