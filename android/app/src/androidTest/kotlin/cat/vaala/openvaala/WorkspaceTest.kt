package cat.vaala.openvaala

import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.hasTestTag
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performTextReplacement
import cat.vaala.openvaala.protocol.TerminalItem
import cat.vaala.openvaala.protocol.TerminalListResult
import cat.vaala.openvaala.protocol.TerminalOutputParams
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test

class WorkspaceTest {
    @get:Rule val compose = createAndroidComposeRule<TestHostActivity>()

    @Test
    fun workspaceSwitchesResourcesWithoutClosingAndRestartsRootSyncWhenReturning() {
        val fixture = FixtureRuntime().apply {
            terminalListReply = { reply -> reply(TerminalListResult(listOf(TerminalItem("external-pty", "local", "/workspace/shared", "", "conv-1")))) }
            terminalReplay = listOf(TerminalOutputParams("pty-1", "$ ".encodeToByteArray(), 2uL, false, false))
        }
        val library = compose.openTestWorkspace(fixture)
        val first = checkNotNull(library.lastRoute)
        compose.onNodeWithTag("composer-input").performTextReplacement("留下主稿")
        compose.onNodeWithTag("workspace-button").performClick()
        compose.onNodeWithText("新建终端").assertIsDisplayed().performClick()
        compose.waitUntil(8_000) { fixture.calls.any { it.method == "terminal/open" } }
        compose.onNodeWithTag("terminal-canvas").assertExists()
        compose.onNodeWithContentDescription("终端操作").performClick()
        compose.onNodeWithText("关闭终端").performClick()
        compose.onNodeWithText("关闭后，终端中运行的进程将结束。").assertIsDisplayed()
        compose.screenshotBothModes("terminal-close-confirm")
        compose.onNodeWithText("取消").performClick()
        compose.onNodeWithContentDescription("返回").performClick()
        compose.waitUntil(5_000) { compose.onAllNodesWithTag("composer-input").fetchSemanticsNodes().isNotEmpty() }
        assertFalse(fixture.calls.any { it.method == "terminal/close" })

        compose.onNodeWithTag("workspace-button").performClick()
        compose.onNodeWithText("新建旁支").assertIsDisplayed().performClick()
        compose.waitUntil(8_000) { compose.onAllNodesWithText("问个旁支问题").fetchSemanticsNodes().isNotEmpty() }
        compose.screenshotBothModes("btw-empty")
        compose.onNodeWithTag("workspace-button").performClick()
        compose.screenshotBothModes("workspace-mixed")
        compose.onNodeWithText("完成").performClick()
        compose.withLargeFontDisplay {
            compose.onNodeWithTag("workspace-button").performClick()
            val insideWorkspace = hasAnyAncestor(hasTestTag("workspace-sheet"))
            listOf("主对话", "旁支").forEach {
                compose.onNode(hasText(it) and insideWorkspace).assertIsDisplayed()
            }
            val terminalButton = compose.onNodeWithText("新建终端").assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            val sideButton = compose.onNodeWithText("新建旁支").assertIsDisplayed().fetchSemanticsNode().boundsInRoot
            assertEquals(terminalButton.center.y, sideButton.center.y, 1f)
            assertTrue(terminalButton.right < sideButton.left)
            compose.screenshotBothModes("workspace-large-font")
            compose.onNode(hasText("/workspace/shared") and insideWorkspace).performScrollTo().assertIsDisplayed()
            compose.onNodeWithText("新建终端").assertIsDisplayed()
            compose.onNodeWithText("新建旁支").assertIsDisplayed()
        }
        compose.onNodeWithText("完成").performClick()
        compose.onNodeWithContentDescription("关闭旁支").performClick()
        compose.onNodeWithText("关闭旁支").performClick()
        compose.onNodeWithTag("composer-input").assertExists()
        assertEquals("conv-1", library.lastRoute?.conversationId)

        compose.runOnUiThread { library.lastRoute = first.copy(conversationId = "conv-2", title = "另一个主对话") }
        compose.waitUntil(8_000) { fixture.calls.count { it.method == "conversation/open" } >= 3 }
        compose.runOnUiThread { library.lastRoute = first }
        compose.waitUntil(8_000) { fixture.calls.count { it.method == "conversation/open" } >= 4 }
        compose.waitUntil(5_000) { compose.onAllNodesWithText("留下主稿").fetchSemanticsNodes().isNotEmpty() }
        assertEquals(1, fixture.calls.count { it.method == "terminal/open" })
    }
}
