package cat.vaala.openvaala

import android.content.Context
import android.content.ContextWrapper
import android.graphics.Color as AndroidColor
import android.os.Build
import androidx.activity.ComponentActivity
import androidx.activity.SystemBarStyle
import androidx.activity.enableEdgeToEdge
import androidx.annotation.DrawableRes
import androidx.compose.foundation.background
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.LocalTextSelectionColors
import androidx.compose.foundation.text.selection.TextSelectionColors
import androidx.compose.material3.BottomSheetDefaults
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.LocalContentColor
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.ModalBottomSheetProperties
import androidx.compose.material3.SheetState
import androidx.compose.material3.SheetValue
import androidx.compose.material3.SwitchColors
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalWindowInfo
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.window.DialogWindowProvider
import androidx.core.view.WindowCompat
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.font.Font
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

@Immutable
data class AppColors(
    val canvas: Color,
    val sheet: Color,
    val quietFill: Color,
    val selection: Color,
    val hairline: Color,
    val ink: Color,
    val secondaryInk: Color,
    val disabledInk: Color,
    val actionFill: Color,
    val actionInk: Color,
    val success: Color,
    val successIndicator: Color,
    val danger: Color,
    val warning: Color,
    val link: Color,
)

private val LightAppColors = AppColors(
    canvas = Color(0xFFFFFFFF),
    sheet = Color(0xFFF7F7F8),
    quietFill = Color(0xFFEFEFF1),
    selection = Color(0xFFE8E8EB),
    hairline = Color(0xFFE3E3E6),
    ink = Color(0xFF0D0D0D),
    secondaryInk = Color(0xFF6B6B70),
    disabledInk = Color(0xFFB4B4B8),
    actionFill = Color(0xFF000000),
    actionInk = Color(0xFFFFFFFF),
    success = Color(0xFF147539),
    successIndicator = Color(0xFF34C759),
    danger = Color(0xFFC62828),
    warning = Color(0xFFA64B09),
    link = Color(0xFF0066CC),
)

private val DarkAppColors = AppColors(
    canvas = Color(0xFF121212),
    sheet = Color(0xFF1C1C1E),
    quietFill = Color(0xFF2C2C2E),
    selection = Color(0xFF2A2A2D),
    hairline = Color(0xFF38383A),
    ink = Color(0xFFF2F2F2),
    secondaryInk = Color(0xFFA1A1A6),
    disabledInk = Color(0xFF5A5A5E),
    actionFill = Color(0xFFFFFFFF),
    actionInk = Color(0xFF000000),
    success = Color(0xFF30D158),
    successIndicator = Color(0xFF30D158),
    danger = Color(0xFFFF453A),
    warning = Color(0xFFFF9F0A),
    link = Color(0xFF4DA3FF),
)

val LocalAppColors = compositionLocalOf { LightAppColors }
internal val LocalAppDarkTheme = compositionLocalOf { false }

// MarkdownFont 对应 Web 与 iOS 正文和标题的三个阅读字体选项。
enum class MarkdownFont(val storageKey: String, val title: String) {
    System("system", "系统"),
    NotoSerif("noto-serif", "Noto Serif"),
    JetBrainsMono("jetbrains-mono", "JetBrains Mono");

    fun toFontFamily(): FontFamily = when (this) {
        System -> FontFamily.Default
        NotoSerif -> NotoSerifFamily
        JetBrainsMono -> JetBrainsMonoFamily
    }

    companion object {
        fun fromStorageKey(raw: String?): MarkdownFont = entries.firstOrNull { it.storageKey == raw } ?: System
    }
}

@Immutable
data class MarkdownFonts(
    val body: MarkdownFont = MarkdownFont.System,
    val heading: MarkdownFont = MarkdownFont.System,
)

val LocalMarkdownFonts = compositionLocalOf { MarkdownFonts() }

val NotoSerifFamily = FontFamily(
    Font(R.font.noto_serif_regular, weight = FontWeight.Normal, style = FontStyle.Normal),
    Font(R.font.noto_serif_italic, weight = FontWeight.Normal, style = FontStyle.Italic),
)

val JetBrainsMonoFamily = FontFamily(
    Font(R.font.jetbrains_mono_regular, weight = FontWeight.Normal, style = FontStyle.Normal),
)

