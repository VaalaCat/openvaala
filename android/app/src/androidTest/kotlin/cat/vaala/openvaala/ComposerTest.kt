package cat.vaala.openvaala

import android.app.Activity
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.util.Base64
import androidx.activity.compose.LocalActivityResultRegistryOwner
import androidx.activity.result.ActivityResultRegistry
import androidx.activity.result.ActivityResultRegistryOwner
import androidx.activity.result.contract.ActivityResultContract
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.test.assert
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.isEnabled
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithContentDescription
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextReplacement
import androidx.compose.ui.test.performTextInput
import androidx.compose.ui.test.performTextInputSelection
import androidx.compose.ui.text.TextRange
import androidx.core.app.ActivityOptionsCompat
import androidx.core.content.FileProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import androidx.test.uiautomator.UiDevice
import cat.vaala.openvaala.client.AttachmentFile
import cat.vaala.openvaala.client.ServerProfile
import cat.vaala.openvaala.client.newRuntimeHttpClient
import cat.vaala.openvaala.protocol.AgentType
import cat.vaala.openvaala.protocol.Content
import cat.vaala.openvaala.protocol.FileRef
import cat.vaala.openvaala.protocol.TextContent
import cat.vaala.openvaala.protocol.ExternalOptions
import cat.vaala.openvaala.protocol.ExternalSession
import cat.vaala.openvaala.protocol.PendingInput
import cat.vaala.openvaala.protocol.RPCMethod
import cat.vaala.openvaala.protocol.RuntimeJson
import cat.vaala.openvaala.protocol.RuntimeMethods
import cat.vaala.openvaala.protocol.SessionInputMode
import cat.vaala.openvaala.protocol.SessionPendingInputs
import cat.vaala.openvaala.protocol.SessionState
import cat.vaala.openvaala.protocol.SkillInfo
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Assert.assertNotEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

@RunWith(AndroidJUnit4::class)
class ComposerTest {
    @get:Rule
    val composeRule = createAndroidComposeRule<TestHostActivity>()

    @Test
    fun sideCommandClearsOnlySubmittedPrefix() {
        val cases = listOf("/btw 问题" to "", "/btw 问题\n后加的字" to "\n后加的字", "替换后的内容" to "替换后的内容")
        cases.forEach { (changed, expected) ->
            val draft = ComposerState(initialText = changed)
            draft.addAttachment(cat.vaala.openvaala.client.AttachmentFile("保留.txt", "text/plain", byteArrayOf(1)))
            draft.clearSideCommand("/btw 问题")
            assertEquals(expected, draft.text)
            assertEquals(1, draft.attachments.size)
        }
    }

    @Test
    fun reconnectReusesInputIdAndReceiptPreservesNextDraft() {
        val reply = CompletableDeferred<Unit>()
        val fixture = FixtureRuntime(dropFirstSubmitReply = true, beforeSubmitReply = { reply.await() })
        openConversation(fixture)
        val input = composeRule.onNodeWithTag("composer-input")
        input.performTextReplacement("未确认的消息")
        composeRule.onNodeWithTag("composer-send").performClick()
        val original = awaitRequest(fixture, RuntimeMethods.conversationSubmitInput)
        assertTrue(!original.inputID.isNullOrEmpty())
        composeRule.waitUntil(8_000) {
            fixture.openCount >= 2 && composeRule.onAllNodes(hasTestTag("composer-send") and isEnabled()).fetchSemanticsNodes().isNotEmpty()
        }
        assertEquals(1, fixture.calls.count { it.method == "conversation/submitInput" })
        composeRule.onNodeWithTag("composer-send").performClick()
        assertEquals(original, awaitRequest(fixture, RuntimeMethods.conversationSubmitInput, 1))
        input.performTextInputSelection(TextRange("未确认的消息".length))
        input.performTextInput("  刚追加的内容")
        input.assert(hasText("未确认的消息  刚追加的内容"))
        reply.complete(Unit)
        composeRule.waitUntil(5_000) {
            composeRule.onAllNodes(hasTestTag("composer-send") and isEnabled()).fetchSemanticsNodes().isNotEmpty()
        }
        input.assert(hasText("刚追加的内容"))
        composeRule.onNodeWithTag("composer-send").performClick()
        val next = awaitRequest(fixture, RuntimeMethods.conversationSubmitInput, 2)
        assertNotEquals(original.inputID, next.inputID)
        assertEquals("刚追加的内容", (next.content?.single() as Content.Text).payload?.text)
    }

