package cat.vaala.openvaala

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.net.Uri
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.ClickableText
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLinkStyles
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.snipme.highlights.Highlights
import dev.snipme.highlights.model.BoldHighlight
import dev.snipme.highlights.model.ColorHighlight
import dev.snipme.highlights.model.SyntaxLanguage
import dev.snipme.highlights.model.SyntaxThemes
import kotlinx.coroutines.delay
import org.commonmark.ext.autolink.AutolinkExtension
import org.commonmark.ext.gfm.strikethrough.Strikethrough
import org.commonmark.ext.gfm.strikethrough.StrikethroughExtension
import org.commonmark.ext.gfm.tables.TableBlock
import org.commonmark.ext.gfm.tables.TableBody
import org.commonmark.ext.gfm.tables.TableCell
import org.commonmark.ext.gfm.tables.TableHead
import org.commonmark.ext.gfm.tables.TableRow
import org.commonmark.ext.gfm.tables.TablesExtension
import org.commonmark.node.BlockQuote
import org.commonmark.node.BulletList
import org.commonmark.node.Code
import org.commonmark.node.Document
import org.commonmark.node.Emphasis
import org.commonmark.node.FencedCodeBlock
import org.commonmark.node.HardLineBreak
import org.commonmark.node.Heading
import org.commonmark.node.HtmlBlock
import org.commonmark.node.HtmlInline
import org.commonmark.node.Image
import org.commonmark.node.IndentedCodeBlock
import org.commonmark.node.Link
import org.commonmark.node.ListItem
import org.commonmark.node.Node
import org.commonmark.node.OrderedList
import org.commonmark.node.Paragraph
import org.commonmark.node.SoftLineBreak
import org.commonmark.node.StrongEmphasis
import org.commonmark.node.ThematicBreak
import org.commonmark.parser.Parser
import org.commonmark.node.Text as CmText

private val markdownParser: Parser by lazy {
    Parser.builder()
        .extensions(
            listOf(
                TablesExtension.create(),
                StrikethroughExtension.create(),
                AutolinkExtension.create(),
            ),
        )
        .build()
}

// StreamingMarkdown 分离流式中未闭合的代码围栏或链接，不修改原始消息文本。
data class StreamingMarkdownParts(
    val markdown: String,
    val unclosedCode: String? = null,
    val unclosedLanguage: String? = null,
    val unclosedLink: String? = null,
) {
    companion object {
        private val closedCodeRegex = Regex("""(?ms)^ {0,3}(`{3,}|~{3,})[^\n]*\n(.*?)^ {0,3}\1[`~]*[ \t]*$""")
        private val openLinkRegex = Regex("""!?\[[^\]\n]*]\([^)\n]*$""")

        fun codeBlocks(source: String): List<String> =
            closedCodeRegex.findAll(source).map { it.groupValues[2] }.toList()

        fun split(source: String): StreamingMarkdownParts {
            var fenceStart = -1
            var fenceBody = -1
            var fenceMarker = ' '
            var fenceCount = 0
            var fenceLanguage: String? = null

            var pos = 0
            val len = source.length
            while (pos <= len) {
                val nl = source.indexOf('\n', pos)
                val lineEnd = if (nl == -1) len else nl
                val next = if (nl == -1) len + 1 else nl + 1
                val line = source.substring(pos, lineEnd)
                val indent = line.takeWhile { it == ' ' }.length
                val trimmed = line.drop(indent)
                if (indent <= 3 && trimmed.isNotEmpty() && (trimmed[0] == '`' || trimmed[0] == '~')) {
                    val marker = trimmed[0]
                    val count = trimmed.takeWhile { it == marker }.length
                    val info = trimmed.drop(count).trim()
                    if (fenceStart != -1) {
                        if (fenceMarker == marker && count >= fenceCount && info.isEmpty()) {
                            fenceStart = -1
                            fenceBody = -1
                            fenceLanguage = null
                        }
                    } else if (count >= 3 && (marker != '`' || !info.contains('`'))) {
                        fenceStart = pos
                        fenceBody = minOf(next, len)
                        fenceMarker = marker
                        fenceCount = count
                        fenceLanguage = info.split(Regex("\\s+")).firstOrNull()?.ifEmpty { null }
                    }
                }
                if (nl == -1) break
                pos = next
            }

            if (fenceStart != -1) {
                return StreamingMarkdownParts(
                    markdown = source.substring(0, fenceStart),
                    unclosedCode = source.substring(fenceBody),
                    unclosedLanguage = fenceLanguage,
                )
            }

            val lastLineStart = source.lastIndexOf('\n').let { if (it == -1) 0 else it + 1 }
            val match = openLinkRegex.find(source.substring(lastLineStart))
            if (match != null) {
                val cut = lastLineStart + match.range.first
                return StreamingMarkdownParts(
                    markdown = source.substring(0, cut),
                    unclosedLink = source.substring(cut),
                )
            }
            return StreamingMarkdownParts(markdown = source)
        }
    }
}

