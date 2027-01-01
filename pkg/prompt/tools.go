package prompt

import (
	"fmt"
	"slices"
	"strings"

	"github.com/VaalaCat/openvaala/pkg/defs"
)

// 内置协作工具和工作区工具给模型看的用途说明。
const (
	SendMessageDescription = "向后代、直接父 Agent 或兄弟 Agent 发送任务、补充要求或信息；重开对话后，发到原 SessionID 会先续跑其未完成轮次。" +
		"normal 安排新 Turn，忙碌时排队；steer 补充活动 Turn，在下一次模型请求前读入，无可接收 Turn 时自动按 normal 安排。" +
		"进度汇报、提问和对当前任务的补充要求应显式设置 mode: \"steer\"；独立的后续任务用 normal。" +
		"返回 accepted 只表示已接收；steer 不会中断正在执行的模型或工具，需要中断时使用 interrupt_agent。" +
		"中断、model 和 reasoning_effort 只对后代有效，模型可选值见 spawn_agent 的 model 列表。"
	InterruptAgentDescription = "请求取消指定后代当前正在执行的 Turn。" +
		"返回 cancel_requested 和选定的 turn_id，或无活动 Turn 时返回 no_active_turn；不等待取消完成。" +
		"排队输入和它的子任务继续运行；可通过 wait_agent 或 list_agents 查看后续结果与状态。"
	ListAgentsDescription = "列出你的后代和兄弟（同一父 Agent 下的其他子 Agent）。默认查询当前工作目录最近 24 小时内更新的非后台会话，最多 20 条。agents 中每项的 session 保存身份与父子关系，status 保存活动 Turn、排队数量和最近 Turn 状态，" +
		"usage 是已保存 Turn 的累计 token 用量，context_window 是该 Session 所选模型的上下文窗口。" +
		"使用 session.id 选择通信目标，只有后代可以中断；这是查询时的工作快照，不等待任务完成、不领取结果正文，也不启动历史任务。要等子 Agent 的消息或结果，用 wait_agent。"
	ListExecutorsDescription = "无参数时只查询当前在线的全部 Executor（含服务端与已连接客户端），返回默认标记、说明、工作目录和可用工具名，不影响前缀缓存。" +
		"传入 refresh_tools: true 会在下一次模型请求前重建工具表，导致前缀缓存失效。仅在当前 Turn 确实需要立刻调用新上线的工具时使用，不要高频调用。"
	ReadSessionHistoryDescription = "需要子任务的详细执行过程时，读取指定后代在 fork 之后自身已保存的消息、工具调用与结果。" +
		"从最新内容向更早历史分页，每页 Items 按时间正序返回；使用非零 next_cursor 继续，为 0 时结束。" +
		"返回资料省略加密推理、provider RawJSON 和图片 base64；查询不启动执行，也不影响结果通知。"
	WaitAgentDescription = "暂停当前工作，直到收到补充消息、子任务结果通知或超时。" +
		"返回 reason：user_steer、subagent_result、agent_message 或 timeout（同时存在时按此顺序），from 为发送消息的 Agent SessionID，text 为子任务最终正文。" +
		"可选 wait_for: \"subagent_result\" 优先返回已有未读补充；没有未读补充且没有运行中的后代时立即返回 no_running_subagents，可用 list_agents 查看状态。" +
		"结果带 messages 时，里面是已经交给你的消息，之后不会再送达。等子 Agent 的进度或结果时，优先用 wait_agent，不需要反复调用 list_agents 或 read_session_history 查询。" +
		"要回复某个子 Agent，把它消息里的 from 填进 send_message 的 session_id。省略参数默认等待 30 秒，超时不会取消子任务。"
	BashDescription = "在工作区后台启动一条 Bash 命令（省略 cwd 时在工作区根目录运行），最多等 wait_seconds 秒后返回 command_id、status 和从头开始的第一页输出（stdout、stderr 合并）。" +
		"wait_seconds 到期时命令不会停，status 为 running、exit_code 为 null，命令继续在后台运行；之后用 read_command_output 带上 next_cursor 续读，用 stop_command 停止。" +
		"命令结束后 status 为 exited 并给出 exit_code，退出码非 0 不算工具出错；无法确认命令结果时 status 为 failed，原因在 error。" +
		"timeout_seconds 从启动起计，到期停止命令，0 表示不限。" +
		"interactive 使用 PTY，之后可以用 write_stdin 输入。命令跨轮次保留，被中断后没拿到 command_id 时用 list_commands 找回。"
	ReadCommandOutputDescription = "读取 bash 启动的命令从 cursor 起的一页输出（最多 64 KiB）和命令当前的 status、exit_code。" +
		"已有输出时立即返回，否则最多等 wait_seconds 秒，直到有新输出或命令结束。读取不取走内容，同一个 cursor 可以重读；" +
		"用结果的 next_cursor 续读，has_more 为 true 表示还有已产生的输出没读完。每条命令只保留最后 1 MiB 输出，cursor 处的内容已被丢弃时从最早保留的位置读并标 truncated。"
	WriteStdinDescription = "把 chars 原样写进以 interactive=true 启动的命令的终端，不会自动加换行，需要回车时自己带上 \\n；普通命令的 stdin 是空的，不能写入。" +
		"返回实际写入的字节数，只写入一部分时不会自动重发。写入后用 read_command_output 查看命令的回显和输出。"
	StopCommandDescription = "终止 bash 启动的命令及其派生的整个进程组（不是发送 Ctrl-C），等到确认停止后返回最终 status、exit_code 和 stop_reason。" +
		"没能确认停止时返回错误，命令可能仍在运行，可以再试。"
	ListCommandsDescription = "按启动先后列出本 Session 在所选 Executor 上启动的命令，含 command_id、命令、工作目录、status 和 exit_code；" +
		"用来找回没拿到或忘记的 command_id。"
	ReadFileDescription = "按行读取 UTF-8 文本文件：offset 是从 1 开始的起始行号（默认 1），limit 是最多读取的行数（默认 200，最多 2000）。" +
		"content 中每行以“行号: ”开头，该前缀不属于原文件；相对路径以工作区为基准，也可使用绝对路径。" +
		"每页正文最多 64 KiB，按完整行返回；字节数超限时标 truncated，使用 next_offset 行号续读，eof 表示已到文件末尾。单行过长时报错，可用 bash 查看。" +
		"PNG、JPEG、GIF、WebP 图片会直接作为图片交给你查看，此时 offset、limit 不起作用。"
	ApplyPatchDescription = `用补丁新增、按上下文更新或删除工作目录内的普通文件（不支持重命名和覆盖已有文件）；修改已有文件前先用 read_file 读取。
path 须相对工作区根目录，格式必须严格如下：
*** Begin Patch
*** Add File: path/to/new.txt
+新增行（空文件可无正文）
*** Update File: path/to/file.txt
@@
 未修改的上下文行（前缀空格）
-旧行
+新行
*** Delete File: path/to/old.txt
*** End Patch
每段更新以 @@ 开头，每行必须以空格、- 或 + 开头（空行写单个空格），至少包含一行上下文或删除行。返回实际修改的路径；若只应用了一部分，按返回的错误和已改路径决定后续操作。`
	EditFileDescription = `对工作目录内已有的普通文件做局部文本替换（修改前先用 read_file 读取）；新建文件或整文件重写请用 write_file。
edits 按顺序在内存中依次应用，全部校验通过后一次性写盘，任一项失败则不修改文件。
每项 old_text 须包含足够上下文以唯一匹配；若要把相同的 old_text 全部替换，设 replace_all: true。
若某项报未找到或命中多处，先用 read_file 核对最新内容再补充上下文重试。`
	WriteFileDescription = `在工作目录内新建普通文件，或整文件覆写已有普通文件；缺失的父目录会自动创建。
修改已有文件的局部内容优先用 edit_file，不要整文件重写；覆写已有文件前先用 read_file 确认内容。`
	CopyFileDescription = "在本机、SSH 或反向 envd Executor 之间复制一个普通文件，支持二进制文件，内容不进入对话。" +
		"用 source_executor 指定来源；由工具的 executor 选择目标。目标必须在目标工作区内，缺失的父目录会自动创建。" +
		"默认不覆盖已有文件；要复制目录请先打包。此调用等待复制完成，中断本轮可取消。"
	GlobDescription = "按通配符列出工作区里的文件路径，不读文件内容：pattern 相对 path，例如 **/*.go、src/**/test_*.py；path 省略时从工作区根目录开始。" +
		"跳过 .git 和以 . 开头的文件、目录；在 git 仓库里还跳过 .gitignore 忽略的文件。结果按路径排序，最多 limit 条（默认 100，最多 1000），超出时 truncated 为 true。"
	GrepDescription = "用正则逐行搜索文件内容，返回 path、line（从 1 开始）和这一行的文本（超过 500 个字符截断）。" +
		"pattern 只用 rg 和 POSIX 扩展正则共有的写法：\\d、\\w、\\s 和它们的大写会自动换成等价的字符类；不支持 (?i) 这类内联标记，忽略大小写用 ignore_case。" +
		"glob 只搜路径匹配的文件，例如 *.go。跳过二进制文件，其余跳过规则同 glob。结果按路径和行号排序，最多 limit 条（默认 100，最多 1000）。"
)