    @Test
    fun successfulSubmitDropsOnlyImportsStartedBeforeSending() = runBlocking {
        val context = composeRule.activity
        val folder = File(context.cacheDir, "shared-images/import-${System.nanoTime()}").apply { mkdirs() }
        try {
            val draft = ComposerState(initialText = "原消息")
            fun startImport(name: String) = launch(start = CoroutineStart.UNDISPATCHED) {
                val file = File(folder, name).apply { writeText(name) }
                val uri = FileProvider.getUriForFile(context, "${context.packageName}.fileprovider", file)
                draft.importAttachments(context.contentResolver, listOf(uri))
            }
            val before = startImport("before.txt")
            val sent = draft.captureSubmission()
            val during = startImport("during.txt")
            draft.clearSentDraft(sent)
            val after = startImport("after.txt")
            listOf(before, during, after).forEach { it.join() }
            assertEquals(listOf("after.txt", "during.txt"), draft.attachments.map { it.name }.sorted())
        } finally {
            folder.deleteRecursively()
        }
    }

    @Test
    fun inputIdFollowsTextAndAttachmentIdentityAcrossDraftRestore() = runBlocking {
        val prefs = composeRule.activity.getSharedPreferences("composer_test_${System.nanoTime()}", Context.MODE_PRIVATE)
        fun restore() = ComposerState(draftPreferences = prefs, draftKey = "server/conversation")
        val draft = restore()
        draft.text = "原稿"
        val first = draft.captureSubmission()
        draft.text = first.text
        assertEquals(first.inputId, draft.captureSubmission().inputId)
        assertEquals(first.inputId, restore().captureSubmission().inputId)
        draft.text = "修改"
        val edited = draft.captureSubmission()
        assertNotEquals(first.inputId, edited.inputId)
        draft.addAttachment(AttachmentFile("1.txt", "text/plain", byteArrayOf(1)))
        val attached = draft.captureSubmission()
        assertNotEquals(edited.inputId, attached.inputId)
        val file = FileRef("1.txt", "text/plain", 1L, "/uploads/1.txt")
        attached.prepareMessageContent { file }
        assertEquals(attached.inputId, draft.captureSubmission().inputId)
        draft.captureSubmission().prepareMessageContent { error("不应重复上传") }
        draft.removeAttachment(draft.attachments.single())
        val removed = draft.captureSubmission()
        assertNotEquals(attached.inputId, removed.inputId)
        draft.restoreWithdrawnInput(listOf(Content.Text(TextContent(text = "取回"))), draft.draftRevision)
        val restored = draft.captureSubmission()
        assertNotEquals(removed.inputId, restored.inputId)
        draft.clearSentDraft(removed)
        assertEquals(restored.inputId, draft.captureSubmission().inputId)
        draft.clearSentDraft(restored)
        assertTrue(!draft.hasInput)
        draft.text = restored.text
        assertNotEquals(restored.inputId, draft.captureSubmission().inputId)
    }

    // 测试非运行态直接发送。
    @Test
    fun sendsNormalInputWhenIdle() {
        // 1. 直接发送并核对服务端收到的正文和模式。
        val fixture = FixtureRuntime()
        openConversation(fixture)
        composeRule.onNodeWithTag("composer-model").assertIsDisplayed()
        composeRule.onNodeWithTag("composer-context").assertIsDisplayed()
        composeRule.onNodeWithTag("composer-input").performTextReplacement("复核发布记录")
        composeRule.onNodeWithTag("composer-send").performClick()
        val submit = awaitRequest(fixture, RuntimeMethods.conversationSubmitInput)
        assertEquals(SessionInputMode.Normal, submit.mode)
        assertEquals("复核发布记录", (submit.content?.single() as Content.Text).payload?.text)
    }

