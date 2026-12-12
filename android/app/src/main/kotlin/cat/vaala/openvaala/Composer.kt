package cat.vaala.openvaala

import android.graphics.BitmapFactory
import android.net.Uri
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.Image
import androidx.compose.foundation.content.MediaType
import androidx.compose.foundation.content.ReceiveContentListener
import androidx.compose.foundation.content.TransferableContent
import androidx.compose.foundation.content.consume
import androidx.compose.foundation.content.contentReceiver
import androidx.compose.foundation.content.hasMediaType
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.key
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import cat.vaala.openvaala.protocol.ContextUsage
import cat.vaala.openvaala.protocol.SessionInputMode
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

internal val ComposerBottomPadding = 8.dp

// Composer 显示待发队列、圆角输入卡和发送控件。
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun Composer(
    state: ComposerState,
    onSend: (SessionInputMode) -> Unit,
    onStop: () -> Unit,
    onFocusChanged: ((Boolean) -> Unit)? = null,
    modifier: Modifier = Modifier,
    modelLabel: String = "模型",
    modelDetail: String? = null,
    onModel: (() -> Unit)? = null,
    contextUsage: ContextUsage? = null,
    onContext: (() -> Unit)? = null,
    supportsSteer: Boolean = true,
    pendingInputs: @Composable (() -> Unit)? = null,
) {
    val colors = LocalAppColors.current
    val isDark = LocalAppDarkTheme.current
    val cardShape = RoundedCornerShape(26.dp)

    // 1. 按系统选择器或粘贴内容读取附件。
    val scope = key(state) { rememberCoroutineScope() }
    val resolver = LocalContext.current.contentResolver
    var attachmentError by remember(state) { mutableStateOf<String?>(null) }
    fun importUris(uris: List<Uri>, imagesOnly: Boolean) {
        if (uris.isEmpty()) return
        attachmentError = null
        scope.launch {
            try {
                state.importAttachments(resolver, uris, imagesOnly)
            } catch (error: CancellationException) {
                throw error
            } catch (error: Exception) {
                attachmentError = error.message ?: "无法读取所选附件"
            }
        }
    }
    val pickPhotos = rememberLauncherForActivityResult(ActivityResultContracts.PickMultipleVisualMedia()) {
        importUris(it, true)
    }
    val pickFile = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) {
        importUris(listOfNotNull(it), false)
    }
    val sheetColor = colors.sheet
    var showsAddMenu by remember { mutableStateOf(false) }
    var showsSendMenu by remember { mutableStateOf(false) }

    // 2. 布置队列、斜杠候选、附件与正文。
    Column(
        modifier = modifier
            .fillMaxWidth()
            .navigationBarsPadding()
            .imePadding(),
    ) {
        if (pendingInputs != null) {
            Box(Modifier.fillMaxWidth().padding(start = 12.dp, end = 12.dp, bottom = 6.dp)) {
                pendingInputs()
            }
        }
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 12.dp, end = 12.dp, bottom = ComposerBottomPadding),
        ) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .then(
                        if (!isDark) {
                            Modifier.shadow(elevation = 4.dp, shape = cardShape, ambientColor = Color.Black.copy(alpha = 0.08f), spotColor = Color.Black.copy(alpha = 0.08f))
                        } else {
                            Modifier
                        },
                    )
                    .clip(cardShape)
                    .background(if (isDark) colors.sheet else colors.canvas)
                    .border(0.5.dp, colors.hairline, cardShape)
                    .padding(10.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                val matches = state.matchingSlashCandidates
                if (matches.isNotEmpty()) {
                    Column(Modifier.fillMaxWidth().heightIn(max = 128.dp).verticalScroll(rememberScrollState())) {
                        matches.forEach { candidate ->
                            Column(Modifier.fillMaxWidth().clickable { state.selectSlashCandidate(candidate) }.padding(6.dp)) {
                                Text(candidate.command, color = colors.ink, fontSize = 14.sp, fontWeight = FontWeight.Medium)
                                if (candidate.description.isNotBlank()) {
                                    Text(candidate.description, color = colors.secondaryInk, fontSize = 12.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                }
                            }
                        }
                    }
                }
                if (state.attachments.isNotEmpty()) {
                    Row(
                        Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        state.attachments.forEach { attachment ->
                            ComposerAttachmentTile(attachment) { state.removeAttachment(attachment) }
                        }
                    }
                }
                attachmentError?.let { Text(it, color = colors.danger, fontSize = 12.sp) }
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 38.dp, max = 140.dp)
                        .padding(horizontal = 6.dp, vertical = 4.dp),
                    contentAlignment = Alignment.CenterStart,
                ) {
                    if (state.text.isEmpty()) {
                        Text(
                            text = state.placeholder,
                            color = colors.secondaryInk,
                            fontSize = 15.5.sp,
                        )
                    }
                    BasicTextField(
                        value = state.text,
                        onValueChange = { state.text = it },
                        textStyle = TextStyle(
                            color = colors.ink,
                            fontSize = 15.5.sp,
                            lineHeight = 22.sp,
                        ),
                        cursorBrush = SolidColor(colors.ink),
                        modifier = Modifier
                            .fillMaxWidth()
                            .contentReceiver(object : ReceiveContentListener {
                                override fun onReceive(transferableContent: TransferableContent): TransferableContent? {
                                    if (!transferableContent.hasMediaType(MediaType.Image)) return transferableContent
                                    val uris = mutableListOf<Uri>()
                                    val remaining = transferableContent.consume { item ->
                                        item.uri?.let(uris::add) == true
                                    }
                                    importUris(uris, true)
                                    return remaining
                                }
                            })
                            .onFocusChanged { onFocusChanged?.invoke(it.isFocused) }
                            .testTag("composer-input"),
                    )
                }

                // 3. 在同一中心线显示附件入口、模型、上下文和发送控制。
                Row(Modifier.fillMaxWidth().height(44.dp), verticalAlignment = Alignment.CenterVertically) {
                    Box {
                        ComposerRoundButton(R.drawable.ic_add, "添加附件", "composer-add", false) { showsAddMenu = true }
                        DropdownMenu(expanded = showsAddMenu, onDismissRequest = { showsAddMenu = false }, containerColor = sheetColor) {
                            DropdownMenuItem(text = { Text("照片") }, onClick = {
                                showsAddMenu = false
                                pickPhotos.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly))
                            })
                            DropdownMenuItem(text = { Text("文件") }, onClick = {
                                showsAddMenu = false
                                pickFile.launch(arrayOf("*/*"))
                            })
                        }
                    }
                    Box(Modifier.weight(1f).padding(horizontal = 3.dp)) {
                        ComposerModelCapsule(modelLabel, modelDetail, onModel)
                    }
                    if (onContext != null) ComposerContextButton(contextUsage, onContext)
                    if (state.isRunning) {
                        ComposerRoundButton(R.drawable.ic_stop, "停止生成", "composer-stop", true, onClick = onStop)
                    }
                    if (!state.isRunning || state.hasInput) {
                        Box {
                            ComposerRoundButton(R.drawable.ic_arrow_upward, "发送消息", "composer-send", state.canSend, state.canSend) {
                                if (state.isRunning && state.sideQuestion == null) showsSendMenu = true else onSend(SessionInputMode.Normal)
                            }
                            DropdownMenu(expanded = showsSendMenu, onDismissRequest = { showsSendMenu = false }, containerColor = sheetColor) {
                                if (supportsSteer) {
                                    DropdownMenuItem(text = { Text("补充到当前轮") }, onClick = {
                                        showsSendMenu = false
                                        onSend(SessionInputMode.Steer)
                                    })
                                }
                                DropdownMenuItem(text = { Text("排队等待") }, onClick = {
                                    showsSendMenu = false
                                    onSend(SessionInputMode.Normal)
                                })
                            }
                        }
                    }
                }
            }
        }
    }
}

