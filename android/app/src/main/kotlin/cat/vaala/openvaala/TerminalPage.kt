package cat.vaala.openvaala

import android.content.ClipboardManager
import android.content.Context
import android.os.Handler
import android.os.Looper
import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.IconButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.focusProperties
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.luminance
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cat.vaala.openvaala.client.RuntimeConnection
import cat.vaala.openvaala.client.RuntimeConnectionException
import cat.vaala.openvaala.client.TerminalDisplay
import cat.vaala.openvaala.client.TerminalSession
import kotlinx.coroutines.launch
import kotlinx.coroutines.suspendCancellableCoroutine
import org.connectbot.terminal.ModifierManager
import org.connectbot.terminal.SelectionController
import org.connectbot.terminal.Terminal
import org.connectbot.terminal.TerminalEmulator
import org.connectbot.terminal.TerminalEmulatorFactory
import org.connectbot.terminal.VTermKey
import kotlin.coroutines.resume

// 终端画面和远端接入同寿命，Compose 页面只挂接画面和输入。
internal class RemoteTerminalDisplay(connection: RuntimeConnection) : TerminalDisplay, ModifierManager, AutoCloseable {
    val session = TerminalSession(connection, this)
    private val handler = Handler(Looper.getMainLooper())
    private var attached = false
    private var disposed = false
    private var generation = 0
    var replayGrid by mutableStateOf<Pair<Int, Int>?>(null)
        private set
    var ctrl by mutableStateOf(false)
        private set
    var alt by mutableStateOf(false)
        private set
    var emulator by mutableStateOf(createEmulator(24, 80))
        private set
    val canType get() = attached && session.screen.value.phase == TerminalSession.Phase.Running

    private fun createEmulator(rows: Int, cols: Int): TerminalEmulator {
        val emulatorGeneration = generation
        return TerminalEmulatorFactory.create(
            initialRows = rows,
            initialCols = cols,
            onKeyboardInput = { bytes -> if (emulatorGeneration == generation) session.sendInput(bytes) },
            onResize = { grid ->
                if (attached && emulatorGeneration == generation && replayGrid == null) {
                    session.fit(grid.rows.toULong(), grid.columns.toULong())
                }
            },
        )
    }

    override fun feed(bytes: ByteArray) {
        // 1. 在提交游标之前同步消费原始字节。
        emulator.writeInput(bytes)
    }

    override fun resize(rows: ULong, cols: ULong) {
        // 1. 按回放网格同步调整本地显示，暂不回传布局变化。
        replayGrid = rows.toInt() to cols.toInt()
        emulator.resize(rows.toInt(), cols.toInt())
    }

    override suspend fun finishReplay() {
        // 1. 消费 termlib 投到同一主线程队列的回放应答，再开放输入和实际布局。
        suspendCancellableCoroutine { continuation ->
            handler.post { continuation.resume(Unit) }
        }
        replayGrid = null
    }

    override fun clear() {
        // 1. 丢弃旧的解析器、交替屏及滚屏，从截断帧重建。
        val previous = emulator
        val grid = previous.dimensions
        generation++
        emulator = createEmulator(grid.rows, grid.columns)
        emulator.writeInput("\u001b[3J".encodeToByteArray())
        handler.post { previous.close() }
    }

    fun attachPage() {
        // 1. 允许当前画布上报可见网格。
        attached = true
    }

    fun detachPage() {
        // 1. 停止隐藏页面的尺寸报告并解除粘滞键。
        attached = false
        clearTransients()
        session.hide()
    }

    fun press(key: TerminalShortcut) {
        if (!canType) return
        // 1. 粘滞键只改变下一次输入；其他键交由终端的编码器。
        when (key) {
            TerminalShortcut.Control -> ctrl = !ctrl
            TerminalShortcut.Alt -> alt = !alt
            else -> {
                val modifiers = (if (ctrl || key.controlLetter != null) 4 else 0) or (if (alt) 2 else 0)
                if (key.controlLetter != null) emulator.dispatchCharacter(modifiers, key.controlLetter.code)
                else emulator.dispatchKey(modifiers, key.vtermKey)
                clearTransients()
            }
        }
    }

    fun paste(text: String) {
        // 1. 用户触发的粘贴按当前 PTY 模式编码。
        if (canType && text.isNotEmpty()) {
            clearTransients()
            emulator.pasteText(text)
        }
    }

    override fun isCtrlActive() = canType && ctrl
    override fun isAltActive() = canType && alt
    override fun isShiftActive() = false

    override fun clearTransients() {
        // 1. 清除这一次的修饰键。
        ctrl = false
        alt = false
    }