    // 验证运行时的发送方式选择和停止。
    @Test
    fun runningComposerOffersQueueAndSteer() {
        // 1. 运行中填写正文，打开选择菜单。
        val fixture = runningFixture()
        openConversation(fixture)
        composeRule.onNodeWithTag("composer-stop").assertIsDisplayed()
        for ((index, choice) in listOf(
            "排队等待" to SessionInputMode.Normal,
            "补充到当前轮" to SessionInputMode.Steer,
        ).withIndex()) {
            val (label, mode) = choice
            val text = if (mode == SessionInputMode.Normal) "补跑回归测试" else "先复核 Android 构建"
            composeRule.onNodeWithTag("composer-input").performTextReplacement(text)
            dismissKeyboardIfShown()
            composeRule.onNodeWithTag("composer-send").performClick()
            composeRule.onNodeWithText("补充到当前轮").assertIsDisplayed()
            composeRule.onNodeWithText("排队等待").assertIsDisplayed()
            if (index == 0) composeRule.screenshotBothModes("composer-running-choice")

            // 2. 选择发送方式并检查 RPC。
            composeRule.onNodeWithText(label).performClick()
            val submit = awaitRequest(fixture, RuntimeMethods.conversationSubmitInput, index)
            assertEquals(mode, submit.mode)
            assertEquals(text, (submit.content?.single() as Content.Text).payload?.text)
            composeRule.waitUntil(5_000L) {
                composeRule.onAllNodesWithText(text).fetchSemanticsNodes().isEmpty()
            }
        }

        // 3. 停止按钮发送对话中断请求。
        composeRule.onNodeWithTag("composer-stop").performClick()
        assertEquals("conv-1", awaitRequest(fixture, RuntimeMethods.conversationInterruptTurn).conversationID)
    }

