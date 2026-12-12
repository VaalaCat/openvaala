package cat.vaala.openvaala

import android.content.Context
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.printToString
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextReplacement
import cat.vaala.openvaala.client.ServerProfile
import cat.vaala.openvaala.client.newRuntimeHttpClient
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Rule
import org.junit.Test

class SideConversationTest {
    @get:Rule val compose = createAndroidComposeRule<TestHostActivity>()

    @Test
    fun matchesOnlyCompleteCommandAtStart() {
        listOf("/btw" to "", "/btw \n中文？" to "中文？", " /btw 问" to null, "/btwx" to null, "/BTW" to null)
            .forEach { (input, question) -> assertEquals(input, question, parseSideQuestion(input)) }
    }

    @Test
    fun sendsSideQuestionToEphemeralForkAndHidesInheritedHistory() {
        val firstQuestion = "什么时候适合加索引？"
        val firstReply = "经常按某列筛选或排序时，可以考虑索引。"
        val followupQuestion = "那索引有什么代价？"
        val followupReply = "会占用磁盘空间，并增加写入开销。"
        val fixture = FixtureRuntime().apply {
            sideReplies = mapOf(firstQuestion to firstReply, followupQuestion to followupReply)
        }
        val library = compose.openTestWorkspace(fixture)
        compose.onNodeWithTag("composer-input").performTextReplacement("/btw")
        waitForText("从主对话开一个临时旁支")
        compose.screenshotBothModes("btw-slash")
        compose.onNodeWithTag("composer-input").performTextReplacement("/btw $firstQuestion")
        compose.onNodeWithTag("composer-send").performClick()
        try { waitForText(firstQuestion) } catch (error: Throwable) {
            throw AssertionError(fixture.calls.map { it.method }.toString() + compose.onRoot().printToString(), error)
        }
        val forkCalls = fixture.calls.filter { it.method in listOf("conversation/read", "conversation/fork", "conversation/appendContextItems", "conversation/submitInput") }
        assertEquals(listOf("conversation/read", "conversation/fork", "conversation/appendContextItems", "conversation/submitInput"), forkCalls.map { it.method })
        assertEquals(listOf("conv-1", "conv-1", "side-1", "side-1"), forkCalls.map { it.params!!.jsonObject.getValue("conversation_id").jsonPrimitive.content })
        assertEquals("true", forkCalls[1].params!!.jsonObject.getValue("ephemeral").jsonPrimitive.content)
        waitForText(firstReply)
        compose.onNodeWithTag("composer-input").performTextReplacement(followupQuestion)
        compose.onNodeWithTag("composer-send").performClick()
        waitForText(followupReply)
        dismissKeyboardIfShown()
        for (message in listOf(firstQuestion, firstReply, followupQuestion, followupReply)) {
            compose.onNode(hasText(message) and hasAnyAncestor(hasTestTag("conversation-timeline"))).assertIsDisplayed()
        }
        compose.onNodeWithText("发布报告").assertDoesNotExist()
        assertEquals("conv-1", library.lastRoute?.conversationId)
        compose.screenshotBothModes("btw-followup")
        assertFalse(fixture.calls.any { it.method == "conversation/delete" })
    }

    private fun waitForText(text: String) = compose.waitUntil(8_000) {
        compose.onAllNodesWithText(text).fetchSemanticsNodes().isNotEmpty()
    }
}

internal fun androidx.compose.ui.test.junit4.AndroidComposeTestRule<*, TestHostActivity>.openTestWorkspace(fixture: FixtureRuntime): ServerLibrary {
    val context = activity
    val seed = "workspace-${System.nanoTime()}"
    fixture.serverId = seed
    val library = ServerLibrary(
        context.getSharedPreferences(seed, Context.MODE_PRIVATE),
        ServerTokenStore(context, prefsName = seed, keyAlias = seed),
        newRuntimeHttpClient(),
        makeTransport = { _, token -> fixture.also { it.setTokenForSession(token) } },
    )
    val profile = ServerProfile("wss://west.example.com", "研发主机", false)
    runOnUiThread {
        library.save(profile, "fixture")
        library.lastRoute = ConversationRoute(fixture.serverId, profile.id, "conv-1", "root", "local", title = "发布前检查", workspaceExecutorId = "local", workspaceDirectory = "/workspace/demo")
    }
    setContent {
        LaunchedEffect(library) { library.run() }
        OpenVaalaTheme { AppShell(library = library) }
    }
    waitUntil(8_000) { onAllNodesWithText("发布报告").fetchSemanticsNodes().isNotEmpty() }
    return library
}
