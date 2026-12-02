# ww3-zcode-ext

ww3 **智谱 ZCode（z.ai）** 渠道插件（`manifest.id = zcode`，命名空间前缀 ``zcode/`）。
认证范式及插件接口以独立的 [ww3-protocol 契约仓](https://github.com/wild-work3/ww3-protocol)为准（[AUTH_FLOW.md](https://github.com/wild-work3/ww3-protocol/blob/main/docs/AUTH_FLOW.md)、[PLUGIN_PROTOCOL.md](https://github.com/wild-work3/ww3-protocol/blob/main/docs/PLUGIN_PROTOCOL.md)）；本仓已 `go mod vendor` 内置协议依赖，克隆本仓即可离线构建。

| 项 | 值 |
|---|---|
| 插件 ID | `zcode` |
| 插槽 | `model`（声明 `chat.generate`；插件无 `kind` 分类，W3-71） |
| 命名空间前缀 | `zcode/` |
| 认证范式 | （见 manifest `auth.methods`） |
| 协议 | IPC 协议 v1（`protocol: {min:1, max:1}`） |
| 运行形态 | 一请求一进程（`execution.control = call`、`conversation = call`），不常驻 |

## 构建

本仓**独立可构建**，不依赖 ww3 主仓或工作区脚本：

```bash
bash build.sh                              # → dist/zcode-ext[.exe]（本机平台）
bash build.sh --zip                        # 另打 dist/zcode-<version>-<os>-<arch>.zip
bash build.sh --zip --target linux/arm64   # 交叉编译（CI 用；本地日常不需要）
```

包名带平台后缀是**强制约定**：同一个版本号为 6 个平台各发一个包，注册文件的 `versions[].file`
靠它区分。单一可执行文件在各平台的形态：Windows `.exe`（PE/COFF）、Linux 无扩展名（ELF）、
macOS 无扩展名（Mach-O）。

## 自测

### 契约符合性（conformance）

```bash
# 下载预编译的 ww3-conformance（无需 Go）
curl -L -o ww3-conformance.exe \
  https://github.com/wild-work3/ww3-conformance/releases/latest/download/ww3-conformance-windows-amd64.exe

# B 层：仓库自带 conformance.json，全部打本地 mock 上游，零真实请求
./ww3-conformance.exe --exe dist/zcode-ext.exe --descriptor conformance.json \
  --out conformance-report --json-summary conformance-summary.json --print-snippet
```

### CLI 自测

```bash
./dist/zcode-ext.exe manifest --out -
./dist/zcode-ext.exe ping --data ./data
```

## 数据目录

插件数据根由调用方（core）通过 `--data` 注入，缺省是 exe 所在目录：

```
<data>/auths/     凭据（与旧版 wild-work.exe 的 auths/ 格式可互换）
<data>/logs/      日志
<data>/stats/     插件自记流水（W3-58 由 stat 改名）
```

## 发布

打 tag 触发 `.github/workflows/release.yml`：

1. **6 平台矩阵构建**（`windows`/`linux`/`darwin` × `amd64`/`arm64`，全在 `ubuntu-latest` 上交叉编译）；
2. 汇总发 GitHub Release（`zcode-<ver>-<os>-<arch>.zip` + `.sha256`）；
3. 下载最新版 `ww3-conformance`，对本机平台二进制跑契约校验（B 层，全打 mock）；
4. 生成注册表条目（每个平台一条 `versions[]`）并以 PR 形式提到
   [`ww3-ext-registry`](https://github.com/wild-work3/ww3-ext-registry)。

构建/校验/提 PR **全部在 CI 完成**，本地不做交叉编译。
注册表只强制要求 `repo` / `version` / `file` / `sha256`；准入摘要属**可选**信息。

## 相关仓库与契约

以下仓库提供主程序、规范和可选服务，**本插件构建不依赖其他仓库或插件**：

- [主程序 wild-work3](https://github.com/wild-work3/wild-work3)：gateway / core 与官方样板插件。
- [协议契约 ww3-protocol](https://github.com/wild-work3/ww3-protocol)：语言无关契约与 Go 参考实现；本仓以 `require` 依赖 **v1.2.0** 并 `go mod vendor` 提交（克隆即可离线构建，W3-80）。
- [插件市场 ww3-ext-registry](https://github.com/wild-work3/ww3-ext-registry)：注册文件；也支持手动安装。
- [契约验证工具 ww3-conformance](https://github.com/wild-work3/ww3-conformance)：独立自检 CLI，是否在发布流程使用由插件仓决定。

- 插件协议：[`PLUGIN_PROTOCOL.md`](https://github.com/wild-work3/ww3-protocol/blob/main/docs/PLUGIN_PROTOCOL.md)
- 对话流式契约：[`IPC_CHAT.md`](https://github.com/wild-work3/ww3-protocol/blob/main/docs/IPC_CHAT.md)
- CLI 契约：[`PLUGIN_CLI.md`](https://github.com/wild-work3/ww3-protocol/blob/main/docs/PLUGIN_CLI.md)
- 登录范式：[`AUTH_FLOW.md`](https://github.com/wild-work3/ww3-protocol/blob/main/docs/AUTH_FLOW.md)

## 许可

MIT，见 [LICENSE](LICENSE)。