// FormatCodeExecDescription 生成 code_exec 的说明，附上本轮配置的 MCP server。
func FormatCodeExecDescription(serverIDs []string) string {
	// 1. 写入脚本用法及配置的 MCP server 名单。
	description := `执行一段 JavaScript，在脚本里组合调用多个工具，只有输出会返回给你。
适合连续调多个工具、过滤大量结果、使用 MCP 工具。只调一次内置工具时，直接调用那个工具。

用 tools 查找和调用工具，参数与直接调用相同：
- await tools.search("关键词")：查找工具，返回名称、描述和参数定义
- await tools.<工具名>({…})：调用工具，失败会抛异常；互不依赖的调用用 Promise.all
- 用 return 或 console.log 输出结果

MCP 工具不在你的工具列表里，第一次使用前先 search。查不到时，可能是 server 还没连上，用 list_executors 查看状态。`
	if len(serverIDs) > 0 {
		description += "\n已配置的 MCP server：" + strings.Join(serverIDs, "、")
	}
	return description + `

脚本里没有文件和网络接口，读写文件、执行命令都通过 tools。read_file 的正文带行号，要原文用 tools.bash 执行 cat。
中间结果可以写到 openvaala 环境的 /workspace，对话关闭后会清空。
在 openvaala 环境的 bash 里可以用命令做同样的事：tools search 关键词、tools <工具名> '<JSON>'。`
}