    // 验证队列操作发出的请求，以及后续订阅通知驱动的队列变化。
    @Test
    fun pendingRowsChangeOnlyAfterServerNotification() {
        val actions = listOf(
            Triple("加入当前轮", "追加日志检查", "conversation/steerInput"),
            Triple("中断后优先", "优先核对测试结果，并确认所有构建产物都来自同一个版本", "conversation/interruptTurnWithInput"),
            Triple("取回编辑", "补写发布说明", "conversation/withdrawInput"),
            Triple("撤回", "删除过期待办", "conversation/withdrawInput"),
        )
        val inputs = actions.mapIndexed { index, (_, preview, _) ->
            PendingInput(itemID = "queued-$index", preview = preview, imageCount = if (index == 2) 2 else 0, isSteer = false)
        }
        val fixture = runningFixture(inputs)
        openConversation(fixture)

        // 1. 截取折叠与展开的队列。
        composeRule.onNodeWithTag("pending-inputs-toggle").assertIsDisplayed()
        composeRule.onNodeWithTag("pending-input-queued-0").assertDoesNotExist()
        composeRule.screenshotBothModes("pending-queue-collapsed")
        composeRule.onNodeWithTag("pending-inputs-toggle").performClick()
        inputs.forEach { input ->
            val rowTag = hasTestTag("pending-input-${input.itemID}")
            composeRule.onNode(rowTag).assertIsDisplayed()
            composeRule.onNode(hasContentDescription("待发操作") and hasAnyAncestor(rowTag)).assertIsDisplayed()
        }
        actions.forEach { (label, _, _) -> composeRule.onNodeWithText(label).assertDoesNotExist() }
        composeRule.screenshotBothModes("pending-queue-expanded")

        // 2. 逐项操作；先检查请求和原队列，再推送新队列。
        for ((index, action) in actions.withIndex()) {
            val (label, preview, method) = action
            val itemId = inputs[index].itemID
            val callCount = fixture.calls.count { it.method == method }
            val rowTag = hasTestTag("pending-input-$itemId")
            val moreButton = composeRule.onNode(hasContentDescription("待发操作") and hasAnyAncestor(rowTag))
            when (label) {
                "加入当前轮" -> {
                    moreButton.performClick()
                    actions.forEach { (menuLabel, _, _) -> composeRule.onNodeWithText(menuLabel).assertIsDisplayed() }
                    UiDevice.getInstance(InstrumentationRegistry.getInstrumentation()).pressBack()
                    composeRule.onNodeWithText("加入当前轮").assertDoesNotExist()
                    composeRule.onNode(hasContentDescription(label) and hasAnyAncestor(rowTag)).performClick()
                }
                "取回编辑" -> {
                    composeRule.onNode(rowTag).performClick()
                    composeRule.onNodeWithText(label).performClick()
                }
                else -> {
                    moreButton.performClick()
                    composeRule.onNodeWithText(label).performClick()
                }
            }
            if (label == "撤回") {
                composeRule.onNodeWithText("撤回待发消息？").assertIsDisplayed()
                assertEquals(callCount, fixture.calls.count { it.method == method })
                composeRule.onNodeWithText("确认撤回").performClick()
            }
            composeRule.waitUntil(5_000L) { fixture.calls.count { it.method == method } > callCount }
            val params = requireNotNull(fixture.calls.filter { it.method == method }[callCount].params).jsonObject
            assertEquals("conv-1", params.getValue("conversation_id").jsonPrimitive.content)
            assertEquals(itemId, params.getValue("item_id").jsonPrimitive.content)
            if (method == "conversation/withdrawInput") {
                assertEquals((label == "取回编辑").toString(), params.getValue("return_content").jsonPrimitive.content)
            } else {
                assertEquals("turn-running", params.getValue("turn_id").jsonPrimitive.content)
            }
            if (label == "取回编辑") {
                composeRule.waitUntil(5_000L) {
                    composeRule.onAllNodes(hasText(preview) and hasTestTag("composer-input"))
                        .fetchSemanticsNodes().isNotEmpty()
                }
            }
            composeRule.onNodeWithTag("pending-input-$itemId").assertExists()
            runBlocking { fixture.pushPendingInputs(SessionPendingInputs("turn-running", inputs.drop(index + 1))) }
            composeRule.waitUntil(5_000L) {
                composeRule.onAllNodesWithTag("pending-input-$itemId").fetchSemanticsNodes().isEmpty()
            }
        }
        composeRule.onNodeWithTag("pending-inputs-toggle").assertDoesNotExist()
    }

    // 验证不支持补充输入的外部 Agent 不显示加入当前轮。
    @Test
    fun pendingActionsHideSteerForUnsupportedExternalAgent() {
        // 1. 外部 Agent 不支持补充输入，但待发队列仍带有可插入轮次。
        val input = PendingInput(itemID = "external-queued", preview = "补写交接说明", imageCount = 0, isSteer = false)
        val fixture = runningFixture(listOf(input))
        val root = fixture.sessions.first()
        fixture.sessions[0] = root.copy(session = root.session.copy(agentName = "studio", external = ExternalSession(AgentType.Acp)))
        fixture.sessionExternalOptions["root"] = ExternalOptions()
        openConversation(fixture)

        // 2. 展开队列和菜单，核对快捷按钮与菜单项均隐藏。
        composeRule.onNodeWithTag("pending-inputs-toggle").performClick()
        composeRule.onNodeWithContentDescription("加入当前轮").assertDoesNotExist()
        composeRule.onNodeWithContentDescription("待发操作").performClick()
        composeRule.onNodeWithText("加入当前轮").assertDoesNotExist()
        listOf("中断后优先", "取回编辑", "撤回").forEach { label ->
            composeRule.onNodeWithText(label).assertIsDisplayed()
        }
    }

