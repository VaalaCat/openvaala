package cat.vaala.openvaala

import android.content.ClipboardManager
import android.content.Context
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.longClick
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performSemanticsAction
import androidx.compose.ui.test.performScrollToIndex
import androidx.compose.ui.test.performScrollToKey
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import androidx.test.uiautomator.By
import androidx.test.uiautomator.UiDevice
import androidx.test.uiautomator.Until
import cat.vaala.openvaala.client.ConversationScreen
import cat.vaala.openvaala.client.ConversationSync
import cat.vaala.openvaala.client.ConversationSyncState
import cat.vaala.openvaala.client.ServerProfile
import cat.vaala.openvaala.client.TurnView
import cat.vaala.openvaala.client.ViewItem
import cat.vaala.openvaala.client.newRuntimeHttpClient
import cat.vaala.openvaala.protocol.Address
import cat.vaala.openvaala.protocol.AgentItemDelta
import cat.vaala.openvaala.protocol.Content
import cat.vaala.openvaala.protocol.IdentityKind
import cat.vaala.openvaala.protocol.Item
import cat.vaala.openvaala.protocol.ItemEventParams
import cat.vaala.openvaala.protocol.ItemsSavedParams
import cat.vaala.openvaala.protocol.LoggedItem
import cat.vaala.openvaala.protocol.Message
import cat.vaala.openvaala.protocol.ServerNotification
import cat.vaala.openvaala.protocol.SessionPendingInputs
import cat.vaala.openvaala.protocol.SubscriptionKind
import cat.vaala.openvaala.protocol.TextContent
import cat.vaala.openvaala.protocol.Turn
import cat.vaala.openvaala.protocol.TurnStatus
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class ConversationPageTest {
    @get:Rule
    val composeRule = createAndroidComposeRule<TestHostActivity>()

    private fun createLibraryWithFixture(fixture: FixtureRuntime): Pair<ServerLibrary, ConversationRoute> {
        val ctx = composeRule.activity
        val seed = System.nanoTime()
        val library = ServerLibrary(
            prefs = ctx.getSharedPreferences("conv_lib_$seed", Context.MODE_PRIVATE),
            tokens = ServerTokenStore(ctx, prefsName = "conv_tok_$seed", keyAlias = "conv.key.$seed"),
            http = newRuntimeHttpClient(),
            makeTransport = { _, token -> fixture.also { it.setTokenForSession(token) } },
        )
        val profile = ServerProfile("wss://west.example.com", "研发主机", false)
        val route = ConversationRoute(
            serverId = fixture.serverId,
            profileId = profile.id,
            conversationId = "conv-1",
            sessionId = "root",
            executorId = "local",
            title = "发布前检查",
            workspaceExecutorId = "local",
            workspaceDirectory = "/workspace/demo",
            agentName = "default",
            projectName = "演示项目",
        )
        composeRule.runOnUiThread {
            library.save(profile, "fixture")
            library.lastRoute = route
        }
        return library to route
    }

    @Test
    fun streamingCopyProcessExpansionRewindAndScreenshots() {
        val fixture = FixtureRuntime(serverId = "conv-server")
        val (library, _) = createLibraryWithFixture(fixture)

        composeRule.setContent {
            LaunchedEffect(library) { library.run() }
            OpenVaalaTheme {
                AppShell(library = library)
            }
        }

        // 等待初始快照加载完成。
        composeRule.waitUntil(8_000L) {
            composeRule.onAllNodesWithText("发布报告").fetchSemanticsNodes().isNotEmpty()
        }

        // 1. 推送流式增量，验证实时更新并截图 conversation-streaming。
        runBlocking {
            val streamItem = Item.Message(
                metadata = Item.Metadata(id = "stream-reply-2", turnID = "turn-2", modelCallID = "mc-2"),
                payload = Message(
                    from = Address(kind = IdentityKind.Agent, id = "root"),
                    content = listOf(Content.Text(TextContent(text = "正在生成增量回复："))),
                ),
            )
            fixture.pushNotification(
                ServerNotification.ItemStarted(
                    ItemEventParams(
                        conversationID = "conv-1",
                        sessionID = "root",
                        subscription = SubscriptionKind.Session,
                        turnID = "turn-2",
                        itemIndex = 0L,
                        item = streamItem,
                    ),
                ),
            )
            delay(80)
            fixture.pushNotification(
                ServerNotification.ItemDelta(
                    ItemEventParams(
                        conversationID = "conv-1",
                        sessionID = "root",
                        subscription = SubscriptionKind.Session,
                        turnID = "turn-2",
                        itemIndex = 0L,
                        delta = AgentItemDelta(text = "所有验收脚本已跑完，准备产出最终报告。"),
                    ),
                ),
            )
        }
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithText("正在生成增量回复：所有验收脚本已跑完，准备产出最终报告。").fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.screenshotBothModes("conversation-streaming")

        // 结束流式并保存，测试复制原文。
        val finalSaved = Item.Message(
            metadata = Item.Metadata(id = "stream-reply-2", turnID = "turn-2", modelCallID = "mc-2", updatedAt = System.currentTimeMillis()),
            payload = Message(
                from = Address(kind = IdentityKind.Agent, id = "root"),
                content = listOf(Content.Text(TextContent(text = "完整最终回复内容"))),
            ),
        )
        runBlocking {
            fixture.initialItems.add(LoggedItem(ordinal = 16uL, item = finalSaved))
            fixture.turns["turn-2"] = Turn(
                id = "turn-2",
                conversationID = "conv-1",
                sessionID = "root",
                status = TurnStatus.Completed,
            )
            fixture.pushNotification(
                ServerNotification.ItemsSaved(
                    ItemsSavedParams(
                        conversationID = "conv-1",
                        sessionID = "root",
                        subscription = SubscriptionKind.Session,
                        turnID = "turn-2",
                        items = listOf(LoggedItem(ordinal = 16uL, item = finalSaved)),
                    ),
                ),
            )
        }
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithText("完整最终回复内容").fetchSemanticsNodes().isNotEmpty()
        }
        // 点轮末复制按钮并核对剪贴板原文。
        composeRule.onNodeWithTag("conversation-timeline").performScrollToKey("turn:turn-2")
        composeRule.onNode(hasTestTag("turn-copy-button") and hasAnyAncestor(hasTestTag("turn:turn-2")))
            .performSemanticsAction(SemanticsActions.OnClick) { it() }
        val clipboard = composeRule.activity.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
        val copied = clipboard.primaryClip?.getItemAt(0)?.text?.toString().orEmpty()
        assertEquals("完整最终回复内容", copied)
        val device = UiDevice.getInstance(InstrumentationRegistry.getInstrumentation())
        device.wait(Until.findObject(By.res("com.android.systemui:id/dismiss_button")), 2_000L)?.click()

        // 2. 展开过程组，断言出现思考和工具步骤，并截 conversation-process-expanded。
        composeRule.onNodeWithTag("conversation-timeline").performScrollToKey("group:item-reason-1")
        composeRule.onNodeWithTag("process-group-toggle").performClick()
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithTag("process-group-steps").fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.onNodeWithTag("tool-card-read_file").assertIsDisplayed()
        composeRule.screenshotBothModes("conversation-process-expanded")

        // 3. 打开对话信息半屏并截图 conversation-info-sheet。
        composeRule.onNodeWithTag("conversation-title-button").performClick()
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithTag("conversation-info-sheet").fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.screenshotBothModes("conversation-info-sheet")
        composeRule.onNodeWithText("完成").performClick()

        // 4. 长按用户消息打开分叉/回退菜单，截图 fork-menu，然后点「从这里重来」并验证 before_turn_id。
        composeRule.onNodeWithTag("conversation-timeline").performScrollToKey("item:item-user-1")
        composeRule.onNodeWithTag("user-message-item-user-1").performTouchInput { longClick() }
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithTag("menu-rewind").fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.screenshotBothModes("fork-menu")
        composeRule.onNodeWithTag("menu-rewind").performClick()
        composeRule.onNodeWithTag("confirm-rewind-button").performClick()

        // 进入分叉后的新对话画布并发送首条，确认发出的 conversation/fork 携带 before_turn_id = "turn-1"。
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithTag("fork-draft-notice").fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithTag("new-pill-agent").fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.onNodeWithTag("composer-send").performClick()
        composeRule.waitUntil(5_000L) {
            fixture.calls.any { it.method == "conversation/fork" }
        }
        val forkCall = fixture.calls.first { it.method == "conversation/fork" }
        assertEquals("turn-1", forkCall.params?.jsonObject?.get("before_turn_id")?.jsonPrimitive?.content)
    }

    @Test
    fun earlierAnchorAndScrollUpPreservesPositionDuringStreaming() {
        val longItems = (10..35).map { ordinal ->
            LoggedItem(
                ordinal = ordinal.toULong(),
                item = Item.Message(
                    metadata = Item.Metadata(id = "msg-$ordinal", turnID = "turn-$ordinal", modelCallID = if (ordinal % 2 == 0) "mc-$ordinal" else null),
                    payload = Message(
                        from = Address(kind = if (ordinal % 2 == 1) IdentityKind.User else IdentityKind.Agent, id = "u"),
                        content = listOf(Content.Text(TextContent(text = "第 $ordinal 条验证消息，用于确保时间线可滚动并验证上翻保位。"))),
                    ),
                ),
            )
        }.toMutableList()
        val fixture = FixtureRuntime(serverId = "scroll-server", initialItems = longItems)
        val (library, route) = createLibraryWithFixture(fixture)

        val listState = LazyListState()

        composeRule.setContent {
            LaunchedEffect(library) { library.run() }
            val conn = library.getConnection(route.profileId)
            OpenVaalaTheme {
                if (conn != null) {
                    val sync = remember(conn) { ConversationSync(route.conversationId, conn) }
                    val scope = rememberCoroutineScope()
                    LaunchedEffect(sync) { sync.run() }
                    var screen by remember { mutableStateOf<ConversationScreen?>(null) }
                    LaunchedEffect(sync) {
                        sync.follow(route.sessionId)
                        sync.screens(route.sessionId).collect { screen = it }
                    }
                    val current = screen
                    if (current != null) {
                        val actions = remember(sync) {
                            object : TimelineActions {
                                override fun copy(text: String) {}
                                override fun openImages(images: List<ImageSource>, index: Int) {}
                                override fun openSession(id: String) {}
                                override fun rewind(beforeTurnId: String) {}
                                override fun fork(itemId: String, crossAgent: Boolean) {}
                                override fun loadEarlier() {
                                    scope.launch { sync.loadEarlier(route.sessionId) }
                                }
                            }
                        }
                        ConversationTimeline(
                            screen = current,
                            actions = actions,
                            listState = listState,
                            modifier = Modifier.fillMaxSize().background(LocalAppColors.current.canvas).safeDrawingPadding(),
                        )
                    }
                }
            }
        }

        composeRule.waitUntil(8_000L) { listState.layoutInfo.totalItemsCount > 20 }

        // 1. 滚动到顶部附近并截图 scroll-to-bottom（展示居中回底浮球）。
        val timeline = composeRule.onNodeWithTag("conversation-timeline")
        timeline.performScrollToIndex(1)
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithTag("scroll-to-bottom-fab").fetchSemanticsNodes().isNotEmpty()
        }

        // 2. 流式新增量到达时，因为用户在上翻态，滚动位置不拉到底。
        val indexBeforeDelta = listState.firstVisibleItemIndex
        runBlocking {
            val deltaItem = Item.Message(
                metadata = Item.Metadata(id = "stream-bottom", turnID = "turn-99", modelCallID = "mc-99"),
                payload = Message(
                    from = Address(kind = IdentityKind.Agent, id = "root"),
                    content = listOf(Content.Text(TextContent(text = "底部新增量"))),
                ),
            )
            fixture.pushNotification(
                ServerNotification.ItemStarted(
                    ItemEventParams(
                        conversationID = route.conversationId,
                        sessionID = route.sessionId,
                        subscription = SubscriptionKind.Session,
                        turnID = "turn-99",
                        itemIndex = 0L,
                        item = deltaItem,
                    ),
                ),
            )
        }
        composeRule.waitForIdle()
        assertEquals(indexBeforeDelta, listState.firstVisibleItemIndex)

        // 3. 点加载更早消息后，原第一条可见 Item 的 key 保持在视口顶部不变。
        composeRule.runOnIdle { listState.requestScrollToItem(0) }
        composeRule.waitUntil(5_000L) { listState.firstVisibleItemIndex == 0 }
        val anchorKeyBeforeLoad = listState.layoutInfo.visibleItemsInfo.first {
            (it.key as? String)?.startsWith("item:") == true
        }.key
        composeRule.onNodeWithTag("load-earlier-button").performClick()
        composeRule.waitUntil(5_000L) {
            fixture.calls.any { it.method == "session/items/list" && it.params?.jsonObject?.get("cursor") != null }
        }
        composeRule.waitUntil(5_000L) {
            val firstIndex = listState.firstVisibleItemIndex
            firstIndex > 1 && listState.layoutInfo.visibleItemsInfo.firstOrNull {
                it.index == firstIndex
            }?.key == anchorKeyBeforeLoad
        }
        composeRule.screenshotBothModes("scroll-to-bottom")
    }

    @Test
    fun markdownTableCodeImagePreviewAndTurnFooterScreenshots() {
        var mode by mutableStateOf("code")
        var galleryOpen by mutableStateOf(false)
        val failureReason = "模型请求超时，请检查上游网络。"
        var failedTurnError by mutableStateOf(failureReason)

        composeRule.setContent {
            OpenVaalaTheme {
                val colors = LocalAppColors.current
                Column(
                    modifier = Modifier
                        .fillMaxSize()
                        .background(colors.canvas)
                        .safeDrawingPadding()
                        .padding(16.dp),
                    verticalArrangement = Arrangement.spacedBy(14.dp),
                ) {
                    when (mode) {
                        "code" -> {
                            MarkdownMessage(
                                text = """
                                ## 代码渲染验收

                                行内代码 `OpenVaalaTheme` 保持 0.9 倍字号与柔和灰底。

                                ```kotlin
                                data class ServerRoute(val host: String, val port: Int)

                                fun connect(route: ServerRoute): String {
                                    return "wss://${'$'}{route.host}:${'$'}{route.port}/api/v1/openvaala"
                                }
                                ```
                                """.trimIndent(),
                                isStreaming = false,
                            )
                        }
                        "table" -> {
                            MarkdownMessage(
                                text = """
                                ## 发布检查矩阵

                                | 检查项 | 平台 | 构建状态 | 验收结论 |
                                | --- | --- | --- | --- |
                                | 协议往返 | Linux JVM | 通过 | 22 项全部一致 |
                                | Relay 选路 | Linux JVM | 通过 | HRW 与 Go 向量一致 |
                                | 主题与抽屉 | API 35 | 通过 | 浅深色双检通过 |
                                """.trimIndent(),
                                isStreaming = false,
                            )
                        }
                        "footer" -> {
                            TurnFooterRow(
                                turn = TurnView(TurnStatus.Completed, inputTokens = 12_432L, outputTokens = 804L),
                                durationMs = 6_400L,
                                replyText = "已完成回复",
                                onCopy = {},
                            )
                            TurnFooterRow(
                                turn = TurnView(TurnStatus.Failed, error = failedTurnError),
                                durationMs = 15_000L,
                                replyText = null,
                                onCopy = {},
                            )
                            TurnFooterRow(
                                turn = TurnView(TurnStatus.Interrupted, error = "用户主动停止了本轮生成。"),
                                durationMs = 3_200L,
                                replyText = null,
                                onCopy = {},
                            )
                            TurnFooterRow(
                                turn = TurnView(TurnStatus.Running),
                                durationMs = null,
                                replyText = null,
                                onCopy = {},
                            )
                        }
                    }
                }
                if (galleryOpen) {
                    ImageGalleryDialog(
                        images = listOf(
                            ImageSource(FixtureRuntime.SAMPLE_IMAGE_DATA_URL, "第一张验收图"),
                            ImageSource(FixtureRuntime.SAMPLE_IMAGE_DATA_URL, "第二张验收图"),
                        ),
                        initialIndex = 0,
                        onDismiss = { galleryOpen = false },
                    )
                }
            }
        }

        // 1. markdown-code
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("markdown-code-block").assertIsDisplayed()
        composeRule.screenshotBothModes("markdown-code")

        // 2. markdown-table + markdown-table-fullscreen
        composeRule.runOnUiThread { mode = "table" }
        composeRule.waitForIdle()
        composeRule.onNodeWithTag("markdown-table").assertIsDisplayed()
        composeRule.screenshotBothModes("markdown-table")

        composeRule.onNodeWithTag("markdown-table-expand").performClick()
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithTag("markdown-table-fullscreen-sheet").fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.screenshotBothModes("markdown-table-fullscreen")
        composeRule.onNodeWithText("完成").performClick()

        // 3. turn-footer-states（断言失败原因展示）
        composeRule.runOnUiThread { mode = "footer" }
        composeRule.waitForIdle()
        val failureCases = listOf(
            failureReason to failureReason,
            "$failureReason\n$failureReason" to failureReason,
            "$failureReason\n重试次数已用尽。\n$failureReason" to "$failureReason\n重试次数已用尽。",
        )
        for ((turnError, visibleReason) in failureCases) {
            composeRule.runOnUiThread { failedTurnError = turnError }
            composeRule.onNodeWithText(visibleReason).assertIsDisplayed()
        }
        composeRule.runOnUiThread { failedTurnError = "$failureReason\n$failureReason" }
        composeRule.screenshotBothModes("turn-footer-states")

        // 4. image-preview
        composeRule.runOnUiThread { galleryOpen = true }
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithTag("image-gallery-fullscreen").fetchSemanticsNodes().isNotEmpty()
        }
        composeRule.screenshotBothModes("image-preview")
    }
}