// MarkdownMessage 用 CommonMark AST 直接渲染 Compose，代码块无空灰头条，表格右上方紧凑操作。
@Composable
fun MarkdownMessage(
    text: String,
    isStreaming: Boolean,
    fonts: MarkdownFonts = LocalMarkdownFonts.current,
    onOpenImage: ((ImageSource) -> Unit)? = null,
    modifier: Modifier = Modifier,
) {
    val colors = LocalAppColors.current
    val parts = remember(text, isStreaming) {
        if (isStreaming) StreamingMarkdownParts.split(text) else StreamingMarkdownParts(markdown = text)
    }
    val document = remember(parts.markdown) {
        if (parts.markdown.isEmpty()) null else markdownParser.parse(parts.markdown)
    }

    Column(
        modifier = modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        if (document != null) {
            RenderBlockChildren(
                parent = document,
                fonts = fonts,
                onOpenImage = onOpenImage,
            )
        }
        if (parts.unclosedCode != null) {
            MarkdownCodeBlock(
                code = parts.unclosedCode,
                language = parts.unclosedLanguage,
                isComplete = false,
            )
        }
        if (!parts.unclosedLink.isNullOrEmpty()) {
            Text(
                text = parts.unclosedLink,
                color = colors.ink,
                fontSize = 16.sp,
                lineHeight = 24.sp,
                fontFamily = fonts.body.toFontFamily(),
            )
        }
    }
}

@Composable
private fun RenderBlockChildren(
    parent: Node,
    fonts: MarkdownFonts,
    onOpenImage: ((ImageSource) -> Unit)?,
    isQuote: Boolean = false,
) {
    var child = parent.firstChild
    while (child != null) {
        RenderBlockNode(
            node = child,
            fonts = fonts,
            onOpenImage = onOpenImage,
            isQuote = isQuote,
        )
        child = child.next
    }
}