    // 通过斜杠菜单选择服务端返回的 Skill。
    @Test
    fun slashListsSkillAndReplacesDraft() {
        val fixture = FixtureRuntime(skills = listOf(
            SkillInfo("release-check", "核对打包和发布清单", "/workspace/demo/SKILL.md", "local"),
            SkillInfo("verify-build", "检查构建结果", "/workspace/demo/build/SKILL.md", "local"),
        ))
        openConversation(fixture)

        // 1. 输入斜杠并等待候选出现。
        composeRule.onNodeWithTag("composer-input").performTextReplacement("/")
        awaitRequest(fixture, RuntimeMethods.skillList)
        composeRule.waitUntil(5_000L) {
            composeRule.onAllNodesWithText("/release-check").fetchSemanticsNodes().isNotEmpty()
        }
        dismissKeyboardIfShown()
        composeRule.screenshotBothModes("composer-slash")

        // 2. 点击候选，核对草稿并发送。
        composeRule.onNodeWithText("/release-check").performClick()
        composeRule.onNodeWithTag("composer-input").assert(hasText("/release-check "))
        composeRule.onNodeWithTag("composer-send").performClick()
        val submit = awaitRequest(fixture, RuntimeMethods.conversationSubmitInput)
        assertEquals("/release-check", (submit.content?.single() as Content.Text).payload?.text?.trimEnd())
    }

    // 从选择器导入图片和两个文件，验证上传失败、保留草稿和重试。
    @Test
    fun uploadsFilesBeforeSendAndReusesSuccessfulReferencesOnRetry() {
        val fixture = FixtureRuntime(failFirstUploadNamed = "checks.txt")
        val picker = ComposerAttachmentPicker()
        val activity = composeRule.activity
        val folder = File(activity.cacheDir, "shared-images/composer-test-${System.nanoTime()}").apply { mkdirs() }
        val imageData = FixtureRuntime.SAMPLE_IMAGE_DATA_URL
        val image = File(folder, "preview.png").apply {
            writeBytes(Base64.decode(imageData.substringAfter(','), Base64.DEFAULT))
        }
        val notes = File(folder, "release.txt").apply { writeText("Release notes") }
        val checks = File(folder, "checks.txt").apply { writeText("Build checklist") }
        openConversation(fixture, picker)

        try {
            // 1. 通过照片与文件选择入口导入，并截取附件卡。
            for ((label, file) in listOf("照片" to image, "文件" to notes, "文件" to checks)) {
                picker.queuedUri = FileProvider.getUriForFile(activity, "${activity.packageName}.fileprovider", file)
                composeRule.onNodeWithTag("composer-add").performClick()
                composeRule.onNodeWithText(label).performClick()
                composeRule.waitUntil(5_000L) {
                    val nodes = if (file == image) composeRule.onAllNodesWithContentDescription(file.name)
                        else composeRule.onAllNodesWithText(file.name)
                    nodes.fetchSemanticsNodes().isNotEmpty()
                }
            }
            val draft = "请核对这批发布材料"
            composeRule.onNodeWithTag("composer-input").performTextReplacement(draft)
            dismissKeyboardIfShown()
            composeRule.screenshotBothModes("composer-attachments")

            // 2. 第二个文件上传失败，正文和附件仍在，服务端没收到发送请求。
            composeRule.onNodeWithTag("composer-send").performClick()
            val firstUpload = awaitRequest(fixture, RuntimeMethods.attachmentUploadChunk)
            val failedUpload = awaitRequest(fixture, RuntimeMethods.attachmentUploadChunk, 1)
            assertEquals(notes.name, firstUpload.fileName)
            assertEquals(checks.name, failedUpload.fileName)
            assertEquals("local", firstUpload.executorID)
            composeRule.waitUntil(5_000L) {
                composeRule.onAllNodesWithText("附件上传未成功", substring = true).fetchSemanticsNodes().isNotEmpty()
            }
            composeRule.onNodeWithTag("composer-input").assert(hasText(draft))
            composeRule.onNodeWithText(notes.name).assertIsDisplayed()
            composeRule.onNodeWithText(checks.name).assertIsDisplayed()
            assertTrue(fixture.calls.none { it.method == RuntimeMethods.conversationSubmitInput.name })

            // 3. 重试只上传此前失败的文件，正文发送时图片内联、文件使用服务端引用。
            composeRule.onNodeWithTag("composer-send").performClick()
            val submit = awaitRequest(fixture, RuntimeMethods.conversationSubmitInput)
            val uploads = fixture.calls.filter { it.method == RuntimeMethods.attachmentUploadChunk.name }
            assertEquals(listOf(notes.name, checks.name, checks.name), uploads.map {
                RuntimeJson.decodeFromJsonElement(RuntimeMethods.attachmentUploadChunk.params, requireNotNull(it.params)).fileName
            })
            assertEquals(listOf("attachment/uploadChunk", "attachment/uploadChunk", "attachment/uploadChunk", "conversation/submitInput"),
                fixture.calls.map { it.method }.filter { it == "attachment/uploadChunk" || it == "conversation/submitInput" })
            val content = submit.content.orEmpty()
            assertEquals(draft, content.filterIsInstance<Content.Text>().single().payload?.text)
            assertEquals(imageData, content.filterIsInstance<Content.Image>().single().payload?.dataURL)
            assertEquals(listOf(notes.name, checks.name).map { "/workspace/demo/.attachments/$it" },
                content.filterIsInstance<Content.File>().map { it.payload?.path })
        } finally {
            folder.deleteRecursively()
        }
    }