// OpenVaalaTheme 提供现代黑白灰单色主题，响应式同步状态栏和导航栏深浅色样式。
@Composable
fun OpenVaalaTheme(
    appearanceMode: AppearanceMode = AppearanceMode.System,
    markdownFonts: MarkdownFonts = MarkdownFonts(),
    content: @Composable () -> Unit,
) {
    // 1. 解析应用外观并同步主题与系统栏。
    val darkTheme = when (appearanceMode) {
        AppearanceMode.System -> isSystemInDarkTheme()
        AppearanceMode.Light -> false
        AppearanceMode.Dark -> true
    }
    val colors = if (darkTheme) DarkAppColors else LightAppColors
    val colorScheme = if (darkTheme) {
        darkColorScheme(
            primary = colors.ink,
            onPrimary = colors.canvas,
            primaryContainer = colors.selection,
            onPrimaryContainer = colors.ink,
            secondary = colors.secondaryInk,
            onSecondary = colors.canvas,
            secondaryContainer = colors.quietFill,
            onSecondaryContainer = colors.ink,
            tertiary = colors.secondaryInk,
            onTertiary = colors.canvas,
            background = colors.canvas,
            onBackground = colors.ink,
            surface = colors.canvas,
            onSurface = colors.ink,
            surfaceVariant = colors.quietFill,
            onSurfaceVariant = colors.secondaryInk,
            surfaceContainerLowest = colors.canvas,
            surfaceContainerLow = colors.sheet,
            surfaceContainer = colors.sheet,
            surfaceContainerHigh = colors.quietFill,
            surfaceContainerHighest = colors.selection,
            outline = colors.hairline,
            outlineVariant = colors.hairline,
            error = colors.danger,
            onError = Color.White,
        )
    } else {
        lightColorScheme(
            primary = colors.ink,
            onPrimary = colors.canvas,
            primaryContainer = colors.selection,
            onPrimaryContainer = colors.ink,
            secondary = colors.secondaryInk,
            onSecondary = colors.canvas,
            secondaryContainer = colors.quietFill,
            onSecondaryContainer = colors.ink,
            tertiary = colors.secondaryInk,
            onTertiary = colors.canvas,
            background = colors.canvas,
            onBackground = colors.ink,
            surface = colors.canvas,
            onSurface = colors.ink,
            surfaceVariant = colors.quietFill,
            onSurfaceVariant = colors.secondaryInk,
            surfaceContainerLowest = colors.canvas,
            surfaceContainerLow = colors.sheet,
            surfaceContainer = colors.sheet,
            surfaceContainerHigh = colors.quietFill,
            surfaceContainerHighest = colors.selection,
            outline = colors.hairline,
            outlineVariant = colors.hairline,
            error = colors.danger,
            onError = Color.White,
        )
    }

    val context = LocalContext.current
    val activity = context.findComponentActivity()
    DisposableEffect(darkTheme, activity) {
        if (activity != null) {
            val barStyle = if (darkTheme) {
                SystemBarStyle.dark(AndroidColor.TRANSPARENT)
            } else {
                SystemBarStyle.light(AndroidColor.TRANSPARENT, AndroidColor.TRANSPARENT)
            }
            activity.enableEdgeToEdge(statusBarStyle = barStyle, navigationBarStyle = barStyle)
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                activity.window.isNavigationBarContrastEnforced = false
            }
        }
        onDispose {}
    }

    val selectionColors = TextSelectionColors(
        handleColor = colors.ink,
        backgroundColor = colors.ink.copy(alpha = 0.20f),
    )

    CompositionLocalProvider(
        LocalAppColors provides colors,
        LocalAppDarkTheme provides darkTheme,
        LocalMarkdownFonts provides markdownFonts,
        LocalTextSelectionColors provides selectionColors,
    ) {
        MaterialTheme(
            colorScheme = colorScheme,
            content = content,
        )
    }
}

private tailrec fun Context.findComponentActivity(): ComponentActivity? = when (this) {
    is ComponentActivity -> this
    is ContextWrapper -> baseContext.findComponentActivity()
    else -> null
}

// appSwitchColors 统一浅色与深色开关外观：选中绿色轨道配白色拇指，未选中柔和灰底配清晰描边。
@Composable
fun appSwitchColors(): SwitchColors {
    // 1. 分别设置选中与未选中开关的颜色。
    val colors = LocalAppColors.current
    return SwitchDefaults.colors(
        checkedThumbColor = Color.White,
        checkedTrackColor = colors.successIndicator,
        checkedBorderColor = Color.Transparent,
        uncheckedThumbColor = colors.secondaryInk,
        uncheckedTrackColor = colors.quietFill,
        uncheckedBorderColor = colors.hairline,
        disabledCheckedThumbColor = Color.White.copy(alpha = 0.6f),
        disabledCheckedTrackColor = colors.successIndicator.copy(alpha = 0.4f),
        disabledUncheckedThumbColor = colors.disabledInk,
        disabledUncheckedTrackColor = colors.quietFill.copy(alpha = 0.5f),
        disabledUncheckedBorderColor = colors.hairline.copy(alpha = 0.5f),
    )
}