@Composable
private fun RenderBlockNode(
    node: Node,
    fonts: MarkdownFonts,
    onOpenImage: ((ImageSource) -> Unit)?,
    isQuote: Boolean = false,
) {
    val colors = LocalAppColors.current
    val context = LocalContext.current
    when (node) {
        is Heading -> {
            val sizeSp = when (node.level) {
                1 -> 24.sp
                2 -> 20.sp
                3 -> 17.5.sp
                else -> 16.sp
            }
            val lineSp = when (node.level) {
                1 -> 32.sp
                2 -> 27.sp
                3 -> 24.sp
                else -> 23.sp
            }
            val annotated = buildInlineAnnotatedString(node, colors, fonts, allowLinks = true, context = context)
            Text(
                text = annotated,
                style = TextStyle(
                    color = colors.ink,
                    fontSize = sizeSp,
                    lineHeight = lineSp,
                    fontWeight = FontWeight.SemiBold,
                    fontFamily = fonts.heading.toFontFamily(),
                ),
            )
        }
        is Paragraph -> {
            val standaloneImage = extractStandaloneImage(node)
            if (standaloneImage != null) {
                ImagePreviewThumbnail(
                    source = standaloneImage,
                    onOpen = { onOpenImage?.invoke(standaloneImage) },
                )
            } else {
                val annotated = buildInlineAnnotatedString(node, colors, fonts, allowLinks = true, context = context)
                Text(
                    text = annotated,
                    style = TextStyle(
                        color = if (isQuote) colors.secondaryInk else colors.ink,
                        fontSize = 16.sp,
                        lineHeight = 24.sp,
                        fontStyle = if (isQuote) FontStyle.Italic else FontStyle.Normal,
                        fontFamily = fonts.body.toFontFamily(),
                    ),
                )
            }
        }
        is BulletList -> RenderList(listNode = node, ordered = false, startNumber = 1, fonts = fonts, onOpenImage = onOpenImage)
        is OrderedList -> RenderList(listNode = node, ordered = true, startNumber = node.startNumber, fonts = fonts, onOpenImage = onOpenImage)
        is BlockQuote -> {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(IntrinsicSize.Min),
                horizontalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                Box(
                    modifier = Modifier
                        .width(3.dp)
                        .fillMaxHeight()
                        .clip(RoundedCornerShape(2.dp))
                        .background(colors.hairline),
                )
                Column(
                    modifier = Modifier.weight(1f),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    RenderBlockChildren(node, fonts, onOpenImage, isQuote = true)
                }
            }
        }
        is FencedCodeBlock -> {
            val lang = node.info?.trim()?.split(Regex("\\s+"))?.firstOrNull()?.ifEmpty { null }
            MarkdownCodeBlock(
                code = node.literal.orEmpty().trimEnd('\n'),
                language = lang,
                isComplete = true,
            )
        }
        is IndentedCodeBlock -> {
            MarkdownCodeBlock(
                code = node.literal.orEmpty().trimEnd('\n'),
                language = null,
                isComplete = true,
            )
        }
        is TableBlock -> {
            MarkdownTableView(table = node, fonts = fonts)
        }
        is ThematicBreak -> {
            HorizontalDivider(thickness = 0.5.dp, color = colors.hairline, modifier = Modifier.padding(vertical = 4.dp))
        }
        is HtmlBlock -> {
            val raw = node.literal.orEmpty().trim()
            if (raw.isNotEmpty()) {
                Text(
                    text = raw,
                    color = colors.secondaryInk,
                    fontSize = 14.sp,
                    fontFamily = FontFamily.Monospace,
                )
            }
        }
    }
}

@Composable
private fun RenderList(
    listNode: Node,
    ordered: Boolean,
    startNumber: Int,
    fonts: MarkdownFonts,
    onOpenImage: ((ImageSource) -> Unit)?,
) {
    val colors = LocalAppColors.current
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        var idx = startNumber
        var item = listNode.firstChild
        while (item != null) {
            if (item is ListItem) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalAlignment = Alignment.Top,
                ) {
                    Box(
                        modifier = Modifier
                            .width(20.dp)
                            .height(24.dp),
                        contentAlignment = Alignment.CenterEnd,
                    ) {
                        if (ordered) {
                            Text(
                                text = "$idx.",
                                color = colors.secondaryInk,
                                fontSize = 14.sp,
                                fontFamily = fonts.body.toFontFamily(),
                            )
                        } else {
                            // 用 Canvas 绘制圆点，避免文案里出现字符圆点且与正文基线精准对齐。
                            Canvas(modifier = Modifier.size(5.dp)) {
                                drawCircle(color = colors.secondaryInk)
                            }
                        }
                    }
                    Column(
                        modifier = Modifier.weight(1f),
                        verticalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        RenderBlockChildren(item, fonts, onOpenImage)
                    }
                }
                idx += 1
            }
            item = item.next
        }
    }
}

