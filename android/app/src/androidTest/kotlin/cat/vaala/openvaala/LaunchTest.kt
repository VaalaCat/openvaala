package cat.vaala.openvaala

import androidx.compose.ui.test.junit4.ComposeTestRule
import androidx.test.core.app.ActivityScenario
import androidx.test.core.graphics.writeToTestStorage
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import androidx.test.uiautomator.By
import androidx.test.uiautomator.UiDevice
import androidx.test.uiautomator.Until
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class LaunchTest {
    @Test
    fun launchesWithoutProfiles() {
        ActivityScenario.launch(MainActivity::class.java).use {
            val device = UiDevice.getInstance(InstrumentationRegistry.getInstrumentation())
            assertTrue(device.wait(Until.hasObject(By.text("添加服务器")), 10_000))
            screenshotBothModes("launch-empty")
        }
    }
}

// screenshotBothModes 依次切到浅色和深色，等界面空闲后截整屏，写出 <name>-light.png 和 <name>-dark.png。
fun screenshotBothModes(name: String, afterModeChange: (() -> Unit)? = null) {
    val instrumentation = InstrumentationRegistry.getInstrumentation()
    val device = UiDevice.getInstance(instrumentation)
    try {
        for ((mode, suffix) in listOf("no" to "light", "yes" to "dark")) {
            device.executeShellCommand("cmd uimode night $mode")
            device.waitForIdle()
            Thread.sleep(500)
            afterModeChange?.invoke()
            Thread.sleep(400)
            device.waitForIdle()
            instrumentation.uiAutomation.takeScreenshot().writeToTestStorage("$name-$suffix")
        }
    } finally {
        device.executeShellCommand("cmd uimode night no")
        device.waitForIdle()
        Thread.sleep(300)
        afterModeChange?.invoke()
    }
}

// 在 ComposeTestRule 中切换深浅色并主动推进重组后再截整屏。
fun ComposeTestRule.screenshotBothModes(name: String) {
    screenshotBothModes(name) {
        waitForIdle()
    }
}

// 仅当系统软键盘当前处于显示状态时收起它，避免误触返回关闭弹窗。
fun dismissKeyboardIfShown() {
    val device = UiDevice.getInstance(InstrumentationRegistry.getInstrumentation())
    val shown = device.executeShellCommand("dumpsys input_method").contains("mInputShown=true")
    if (shown) {
        device.pressBack()
        device.waitForIdle()
        Thread.sleep(300)
    }
}
