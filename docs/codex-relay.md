# Codex 会话接力

`scripts/codex_relay.py` 在模型服务返回 `session_turn_limit_exceeded` 后，使用官方 `codex exec` 新建会话，读取交接内容继续同一任务。每次都有新的 thread/session ID，效果对应 `/new`；它不会向当前终端输入命令或切换当前 TUI。用 `/resume` 或 `codex resume <thread_id>` 查看新会话，ID 见 `status`。

需要 Linux、Python 3.10+、Git 和支持 `exec --json --output-schema` 的 Codex CLI。本机验证版本为 0.170.0。初始会话从 `$CODEX_HOME/state_5.sqlite`（默认 `~/.codex`）按明确 ID 定位；兼容当前 paginated 会话的 rollout 文件。后续 Codex 使用原模型、提供方、推理强度和可映射的权限设置，继续加载本机配置。

## 启动

在仓库外准备 UTF-8 的 `task.md` 和 `checkpoint.md`。任务文件应包含目标和验收条件；检查点记录已完成项、真实验证结果、现场路径和下一步。不要把凭据或会话记录放进仓库。

```bash
python3 scripts/codex_relay.py --state-dir /path/outside/repo/relay init \
  --thread SOURCE_THREAD_ID \
  --task-file /path/outside/repo/task.md \
  --checkpoint-file /path/outside/repo/checkpoint.md
python3 scripts/codex_relay.py --state-dir /path/outside/repo/relay run
```

`init` 的 `--after-turn` 选项允许当前轮正常结束后立即交接，用于把正在进行的工作转交给控制器。默认只在原会话明确报出上限错误后启动。初始化不会向模型发送请求。

`run` 是前台进程，可放在独立终端或通过 `nohup` 启动。它只在上一会话结束后接手；工作目录和分支固定，未提交改动会保留。每个工作区和状态目录均有排他锁。

## 接力与停止

每个受控会话按 JSON schema 返回 `continue`、`complete` 或 `blocked`。`continue` 会新开会话接续；`complete` 必须附带验证证据；`blocked` 保留原因并等待用户处理。正常回复、工具输出里提到上限错误不会触发错误重试。认证失败等其他错误停止运行；连续三个新会话在一分钟内立即报上限也停止，避免共享额度错误造成循环。

```bash
python3 scripts/codex_relay.py --state-dir /path/outside/repo/relay status
python3 scripts/codex_relay.py --state-dir /path/outside/repo/relay stop
```

`stop` 写入持久停止标志，结束守护及其启动的 Codex 子进程。它不终止接手前由用户开启的原会话。`status` 同时显示状态和控制器进程是否存活。任务结果见 `state.json`，每轮事件和错误见 `session-*/`，上下文见 `checkpoint.md`、`continuation.md`。这些文件默认权限为 0600，目录为 0700。

控制器异常退出、提交响应不明确或用户停止后，应先检查最后一个会话，再以新的状态目录初始化。脚本拒绝接管尚存活的子进程，或自动重发状态不明的任务。不要在受控工作区同时启动另一个写代码的会话。

## 验证

```bash
python3 -m unittest discover -s scripts -p test_codex_relay.py -v
```

测试使用临时 Git 仓库和模拟 Codex 子进程，覆盖上限接力、正常未完成接力、历史错误排除、部分写入、锁、停止、错误结果及现有改动保留。

2026-12-05：13 项自动化测试通过。使用真实 Codex CLI 0.170.0，从已有的上限错误会话启动只读验收；第一会话返回 `continue`，控制器自动启动第二会话并得到 `complete`，两个进程均退出 0。读取保存的会话元数据，确认两个 thread ID 和 session ID 均不同。这次真实验收验证了接续流程；运行中再次遇到上限的分支由模拟子进程测试覆盖。

官方接口：[非交互模式](https://developers.openai.com/codex/noninteractive)、[`/new` 与 `/resume`](https://developers.openai.com/codex/cli/slash-commands)。