// MarkdownCodeBlock 圆角 10dp，语言名与复制按钮紧凑内嵌右上角，不另起空灰头条。
@Composable
fun MarkdownCodeBlock(
    code: String,
    language: String?,
    isComplete: Boolean,
    modifier: Modifier = Modifier,
) {
    val colors = LocalAppColors.current
    val isDark = LocalAppDarkTheme.current
    val context = LocalContext.current
    var copied by remember { mutableStateOf(false) }

    LaunchedEffect(copied) {
        if (copied) {
            delay(1800)
            copied = false
        }
    }

    val highlighted = remember(code, language, isComplete, isDark) {
        if (!isComplete || language.isNullOrBlank() || code.length > 8_192) {
            null
        } else {
            highlightCodeOrNull(code, language, isDark)
        }
    }

    val shape = RoundedCornerShape(10.dp)
    Box(
        modifier = modifier
            .fillMaxWidth()
            .clip(shape)
            .background(colors.sheet)
            .border(0.5.dp, colors.hairline, shape)
            .testTag(if (isComplete) "markdown-code-block" else "markdown-code-streaming"),
    ) {
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState())
                .padding(
                    start = 12.dp,
                    end = 12.dp,
                    top = if (isComplete || !language.isNullOrBlank()) 28.dp else 12.dp,
                    bottom = 12.dp,
                ),
        ) {
            Text(
                text = highlighted ?: AnnotatedString(code),
                style = TextStyle(
                    color = colors.ink,
                    fontSize = 12.5.sp,
                    lineHeight = 18.sp,
                    fontFamily = JetBrainsMonoFamily,
                ),
            )
        }

        if (isComplete || !language.isNullOrBlank()) {
            Row(
                modifier = Modifier
                    .align(Alignment.TopEnd)
                    .padding(top = 4.dp, end = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                if (!language.isNullOrBlank()) {
                    Text(
                        text = language.lowercase(),
                        color = colors.secondaryInk,
                        fontSize = 11.sp,
                        fontFamily = FontFamily.Monospace,
                    )
                }
                if (isComplete) {
                    Box(
                        modifier = Modifier
                            .size(28.dp)
                            .clip(RoundedCornerShape(6.dp))
                            .clickable {
                                copyPlainText(context, code)
                                copied = true
                            }
                            .testTag("markdown-code-copy"),
                        contentAlignment = Alignment.Center,
                    ) {
                        AppIcon(
                            resId = if (copied) R.drawable.ic_check else R.drawable.ic_content_copy,
                            contentDescription = "复制代码",
                            modifier = Modifier.size(14.dp),
                            tint = if (copied) colors.success else colors.secondaryInk,
                        )
                    }
                }
            }
        }
    }
}

private data class ParsedTableData(
    val headers: List<String>,
    val rows: List<List<String>>,
) {
    fun toMarkdown(): String {
        val cols = maxOf(headers.size, rows.maxOfOrNull { it.size } ?: 0)
        if (cols == 0) return ""
        val h = (0 until cols).map { headers.getOrElse(it) { "" } }
        val sep = List(cols) { "---" }
        val body = rows.map { row -> (0 until cols).map { row.getOrElse(it) { "" } } }
        return buildString {
            append("| ").append(h.joinToString(" | ")).append(" |\n")
            append("| ").append(sep.joinToString(" | ")).append(" |\n")
            body.forEach { r -> append("| ").append(r.joinToString(" | ")).append(" |\n") }
        }.trimEnd()
    }

    fun toCsv(): String {
        val allRows = buildList {
            if (headers.isNotEmpty()) add(headers)
            addAll(rows)
        }
        return allRows.joinToString("\r\n") { row ->
            row.joinToString(",") { cell ->
                if (cell.contains(',') || cell.contains('"') || cell.contains('\n') || cell.contains('\r')) {
                    "\"${cell.replace("\"", "\"\"")}\""
                } else {
                    cell
                }
            }
        }
    }
}