    // 启动有根会话的完整对话页。
    private fun openConversation(fixture: FixtureRuntime, picker: ComposerAttachmentPicker? = null) {
        // 1. 设置服务器和上次打开的对话。
        val context = composeRule.activity
        val suffix = System.nanoTime()
        val library = ServerLibrary(
            prefs = context.getSharedPreferences("composer_lib_$suffix", Context.MODE_PRIVATE),
            tokens = ServerTokenStore(context, prefsName = "composer_token_$suffix", keyAlias = "composer.key.$suffix"),
            http = newRuntimeHttpClient(),
            makeTransport = { _, token -> fixture.also { it.setTokenForSession(token) } },
        )
        val profile = ServerProfile("wss://west.example.com", "研发主机", false)
        composeRule.runOnUiThread {
            context.getSharedPreferences("composer_drafts", Context.MODE_PRIVATE).edit()
                .remove("${fixture.serverId}/conv-1").apply()
            library.save(profile, "fixture")
            library.lastRoute = ConversationRoute(
                serverId = fixture.serverId,
                profileId = profile.id,
                conversationId = "conv-1",
                sessionId = "root",
                executorId = "local",
                title = "发布前检查",
                workspaceExecutorId = "local",
                workspaceDirectory = "/workspace/demo",
                agentName = "default",
            )
        }
        // 2. 等待对话快照渲染到页面。
        composeRule.setContent {
            CompositionLocalProvider(LocalActivityResultRegistryOwner provides (picker ?: context)) {
                LaunchedEffect(library) { library.run() }
                OpenVaalaTheme { AppShell(library = library) }
            }
        }
        composeRule.waitUntil(8_000L) {
            composeRule.onAllNodesWithText("发布报告").fetchSemanticsNodes().isNotEmpty()
        }
    }

    private fun runningFixture(inputs: List<PendingInput> = emptyList()): FixtureRuntime {
        val sessions = FixtureRuntime.defaultSessions()
        sessions[0] = sessions[0].copy(state = SessionState.Running, activeTurnID = "turn-running")
        return FixtureRuntime(sessions = sessions, pendingInputs = SessionPendingInputs("turn-running", inputs))
    }

    private fun <P, R> awaitRequest(fixture: FixtureRuntime, rpc: RPCMethod<P, R>, index: Int = 0): P {
        composeRule.waitUntil(5_000L) { fixture.calls.count { it.method == rpc.name } > index }
        val call = fixture.calls.filter { it.method == rpc.name }[index]
        return RuntimeJson.decodeFromJsonElement(rpc.params, requireNotNull(call.params))
    }
}

// 以 ActivityResult 返回测试所选附件的 URI。
internal class ComposerAttachmentPicker : ActivityResultRegistryOwner {
    lateinit var queuedUri: Uri
    override val activityResultRegistry = object : ActivityResultRegistry() {
        override fun <I, O> onLaunch(
            requestCode: Int,
            contract: ActivityResultContract<I, O>,
            input: I,
            options: ActivityOptionsCompat?,
        ) {
            dispatchResult(requestCode, Activity.RESULT_OK, Intent().setData(queuedUri))
        }
    }
}
