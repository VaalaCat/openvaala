package cat.vaala.openvaala

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import cat.vaala.openvaala.client.ViewItem
import cat.vaala.openvaala.protocol.ContextUsage
import cat.vaala.openvaala.protocol.ContextUsageSource
import cat.vaala.openvaala.protocol.Item
import cat.vaala.openvaala.protocol.Session
import cat.vaala.openvaala.protocol.SessionRuntimeInfo
import cat.vaala.openvaala.protocol.SessionState
import cat.vaala.openvaala.protocol.TokenUsage
import cat.vaala.openvaala.protocol.ToolCall
import cat.vaala.openvaala.protocol.ToolCallStatus
import cat.vaala.openvaala.protocol.ToolError
import cat.vaala.openvaala.protocol.ToolResult
import cat.vaala.openvaala.tools.ToolCard
import cat.vaala.openvaala.tools.ToolKind
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonPrimitive
import cat.vaala.openvaala.protocol.RuntimeJson
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class ToolCardTest {
    @get:Rule
    val composeRule = createAndroidComposeRule<TestHostActivity>()

    private data class ToolSample(
        val name: String,
        val args: String,
        val resultJson: String?,
        val error: String? = null,
        val isStreaming: Boolean = false,
        val isTurnRunning: Boolean = false,
        val status: ToolCallStatus = ToolCallStatus.Ready,
    )

    private val noopActions = object : TimelineActions {
        override fun copy(text: String) {}
        override fun openImages(images: List<ImageSource>, index: Int) {}
        override fun openSession(id: String) {}
        override fun rewind(beforeTurnId: String) {}
        override fun fork(itemId: String, crossAgent: Boolean) {}
        override fun loadEarlier() {}
    }

    private val sampleSessions = mapOf(
        "worker-1" to SessionRuntimeInfo(
            session = Session(
                id = "worker-1",
                conversationID = "conv-1",
                agentName = "default",
                taskName = "接口检查",
                parentSessionID = "root",
            ),
            state = SessionState.Idle,
            context = ContextUsage(128_000L, 12_000L, ContextUsageSource.Estimated),
            usage = TokenUsage(1_200L, 300L, 0L, 0L, 0L),
        ),
    )

    private val commandSamples = listOf(
        ToolSample("bash", """{"command":"./gradlew :app:assembleDebug","cwd":"/workspace/demo"}""", """{"command_id":"build","status":"exited","exit_code":0,"output":"BUILD SUCCESSFUL in 3s"}"""),
        ToolSample("read_command_output", """{"command_id":"build"}""", """{"command_id":"build","status":"exited","exit_code":0,"output":"All tests passed."}"""),
        ToolSample("write_stdin", """{"command_id":"build","chars":"yes\n"}""", """{"status":"running","written_bytes":4}"""),
        ToolSample("stop_command", """{"command_id":"build"}""", """{"status":"exited","exit_code":143,"stop_reason":"stopped"}"""),
        ToolSample("list_commands", "{}", """{"commands":[{"command_id":"build","command":"./gradlew test","status":"exited","exit_code":0}]}"""),
        ToolSample("terminal_list", "{}", """{"terminals":[{"terminal_id":"shell","executor_id":"local","directory":"/workspace/demo"}]}"""),
        ToolSample("terminal_open", """{"directory":"/workspace/demo"}""", """{"terminal_id":"shell","executor_id":"local","directory":"/workspace/demo"}"""),
        ToolSample("terminal_close", """{"terminal_id":"shell"}""", """{"terminal_id":"shell","status":"closed"}"""),
        ToolSample("terminal_send_keys", """{"terminal_id":"shell","keys":"Enter"}""", """{"terminal_id":"shell"}"""),
        ToolSample("terminal_capture", """{"terminal_id":"shell"}""", """"Build succeeded.""""),
    )

    private val fileSamples = listOf(
        ToolSample("read_file", """{"path":"AppTheme.kt","offset":1}""", """{"path":"AppTheme.kt","content":"1: package cat.vaala.openvaala\n2: val ready = true","eof":false}"""),
        ToolSample("edit_file", """{"path":"release.md","executor":"staging","old_text":"Draft","new_text":"Ready"}""", """{"path":"release.md","diff":"-Draft\n+Ready"}"""),
        ToolSample("write_file", """{"path":"notes.md","content":"# 发布说明\n已验证完成"}""", """{"message":"已写入 18 字节"}"""),
        ToolSample("apply_patch", """{"patch":"*** Begin Patch\n*** Update File: App.kt\n-val title = \"Draft\"\n+val title = \"Ready\"\n*** Delete File: missing.txt\n*** End Patch"}""", """{"outcome":"partially_applied","updated":["App.kt"],"problem":{"message":"missing.txt 不存在"}}"""),
        ToolSample("glob", """{"pattern":"**/*.kt"}""", """{"paths":["AppTheme.kt","ServerLibrary.kt"]}"""),
        ToolSample("grep", """{"pattern":"OpenVaalaTheme","glob":"*.kt"}""", """{"matches":[{"path":"MainActivity.kt","line":21,"text":"OpenVaalaTheme {"}]}"""),
    )

    private val agentSamples = listOf(
        ToolSample("spawn_agent", """{"task_name":"接口检查","agent_name":"default","message":"检查接口说明。"}""", """{"session_id":"worker-1"}"""),
        ToolSample("send_message", """{"session_id":"worker-1","message":"确认结果。"}""", """{"status":"accepted"}"""),
        ToolSample("wait_agent", "{}", """{"reason":"subagent_result","messages":[{"from":"worker-1","text":"**检查通过**"}]}"""),
        ToolSample("interrupt_agent", """{"session_id":"worker-1"}""", """{"status":"cancel_requested"}"""),
        ToolSample("list_agents", "{}", """{"agents":[{"session":{"id":"worker-1","task_name":"接口检查"},"status":{"state":"idle","pending_input_count":0},"context_window":128000,"usage":{"input":12432,"output":804,"cache_read":4096}}]}"""),
        ToolSample("read_session_history", """{"session_id":"worker-1"}""", """{"items":[{"kind":"message","text":"历史回复"}]}"""),
        ToolSample("list_agent_definitions", "{}", """{"agents":[{"name":"default","type":"native","description":"默认 Agent"}]}"""),
        ToolSample("get_agent_options", """{"session_id":"worker-1"}""", """{"mode":{"kind":"mode","id":"mode","label":"工作模式","current_value":"read","options":[{"value":"read","label":"只读"},{"value":"edit","label":"编辑"}]}}"""),
        ToolSample("set_agent_option", """{"session_id":"worker-1","kind":"mode","id":"review","value":"read"}""", """{"status":"updated"}"""),
        ToolSample("reload_agent", """{"session_id":"worker-1"}""", """{"status":"reloaded"}"""),
    )

    private val worldSamples = listOf(
        ToolSample("send_world_message", """{"to":"node:demo","subject":"发布","message":"检查发布说明。"}""", """{"message_id":"msg-1","status":"delivered"}"""),
        ToolSample("list_world_peers", "{}", """{"peers":[{"name":"测试节点","address":"node:demo","online":true}]}"""),
        ToolSample("get_world_message", """{"message_id":"msg-1"}""", """{"message_id":"msg-1","thread_id":"thread-1","reply_body":"**远程已回复**"}"""),
        ToolSample("inspect_world_peer", """{"to":"node:demo"}""", """{"name":"测试节点","agents":[{"name":"default"}]}"""),
        ToolSample("read_world_conversation", """{"thread_id":"thread-1"}""", """{"items":[{"kind":"message","text":"远程记录"}]}"""),
        ToolSample("interrupt_world_session", """{"thread_id":"thread-1"}""", """{"session_id":"remote-1","turn_id":"turn-1","status":"interrupted"}"""),
    )

    private val environmentSamples = listOf(
        ToolSample("list_executors", "{}", """{"default_executor_id":"local","executors":[{"id":"local","kind":"local","workspace_directory":"/workspace/demo"}]}"""),
        ToolSample("list_skills", "{}", """{"skills":[{"name":"review","description":"审阅说明"}]}"""),
        ToolSample("search_skills", """{"query":"review"}""", """[{"name":"review","description":"审阅说明"}]"""),
        ToolSample("get_skill", """{"name":"review","file":"SKILL.md"}""", """"## 审阅说明\n先阅读变更。""""),
    )

    private val all36Samples: List<ToolSample>
        get() = commandSamples + fileSamples + agentSamples + worldSamples + environmentSamples

    private fun sampleToPair(sample: ToolSample, id: String): Pair<ViewItem, ViewItem?> {
        val callItem = ViewItem(
            id = "call-$id",
            turnId = "turn-tools",
            isStreaming = sample.isStreaming,
            item = Item.ToolCall(
                metadata = Item.Metadata(id = "call-$id", turnID = "turn-tools"),
                payload = ToolCall(
                    callID = id,
                    name = sample.name,
                    arguments = sample.args,
                    status = sample.status,
                ),
            ),
        )
        val resultItem = if (sample.resultJson != null || sample.error != null) {
            val contentElem: JsonElement? = sample.resultJson?.let { raw ->
                runCatching { RuntimeJson.parseToJsonElement(raw) }.getOrElse { JsonPrimitive(raw) }
            }
            ViewItem(
                id = "res-$id",
                turnId = "turn-tools",
                item = Item.ToolResult(
                    metadata = Item.Metadata(id = "res-$id", turnID = "turn-tools"),
                    payload = ToolResult(
                        callID = id,
                        content = contentElem,
                        error = sample.error?.let { ToolError(code = "tool_error", message = it) },
                    ),
                ),
            )
        } else {
            null
        }
        return callItem to resultItem
    }

    @Test
    fun everyRegisteredToolHasDedicatedCardAndStatesWork() {
        // 表驱动确认覆盖全部 36 个注册工具名，无遗漏。
        assertEquals(36, ToolKind.entries.size)
        assertEquals(ToolKind.entries.map { it.wireName }.toSet(), all36Samples.map { it.name }.toSet())

        var activeGroup by mutableStateOf<List<ToolSample>>(emptyList())
        var expandFirstTwo by mutableStateOf(false)

        composeRule.setContent {
            OpenVaalaTheme {
                val colors = LocalAppColors.current
                Column(
                    modifier = Modifier
                        .fillMaxSize()
                        .background(colors.canvas)
                        .safeDrawingPadding()
                        .verticalScroll(rememberScrollState())
                        .padding(16.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    activeGroup.forEachIndexed { idx, sample ->
                        val (call, result) = sampleToPair(sample, "${sample.name}-$idx")
                        ToolCard(
                            call = call,
                            result = result,
                            progress = null,
                            actions = noopActions,
                            sessions = sampleSessions,
                            isTurnRunning = sample.isTurnRunning,
                            initialExpanded = expandFirstTwo && idx < 2,
                        )
                    }
                }
            }
        }

        // 逐个验证 36 张专用卡均有 tool-card-<name>，且不退回 tool-card-generic。
        for (sample in all36Samples) {
            composeRule.runOnUiThread {
                expandFirstTwo = false
                activeGroup = listOf(sample)
            }
            composeRule.waitForIdle()
            composeRule.onNodeWithTag("tool-card-${sample.name}").assertIsDisplayed()
            assertTrue(
                "工具 ${sample.name} 不应退回通用卡",
                composeRule.onAllNodesWithTag("tool-card-generic").fetchSemanticsNodes().isEmpty(),
            )
        }

        // 截图 5 个分组
        val screenshotGroups = listOf(
            "tool-cards-commands" to commandSamples.take(6),
            "tool-cards-files" to fileSamples,
            "tool-cards-agents" to agentSamples.take(6),
            "tool-cards-world" to worldSamples,
            "tool-cards-environment" to environmentSamples,
        )
        for ((shotName, samples) in screenshotGroups) {
            composeRule.runOnUiThread {
                expandFirstTwo = true
                activeGroup = samples
            }
            composeRule.waitForIdle()
            composeRule.screenshotBothModes(shotName)
        }

        // 验证失败、运行中、生成参数、已中断、未知工具五种状态并截图 tool-cards-states。
        val stateSamples = listOf(
            ToolSample("bash", """{"command":"./gradlew check"}""", null, isTurnRunning = true),
            ToolSample("read_file", """{"path":"missing.kt"}""", null, error = "文件不存在"),
            ToolSample("write_file", """{"path":"draft.kt"}""", null, isStreaming = true, status = ToolCallStatus("generating")),
            ToolSample("bash", """{"command":"sleep 60"}""", null, status = ToolCallStatus.Interrupted),
            ToolSample("mcp__demo__unknown_tool", """{"input":"未知参数"}""", """{"output":"原始结果"}"""),
        )
        composeRule.runOnUiThread {
            expandFirstTwo = true
            activeGroup = stateSamples
        }
        composeRule.waitForIdle()
        // 未知工具使用 tool-card-generic，且 call 与 result 合成一张卡（总计 1 个 generic 节点）。
        assertEquals(1, composeRule.onAllNodesWithTag("tool-card-generic").fetchSemanticsNodes().size)
        composeRule.screenshotBothModes("tool-cards-states")
    }
}