@Composable
private fun MarkdownTableView(
    table: TableBlock,
    fonts: MarkdownFonts,
) {
    val colors = LocalAppColors.current
    val context = LocalContext.current
    val parsed = remember(table) { extractTableData(table) }
    var showsCopyMenu by remember { mutableStateOf(false) }
    var showsFullscreen by remember { mutableStateOf(false) }

    Column(
        modifier = Modifier.fillMaxWidth().testTag("markdown-table"),
        horizontalAlignment = Alignment.End,
        verticalArrangement = Arrangement.spacedBy(2.dp),
    ) {
        // 复制和全屏两个小图标紧凑右对齐在表格边框上方，绝不铺成 40dp 空灰头条。
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            Box {
                Box(
                    modifier = Modifier
                        .size(32.dp)
                        .clip(RoundedCornerShape(8.dp))
                        .clickable { showsCopyMenu = true }
                        .testTag("markdown-table-copy"),
                    contentAlignment = Alignment.Center,
                ) {
                    AppIcon(
                        resId = R.drawable.ic_content_copy,
                        contentDescription = "复制表格",
                        modifier = Modifier.size(15.dp),
                        tint = colors.secondaryInk,
                    )
                }
                DropdownMenu(
                    expanded = showsCopyMenu,
                    onDismissRequest = { showsCopyMenu = false },
                    containerColor = colors.sheet,
                ) {
                    DropdownMenuItem(
                        text = { Text("复制 Markdown", color = colors.ink) },
                        leadingIcon = {
                            AppIcon(R.drawable.ic_content_copy, null, Modifier.size(16.dp), colors.secondaryInk)
                        },
                        onClick = {
                            showsCopyMenu = false
                            copyPlainText(context, parsed.toMarkdown())
                        },
                    )
                    DropdownMenuItem(
                        text = { Text("复制 CSV", color = colors.ink) },
                        leadingIcon = {
                            AppIcon(R.drawable.ic_table_chart, null, Modifier.size(16.dp), colors.secondaryInk)
                        },
                        onClick = {
                            showsCopyMenu = false
                            copyPlainText(context, parsed.toCsv())
                        },
                    )
                }
            }
            Box(
                modifier = Modifier
                    .size(32.dp)
                    .clip(RoundedCornerShape(8.dp))
                    .clickable { showsFullscreen = true }
                    .testTag("markdown-table-expand"),
                contentAlignment = Alignment.Center,
            ) {
                AppIcon(
                    resId = R.drawable.ic_open_in_full,
                    contentDescription = "全屏查看表格",
                    modifier = Modifier.size(15.dp),
                    tint = colors.secondaryInk,
                )
            }
        }

        MarkdownTableGrid(data = parsed, fonts = fonts, modifier = Modifier.fillMaxWidth())
    }

    if (showsFullscreen) {
        AppBottomSheet(onDismissRequest = { showsFullscreen = false }) {
            AppSheetHeader(
                title = "表格",
                leadingText = "复制 CSV",
                onLeading = { copyPlainText(context, parsed.toCsv()) },
                trailingText = "完成",
                onTrailing = { showsFullscreen = false },
            )
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .weight(1f)
                    .verticalScroll(rememberScrollState())
                    .padding(16.dp)
                    .testTag("markdown-table-fullscreen-sheet"),
            ) {
                MarkdownTableGrid(data = parsed, fonts = fonts, modifier = Modifier.fillMaxWidth())
            }
        }
    }
}