    override fun close() {
        // 1. 回收本地模型，不操作远端 PTY。
        if (disposed) return
        disposed = true
        generation++
        detachPage()
        val lastEmulator = emulator
        handler.post { lastEmulator.close() }
    }
}

internal enum class TerminalShortcut(
    val label: String,
    val spoken: String = label,
    val vtermKey: Int = VTermKey.NONE,
    val controlLetter: Char? = null,
) {
    Escape("Esc", vtermKey = VTermKey.ESCAPE), Tab("Tab", vtermKey = VTermKey.TAB), Enter("Enter", vtermKey = VTermKey.ENTER),
    Control("Ctrl", "单次 Control"), Alt("Alt", "单次 Alt"),
    Up("↑", "上方向键", VTermKey.UP), Down("↓", "下方向键", VTermKey.DOWN),
    Left("←", "左方向键", VTermKey.LEFT), Right("→", "右方向键", VTermKey.RIGHT),
    Interrupt("Ctrl+C", controlLetter = 'c'), EndInput("Ctrl+D", controlLetter = 'd'),
}

// TerminalPage 显示远端画布、屏外状态与操作栏。
@Composable
internal fun TerminalPage(
    display: RemoteTerminalDisplay,
    onBack: () -> Unit,
    onWorkspace: () -> Unit,
    onClose: () -> Unit,
    onRestart: () -> Unit,
    onSelectionController: ((SelectionController) -> Unit)? = null,
) {
    val colors = LocalAppColors.current
    val scope = rememberCoroutineScope()
    val context = LocalContext.current
    val focusManager = LocalFocusManager.current
    val keyboardController = LocalSoftwareKeyboardController.current
    val screen by display.session.screen.collectAsState()
    val isRunning = screen.phase == TerminalSession.Phase.Running
    val emulator = display.emulator
    var menuOpen by remember { mutableStateOf(false) }
    var operationError by remember { mutableStateOf<String?>(null) }
    val paste: () -> Unit = {
        val clipboard = context.getSystemService(ClipboardManager::class.java)
        clipboard?.primaryClip?.takeIf { it.itemCount > 0 }?.getItemAt(0)
            ?.coerceToText(context)?.toString()?.let(display::paste)
    }
    DisposableEffect(display) {
        display.attachPage()
        onDispose { display.detachPage() }
    }
    LaunchedEffect(screen.phase) {
        if (!isRunning) display.clearTransients()
        if (screen.phase == TerminalSession.Phase.Exited) {
            keyboardController?.hide()
            focusManager.clearFocus()
        }
    }
    LaunchedEffect(emulator, colors.ink, colors.canvas) {
        val ansiPalette = if (colors.canvas.luminance() > colors.ink.luminance()) lightTerminalAnsiPalette else darkTerminalAnsiPalette
        emulator.applyColorScheme(ansiPalette, colors.ink.toArgb(), colors.canvas.toArgb())
    }

    // 1. 顶栏提供统一工作区和非导航的终端操作。
    Column(Modifier.fillMaxSize().background(colors.canvas).statusBarsPadding().navigationBarsPadding().imePadding()) {
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            IconButton(onClick = onBack) { AppIcon(R.drawable.ic_arrow_back, "返回", tint = colors.ink) }
            Column(Modifier.weight(1f)) {
                Text("终端", color = colors.ink, fontSize = 16.sp)
                screen.directory?.takeIf { it.isNotBlank() }?.let {
                    Text(it, color = colors.secondaryInk, fontSize = 12.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
            IconButton(onClick = onWorkspace) { AppIcon(R.drawable.ic_call_split, "工作区", tint = colors.ink) }
            androidx.compose.foundation.layout.Box {
                IconButton(onClick = { menuOpen = true }) { AppIcon(R.drawable.ic_more_horiz, "终端操作", tint = colors.ink) }
                DropdownMenu(expanded = menuOpen, onDismissRequest = { menuOpen = false }) {
                    DropdownMenuItem(text = { Text("粘贴") }, onClick = { menuOpen = false; paste() }, enabled = isRunning)
                    DropdownMenuItem(text = { Text("重置") }, enabled = isRunning, onClick = {
                        menuOpen = false
                        scope.launch {
                            try {
                                display.session.reset()
                                operationError = null
                            } catch (error: RuntimeConnectionException) {
                                operationError = error.message ?: "重置失败"
                            }
                        }
                    })
                    DropdownMenuItem(text = { Text("关闭终端") }, onClick = { menuOpen = false; onClose() })
                }
            }
        }

        // 2. 画布独立处理键盘与选择；回放期间保持服务端的网格。
        key(emulator) {
            Terminal(
                emulator,
                modifier = Modifier.weight(1f).fillMaxWidth().testTag("terminal-canvas"),
                initialFontSize = 12.sp,
                foregroundColor = colors.ink,
                backgroundColor = colors.canvas,
                selectionForegroundColor = colors.ink,
                selectionBackgroundColor = colors.selection,
                keyboardEnabled = isRunning,
                modifierManager = display,
                forcedSize = display.replayGrid,
                resizeSuspended = screen.phase == TerminalSession.Phase.Reconnecting || screen.phase == TerminalSession.Phase.Exited,
                onSelectionControllerAvailable = onSelectionController,
                onPasteRequest = paste.takeIf { isRunning },
                onInterceptKey = { !display.canType },
            )
        }

        // 3. 在末行下方显示状态与单行快捷键，不写进终端模型。
        val status = when (screen.phase) {
            TerminalSession.Phase.Opening -> "正在打开终端"
            TerminalSession.Phase.Replaying -> "正在接收终端输出"
            TerminalSession.Phase.Reconnecting -> "正在重新连接终端"
            TerminalSession.Phase.Exited -> screen.errorMessage ?: screen.exitCode?.let { "终端已退出（退出码 $it）" } ?: "终端已退出"
            TerminalSession.Phase.Running -> operationError
        }
        if (screen.truncationCount > 0) TerminalStatus("较早的终端输出已截断")
        if (status != null) TerminalStatus(status)
        if (screen.phase == TerminalSession.Phase.Exited) {
            TextButton(onClick = onRestart, modifier = Modifier.padding(horizontal = 8.dp)) { Text("重新启动") }
        } else {
            Row(Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(horizontal = 4.dp),
                horizontalArrangement = Arrangement.spacedBy(2.dp)) {
                TerminalShortcut.entries.forEach { shortcut ->
                    val isSelected = (shortcut == TerminalShortcut.Control && display.ctrl) || (shortcut == TerminalShortcut.Alt && display.alt)
                    TextButton(
                        onClick = { display.press(shortcut) },
                        enabled = isRunning,
                        modifier = Modifier.sizeIn(minWidth = 48.dp, minHeight = 48.dp)
                            .focusProperties { canFocus = false }
                            .background(if (isSelected) colors.selection else Color.Transparent)
                            .semantics {
                                contentDescription = shortcut.spoken
                                if (shortcut == TerminalShortcut.Control || shortcut == TerminalShortcut.Alt) selected = isSelected
                            },
                    ) { Text(shortcut.label, maxLines = 1) }
                }
            }
        }
    }
}

@Composable
private fun TerminalStatus(status: String) {
    Text(status, color = LocalAppColors.current.secondaryInk, fontSize = 13.sp,
        modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 6.dp))
}

// 展示关闭终端的共同确认，不负责远端请求。
@Composable
internal fun TerminalCloseConfirmation(onCancel: () -> Unit, onConfirm: () -> Unit) {
    // 1. 清楚地指出关闭会结束进程，并保留取消入口。
    AlertDialog(onDismissRequest = onCancel, title = { Text("关闭终端？") },
        text = { Text("关闭后，终端中运行的进程将结束。") },
        dismissButton = { TextButton(onClick = onCancel) { Text("取消") } },
        confirmButton = { TextButton(onClick = onConfirm) { Text("关闭终端", color = LocalAppColors.current.danger) } })
}

// ANSI 0–15 按画布明暗设色；默认前景和背景单独设置。
private val lightTerminalAnsiPalette = intArrayOf(
    0xff0d0d0d.toInt(), 0xffa61c1c.toInt(), 0xff166534.toInt(), 0xff854d0e.toInt(),
    0xff1e40af.toInt(), 0xff6b21a8.toInt(), 0xff155e75.toInt(), 0xff4b5563.toInt(),
    0xff6b7280.toInt(), 0xffa61c1c.toInt(), 0xff15803d.toInt(), 0xffa16207.toInt(),
    0xff1d4ed8.toInt(), 0xff9333ea.toInt(), 0xff0e7490.toInt(), 0xff1f2937.toInt(),
)

private val darkTerminalAnsiPalette = intArrayOf(
    0xff000000.toInt(), 0xfff87171.toInt(), 0xff00cd00.toInt(), 0xffcdcd00.toInt(),
    0xff60a5fa.toInt(), 0xffcd00cd.toInt(), 0xff00cdcd.toInt(), 0xffe5e5e5.toInt(),
    0xff7f7f7f.toInt(), 0xffff0000.toInt(), 0xff00ff00.toInt(), 0xffffff00.toInt(),
    0xff60a5fa.toInt(), 0xffff00ff.toInt(), 0xff00ffff.toInt(), 0xffffffff.toInt(),
)