// ComposerModelCapsule 显示模型与当前选项。
@Composable
fun ComposerModelCapsule(label: String, detail: String?, onClick: (() -> Unit)?) {
    val colors = LocalAppColors.current
    // 1. 以单行显示模型和推理档。
    Row(
        Modifier.height(32.dp).clip(CircleShape).background(colors.quietFill)
            .clickable(enabled = onClick != null) { onClick?.invoke() }
            .padding(horizontal = 10.dp).testTag("composer-model"),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        Text(label, color = colors.ink, fontSize = 12.sp, fontWeight = FontWeight.Medium, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
        if (!detail.isNullOrBlank()) {
            Text(detail, color = colors.secondaryInk, fontSize = 11.sp, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.widthIn(max = 56.dp))
        }
        if (onClick != null) AppIcon(R.drawable.ic_chevron_down, null, Modifier.size(12.dp), colors.secondaryInk)
    }
}

// ComposerContextButton 显示上下文占用并打开详情。
@Composable
fun ComposerContextButton(usage: ContextUsage?, onClick: () -> Unit) {
    // 1. 给小环留出独立的点击区域。
    Box(
        Modifier.size(44.dp).clickable(onClick = onClick).semantics { contentDescription = "上下文用量" }.testTag("composer-context"),
        contentAlignment = Alignment.Center,
    ) { ContextUsageRing(usage, Modifier.size(18.dp)) }
}

@Composable
private fun ComposerRoundButton(icon: Int, label: String, tag: String, filled: Boolean, enabled: Boolean = true, onClick: () -> Unit) {
    val colors = LocalAppColors.current
    Box(Modifier.size(44.dp).clickable(enabled = enabled, onClick = onClick).testTag(tag), contentAlignment = Alignment.Center) {
        Box(
            Modifier.size(34.dp).clip(CircleShape).background(if (filled) colors.actionFill else colors.quietFill),
            contentAlignment = Alignment.Center,
        ) {
            AppIcon(icon, label, Modifier.size(18.dp), when {
                !enabled -> colors.disabledInk
                filled -> colors.actionInk
                else -> colors.ink
            })
        }
    }
}

@Composable
private fun ComposerAttachmentTile(attachment: ComposerAttachment, onRemove: () -> Unit) {
    val colors = LocalAppColors.current
    val file = attachment.file
    val isImage = attachment.mime.startsWith("image/")
    val bitmap = remember(attachment) {
        val bytes = file?.data
        if (!isImage || bytes == null) null else {
            val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
            BitmapFactory.decodeByteArray(bytes, 0, bytes.size, bounds)
            val options = BitmapFactory.Options().apply {
                while (maxOf(bounds.outWidth, bounds.outHeight) / inSampleSize.coerceAtLeast(1) > 256) {
                    inSampleSize = inSampleSize.coerceAtLeast(1) * 2
                }
            }
            BitmapFactory.decodeByteArray(bytes, 0, bytes.size, options)?.asImageBitmap()
        }
    }
    Box(Modifier.height(56.dp).widthIn(min = if (isImage) 56.dp else 130.dp, max = if (isImage) 56.dp else 164.dp)
        .clip(RoundedCornerShape(10.dp)).background(colors.quietFill)) {
        if (bitmap != null) {
            Image(bitmap, attachment.name, Modifier.size(56.dp), contentScale = ContentScale.Crop)
        } else {
            Row(Modifier.align(Alignment.CenterStart).padding(start = 8.dp, end = 24.dp),
                verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                AppIcon(if (isImage) R.drawable.ic_photo_library else R.drawable.ic_description, null, Modifier.size(16.dp), colors.secondaryInk)
                if (!isImage) Column {
                    Text(attachment.name, color = colors.ink, fontSize = 12.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    if (file != null) Text(android.text.format.Formatter.formatShortFileSize(LocalContext.current, file.data.size.toLong()), color = colors.secondaryInk, fontSize = 10.sp)
                }
            }
        }
        Box(Modifier.align(Alignment.TopEnd).padding(2.dp).size(20.dp).clip(CircleShape).background(colors.sheet)
            .clickable(onClick = onRemove), contentAlignment = Alignment.Center) {
            AppIcon(R.drawable.ic_close, "移除附件", Modifier.size(13.dp), colors.ink)
        }
    }
}