@Composable
private fun MarkdownTableGrid(
    data: ParsedTableData,
    fonts: MarkdownFonts,
    modifier: Modifier = Modifier,
) {
    val colors = LocalAppColors.current
    val shape = RoundedCornerShape(10.dp)
    val colCount = maxOf(data.headers.size, data.rows.maxOfOrNull { it.size } ?: 0)
    if (colCount == 0) return

    Box(
        modifier = modifier
            .clip(shape)
            .background(colors.canvas)
            .border(0.5.dp, colors.hairline, shape)
            .horizontalScroll(rememberScrollState()),
        propagateMinConstraints = true,
    ) {
        Column(modifier = Modifier.width(IntrinsicSize.Max)) {
            if (data.headers.isNotEmpty()) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .background(colors.sheet),
                ) {
                    for (col in 0 until colCount) {
                        Text(
                            text = data.headers.getOrElse(col) { "" },
                            color = colors.ink,
                            fontSize = 13.5.sp,
                            fontWeight = FontWeight.SemiBold,
                            fontFamily = fonts.body.toFontFamily(),
                            modifier = Modifier
                                .widthIn(min = 96.dp, max = 260.dp)
                                .padding(horizontal = 12.dp, vertical = 9.dp),
                        )
                    }
                }
                HorizontalDivider(thickness = 0.5.dp, color = colors.hairline)
            }
            data.rows.forEachIndexed { rowIdx, row ->
                if (rowIdx > 0) {
                    HorizontalDivider(thickness = 0.5.dp, color = colors.hairline)
                }
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .background(colors.canvas),
                ) {
                    for (col in 0 until colCount) {
                        Text(
                            text = row.getOrElse(col) { "" },
                            color = colors.ink,
                            fontSize = 13.5.sp,
                            fontFamily = fonts.body.toFontFamily(),
                            modifier = Modifier
                                .widthIn(min = 96.dp, max = 260.dp)
                                .padding(horizontal = 12.dp, vertical = 8.dp),
                        )
                    }
                }
            }
        }
    }
}

private fun extractTableData(table: TableBlock): ParsedTableData {
    val headers = mutableListOf<String>()
    val rows = mutableListOf<List<String>>()
    var section = table.firstChild
    while (section != null) {
        var rowNode = section.firstChild
        while (rowNode != null) {
            if (rowNode is TableRow) {
                val cells = mutableListOf<String>()
                var cell = rowNode.firstChild
                while (cell != null) {
                    if (cell is TableCell) {
                        cells.add(collectPlainText(cell).trim())
                    }
                    cell = cell.next
                }
                if (section is TableHead && headers.isEmpty()) {
                    headers.addAll(cells)
                } else {
                    rows.add(cells)
                }
            }
            rowNode = rowNode.next
        }
        section = section.next
    }
    return ParsedTableData(headers = headers, rows = rows)
}

private fun extractStandaloneImage(paragraph: Paragraph): ImageSource? {
    val first = paragraph.firstChild ?: return null
    if (first is Image && first.next == null) {
        val alt = collectPlainText(first).ifBlank { "Markdown 图片" }
        return ImageSource(url = first.destination.orEmpty(), alt = alt)
    }
    return null
}

private fun collectPlainText(node: Node): String {
    val sb = StringBuilder()
    fun walk(current: Node) {
        when (current) {
            is CmText -> sb.append(current.literal)
            is Code -> sb.append(current.literal)
            is SoftLineBreak, is HardLineBreak -> sb.append(' ')
            else -> {
                var c = current.firstChild
                while (c != null) {
                    walk(c)
                    c = c.next
                }
            }
        }
    }
    walk(node)
    return sb.toString()
}