// FormatSpawnAgentDescription 生成 spawn_agent 的说明，附上可选的 Agent 和模型列表。
func FormatSpawnAgentDescription(agents []AgentEntry, models []*defs.ModelDefinition) string {
	// 1. 写入怎么交代任务、继承历史和结果怎么通知。
	var description strings.Builder
	description.WriteString("将可独立执行的工作委派给一个直接子 Agent，子任务可以并行运行。" +
		"message 应提供目标、必要材料和预期交付物；默认不继承历史，需要时明确设置 fork_turns。" +
		"返回 session_id 和 input_item_id 表示首个任务已接收。默认在每轮结束时回报，只有兄弟来信的轮次不回报。notify_on_finish=false 关闭自动回报。" +
		"需要等待子任务结果时使用 wait_agent，可读取最终正文。")
	// 2. 按名字排序列出 Agent 和用途说明。
	description.WriteString("可选 agent_name（省略时与当前 Agent 相同）：")
	for _, definition := range slices.SortedFunc(slices.Values(agents), func(a, b AgentEntry) int {
		return strings.Compare(a.Name, b.Name)
	}) {
		description.WriteString("\n- " + definition.Name)
		if definition.Description != "" {
			description.WriteString("：" + definition.Description)
		}
	}
	// 3. 按模型引用排序列出窗口、可选的推理强度和用途说明。
	description.WriteString("\n可选 model（省略时同一 Agent 继承你当前的模型，不同 Agent 使用它的默认模型）：")
	for _, model := range slices.SortedFunc(slices.Values(models), func(a, b *defs.ModelDefinition) int {
		return strings.Compare(a.Ref.String(), b.Ref.String())
	}) {
		fmt.Fprintf(&description, "\n- %s（%s）：窗口 %d", model.Ref, model.DisplayName, model.ContextWindow)
		if len(model.ReasoningEfforts) > 0 {
			fmt.Fprintf(&description, "，reasoning_effort 可选 %s，默认 %s", strings.Join(model.ReasoningEfforts, "|"), model.DefaultReasoningEffort)
		}
		if model.Description != "" {
			description.WriteString("；" + model.Description)
		}
	}
	return description.String()
}

// FormatExecutorParameterDescription 生成工具 executor 参数的说明，写明默认 Executor。
func FormatExecutorParameterDescription(defaultExecutorID string) string {
	// 1. 指向系统提示里的 Executor 列表，写上省略时用的 Executor。
	return "执行此调用的 Executor，见系统提示 <openvaala-executors>；省略时使用 " + defaultExecutorID
}

// FormatRequiredExecutorParameterDescription 生成必须指定 Executor 时的参数说明。
func FormatRequiredExecutorParameterDescription() string {
	// 1. 说明必须指定的原因，并提示如何确认目标 Executor。
	return "必填，执行此调用的 Executor，见系统提示 <openvaala-executors> 或用 list_executors 查询；默认 Executor 不提供此工具，必须显式指定，不确定目标时先向用户确认"
}