// AppBottomSheet 统一所有半屏弹层：完全不透明背景、统一暗幕、避让导航栏与键盘。
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun AppBottomSheet(
    onDismissRequest: () -> Unit,
    halfExpanded: Boolean = false,
    content: @Composable ColumnScope.() -> Unit,
) {
    val colors = LocalAppColors.current
    val isDark = LocalAppDarkTheme.current
    val sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = !halfExpanded)
    val dragHandleHeight = 20.dp
    val density = LocalDensity.current
    val windowHeight = LocalWindowInfo.current.containerDpSize.height
    val statusBarHeight = with(density) { WindowInsets.statusBars.getTop(density).toDp() }
    ModalBottomSheet(
        onDismissRequest = onDismissRequest,
        modifier = Modifier.statusBarsPadding(),
        properties = ModalBottomSheetProperties(
            isAppearanceLightStatusBars = !isDark,
            isAppearanceLightNavigationBars = !isDark,
        ),
        sheetState = sheetState,
        containerColor = colors.sheet,
        contentColor = colors.ink,
        scrimColor = Color.Black.copy(alpha = 0.32f),
        shape = RoundedCornerShape(topStart = 20.dp, topEnd = 20.dp),
        tonalElevation = 0.dp,
        contentWindowInsets = { WindowInsets(0, 0, 0, 0) },
        dragHandle = {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(colors.sheet)
                    .padding(top = 10.dp, bottom = 6.dp),
                contentAlignment = Alignment.Center,
            ) {
                Box(
                    modifier = Modifier
                        .width(36.dp)
                        .height(4.dp)
                        .clip(CircleShape)
                        .background(colors.hairline),
                )
            }
        },
    ) {
        val view = LocalView.current
        val dialogWindow = (view.parent as? DialogWindowProvider)?.window
        DisposableEffect(dialogWindow, view, isDark) {
            if (dialogWindow != null) {
                WindowCompat.setDecorFitsSystemWindows(dialogWindow, false)
                @Suppress("DEPRECATION")
                dialogWindow.statusBarColor = AndroidColor.TRANSPARENT
                @Suppress("DEPRECATION")
                dialogWindow.navigationBarColor = AndroidColor.TRANSPARENT
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                    dialogWindow.isNavigationBarContrastEnforced = false
                }
                WindowCompat.getInsetsController(dialogWindow, view).apply {
                    isAppearanceLightStatusBars = !isDark
                    isAppearanceLightNavigationBars = !isDark
                }
            }
            onDispose {}
        }
        val sheetBody = Modifier.fillMaxWidth().background(colors.sheet).navigationBarsPadding().imePadding()
        if (halfExpanded) {
            // 半屏状态只排布可见高度，外层保留展开时的测量高度。
            Box(sheetBody.fillMaxHeight(0.82f)) {
                Column(
                    modifier = Modifier.fillMaxWidth().then(
                        if (sheetState.currentValue == SheetValue.Expanded) Modifier.fillMaxHeight()
                        else Modifier.height((windowHeight / 2 - statusBarHeight - dragHandleHeight).coerceAtLeast(0.dp)),
                    ),
                    content = content,
                )
            }
        } else {
            Column(sheetBody, content = content)
        }
    }
}

// AppSheetHeader 统一弹窗顶栏布局：取消在左，标题居中，主操作在右且不带前导对勾。
@Composable
fun AppSheetHeader(
    title: String,
    modifier: Modifier = Modifier,
    leadingText: String? = null,
    onLeading: (() -> Unit)? = null,
    leadingEnabled: Boolean = true,
    trailingText: String? = null,
    onTrailing: (() -> Unit)? = null,
    trailingEnabled: Boolean = true,
    leadingContent: (@Composable () -> Unit)? = null,
) {
    val colors = LocalAppColors.current
    Column(modifier = modifier.fillMaxWidth().background(colors.sheet)) {
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 48.dp)
                .padding(horizontal = 8.dp),
        ) {
            Box(modifier = Modifier.align(Alignment.CenterStart)) {
                if (leadingContent != null) {
                    leadingContent()
                } else if (leadingText != null && onLeading != null) {
                    TextButton(onClick = onLeading, enabled = leadingEnabled) {
                        Text(
                            text = leadingText,
                            color = if (leadingEnabled) colors.ink else colors.disabledInk,
                            fontSize = 15.sp,
                        )
                    }
                }
            }
            Text(
                text = title,
                color = colors.ink,
                fontSize = 16.sp,
                fontWeight = FontWeight.SemiBold,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier
                    .align(Alignment.Center)
                    .padding(horizontal = 84.dp),
            )
            Box(modifier = Modifier.align(Alignment.CenterEnd)) {
                if (trailingText != null && onTrailing != null) {
                    TextButton(onClick = onTrailing, enabled = trailingEnabled) {
                        Text(
                            text = trailingText,
                            color = if (trailingEnabled) colors.ink else colors.disabledInk,
                            fontSize = 15.sp,
                            fontWeight = FontWeight.SemiBold,
                        )
                    }
                }
            }
        }
        HorizontalDivider(thickness = 0.5.dp, color = colors.hairline)
    }
}

@Composable
fun AppIcon(
    @DrawableRes resId: Int,
    contentDescription: String?,
    modifier: Modifier = Modifier,
    tint: Color = LocalContentColor.current,
) {
    Icon(
        painter = painterResource(resId),
        contentDescription = contentDescription,
        modifier = modifier,
        tint = tint,
    )
}

fun directoryName(path: String): String {
    val trimmed = path.trimEnd('/', '\\')
    if (trimmed.isEmpty()) return path
    val lastSeparator = maxOf(trimmed.lastIndexOf('/'), trimmed.lastIndexOf('\\'))
    return if (lastSeparator >= 0 && lastSeparator + 1 < trimmed.length) {
        trimmed.substring(lastSeparator + 1)
    } else {
        trimmed
    }
}