private fun buildInlineAnnotatedString(
    parent: Node,
    colors: AppColors,
    fonts: MarkdownFonts,
    allowLinks: Boolean,
    context: Context,
): AnnotatedString = buildAnnotatedString {
    fun appendNode(node: Node) {
        when (node) {
            is CmText -> append(node.literal)
            is SoftLineBreak -> append("\n")
            is HardLineBreak -> append("\n")
            is Code -> {
                withStyle(
                    SpanStyle(
                        fontFamily = JetBrainsMonoFamily,
                        fontSize = 14.4.sp,
                        background = colors.quietFill,
                        color = colors.ink,
                    ),
                ) {
                    append(node.literal)
                }
            }
            is StrongEmphasis -> {
                withStyle(SpanStyle(fontWeight = FontWeight.SemiBold)) {
                    var c = node.firstChild
                    while (c != null) {
                        appendNode(c)
                        c = c.next
                    }
                }
            }
            is Emphasis -> {
                withStyle(SpanStyle(fontStyle = FontStyle.Italic)) {
                    var c = node.firstChild
                    while (c != null) {
                        appendNode(c)
                        c = c.next
                    }
                }
            }
            is Strikethrough -> {
                withStyle(SpanStyle(textDecoration = TextDecoration.LineThrough)) {
                    var c = node.firstChild
                    while (c != null) {
                        appendNode(c)
                        c = c.next
                    }
                }
            }
            is Link -> {
                val dest = node.destination.orEmpty()
                val safeHttp = dest.startsWith("https://", ignoreCase = true) ||
                    dest.startsWith("http://", ignoreCase = true)
                if (allowLinks && safeHttp) {
                    pushLink(
                        LinkAnnotation.Clickable(
                            tag = "url",
                            styles = TextLinkStyles(
                                style = SpanStyle(
                                    color = colors.link,
                                    textDecoration = TextDecoration.Underline,
                                ),
                            ),
                            linkInteractionListener = {
                                runCatching {
                                    context.startActivity(
                                        Intent(Intent.ACTION_VIEW, Uri.parse(dest))
                                            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
                                    )
                                }
                            },
                        ),
                    )
                    var c = node.firstChild
                    while (c != null) {
                        appendNode(c)
                        c = c.next
                    }
                    pop()
                } else {
                    withStyle(SpanStyle(color = colors.secondaryInk)) {
                        var c = node.firstChild
                        while (c != null) {
                            appendNode(c)
                            c = c.next
                        }
                    }
                }
            }
            is Image -> {
                val alt = collectPlainText(node).ifBlank { "图片" }
                append("[$alt]")
            }
            is HtmlInline -> append(node.literal)
            else -> {
                var c = node.firstChild
                while (c != null) {
                    appendNode(c)
                    c = c.next
                }
            }
        }
    }

    var child = parent.firstChild
    while (child != null) {
        appendNode(child)
        child = child.next
    }
}

internal fun highlightCodeOrNull(code: String, rawLanguage: String, isDark: Boolean): AnnotatedString? {
    val language = mapSyntaxLanguage(rawLanguage) ?: return null
    return runCatching {
        val defaultTheme = SyntaxThemes.default(darkMode = isDark)
        val syntaxTheme = if (isDark) defaultTheme.copy(string = 0x86EFAC)
        else defaultTheme.copy(keyword = 0x9A3412, string = 0x166534)
        val highlights = Highlights.Builder()
            .code(code)
            .theme(syntaxTheme)
            .language(language)
            .build()
        val spans = highlights.getHighlights()
        buildAnnotatedString {
            append(code)
            for (span in spans) {
                val start = span.location.start.coerceIn(0, code.length)
                val end = span.location.end.coerceIn(start, code.length)
                if (start >= end) continue
                when (span) {
                    is ColorHighlight -> addStyle(SpanStyle(color = Color(span.rgb).copy(alpha = 1f)), start, end)
                    is BoldHighlight -> addStyle(SpanStyle(fontWeight = FontWeight.Bold), start, end)
                }
            }
        }
    }.getOrNull()
}

private fun mapSyntaxLanguage(raw: String): SyntaxLanguage? = when (raw.trim().lowercase()) {
    "kt", "kotlin" -> SyntaxLanguage.KOTLIN
    "java" -> SyntaxLanguage.JAVA
    "swift" -> SyntaxLanguage.SWIFT
    "go", "golang" -> SyntaxLanguage.GO
    "js", "javascript" -> SyntaxLanguage.JAVASCRIPT
    "ts", "typescript" -> SyntaxLanguage.TYPESCRIPT
    "py", "python" -> SyntaxLanguage.PYTHON
    "rs", "rust" -> SyntaxLanguage.RUST
    "c" -> SyntaxLanguage.C
    "cpp", "c++", "cc" -> SyntaxLanguage.CPP
    "sh", "bash", "shell", "zsh" -> SyntaxLanguage.SHELL
    "dart" -> SyntaxLanguage.DART
    "rb", "ruby" -> SyntaxLanguage.RUBY
    else -> null
}

internal fun copyPlainText(context: Context, text: String) {
    val clipboard = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return
    clipboard.setPrimaryClip(ClipData.newPlainText("openvaala", text))
}
