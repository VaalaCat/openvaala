package cat.vaala.openvaala

import android.content.Context
import android.content.Intent
import android.graphics.Color as AndroidColor
import android.os.Build
import android.util.Base64
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.pager.HorizontalPager
import androidx.compose.foundation.pager.rememberPagerState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.IconButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.compose.ui.window.DialogWindowProvider
import androidx.core.content.FileProvider
import androidx.core.view.WindowCompat
import coil3.compose.AsyncImage
import coil3.request.ImageRequest
import java.io.File
import java.net.URI
import java.security.MessageDigest
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import me.saket.telephoto.zoomable.coil3.ZoomableAsyncImage
import me.saket.telephoto.zoomable.rememberZoomableImageState
import okhttp3.OkHttpClient
import okhttp3.Request

@Immutable
data class ImageSource(
    val url: String,
    val alt: String = "消息图片",
)

// ImagePreviewThumbnail 渲染消息或工具结果中的单张图片缩略图，失败可点击重试。
@Composable
fun ImagePreviewThumbnail(
    source: ImageSource,
    onOpen: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val colors = LocalAppColors.current
    val context = LocalContext.current
    var attempt by remember(source.url) { mutableIntStateOf(0) }
    var failed by remember(source.url, attempt) { mutableStateOf(false) }
    var loading by remember(source.url, attempt) { mutableStateOf(true) }
    val model = remember(source.url, attempt) { decodeImageModel(source.url) }

    if (model == null || failed) {
        Row(
            modifier = modifier
                .clip(RoundedCornerShape(10.dp))
                .background(colors.quietFill)
                .clickable {
                    failed = false
                    loading = true
                    attempt += 1
                }
                .padding(horizontal = 12.dp, vertical = 10.dp)
                .testTag("image-preview-retry"),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            AppIcon(
                resId = R.drawable.ic_broken_image,
                contentDescription = null,
                modifier = Modifier.size(18.dp),
                tint = colors.secondaryInk,
            )
            Text("图片无法预览，点按重试", color = colors.secondaryInk, fontSize = 13.sp)
        }
        return
    }

    Box(
        modifier = modifier
            .sizeIn(minWidth = 72.dp, minHeight = 72.dp, maxWidth = 240.dp, maxHeight = 180.dp)
            .clip(RoundedCornerShape(10.dp))
            .background(colors.quietFill)
            .clickable(onClick = onOpen)
            .testTag("preview-image"),
        contentAlignment = Alignment.Center,
    ) {
        AsyncImage(
            model = ImageRequest.Builder(context)
                .data(model)
                .build(),
            contentDescription = source.alt,
            contentScale = ContentScale.Fit,
            onLoading = { loading = true },
            onSuccess = {
                loading = false
                failed = false
            },
            onError = {
                loading = false
                failed = true
            },
            modifier = Modifier.sizeIn(maxWidth = 240.dp, maxHeight = 180.dp),
        )
        if (loading) {
            CircularProgressIndicator(
                modifier = Modifier.size(18.dp),
                strokeWidth = 1.5.dp,
                color = colors.secondaryInk,
            )
        }
    }
}

// ImageGalleryDialog 提供全屏多图分页、telephoto 缩放平移、加载重试与 FileProvider 分享。
@Composable
fun ImageGalleryDialog(
    images: List<ImageSource>,
    initialIndex: Int,
    onDismiss: () -> Unit,
) {
    if (images.isEmpty()) return
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val safeIndex = initialIndex.coerceIn(0, images.lastIndex)
    val pagerState = rememberPagerState(initialPage = safeIndex, pageCount = { images.size })
    var shareError by remember { mutableStateOf<String?>(null) }

    Dialog(
        onDismissRequest = onDismiss,
        properties = DialogProperties(
            usePlatformDefaultWidth = false,
            decorFitsSystemWindows = false,
        ),
    ) {
        val view = LocalView.current
        val dialogWindow = (view.parent as? DialogWindowProvider)?.window
        DisposableEffect(dialogWindow, view) {
            // 1. 设置全屏预览窗口的透明系统栏和浅色图标。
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
                    isAppearanceLightStatusBars = false
                    isAppearanceLightNavigationBars = false
                }
            }
            onDispose {}
        }

        Box(
            modifier = Modifier
                .fillMaxSize()
                .background(Color.Black)
                .testTag("image-gallery-fullscreen"),
        ) {
            HorizontalPager(
                state = pagerState,
                modifier = Modifier.fillMaxSize(),
            ) { page ->
                GalleryZoomablePage(source = images[page])
            }

            // 顶栏：左侧分享，右侧关闭
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .statusBarsPadding()
                    .padding(horizontal = 8.dp, vertical = 8.dp)
                    .align(Alignment.TopCenter),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                IconButton(
                    onClick = {
                        shareError = null
                        val current = images[pagerState.currentPage]
                        scope.launch {
                            val ok = shareImageViaFileProvider(context, current)
                            if (!ok) shareError = "分享失败，请重试"
                        }
                    },
                    modifier = Modifier.testTag("gallery-share-button"),
                ) {
                    AppIcon(
                        resId = R.drawable.ic_share,
                        contentDescription = "分享图片",
                        tint = Color.White,
                    )
                }

                IconButton(
                    onClick = onDismiss,
                    modifier = Modifier.testTag("gallery-close-button"),
                ) {
                    AppIcon(
                        resId = R.drawable.ic_close,
                        contentDescription = "关闭预览",
                        tint = Color.White,
                    )
                }
            }

            Column(
                modifier = Modifier
                    .align(Alignment.BottomCenter)
                    .navigationBarsPadding()
                    .padding(bottom = 16.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                if (shareError != null) {
                    Text(
                        text = shareError.orEmpty(),
                        color = Color(0xFFFF453A),
                        fontSize = 13.sp,
                    )
                }
                if (images.size > 1) {
                    Text(
                        text = "${pagerState.currentPage + 1} / ${images.size}",
                        color = Color.White,
                        fontSize = 13.sp,
                        modifier = Modifier
                            .clip(CircleShape)
                            .background(Color.Black.copy(alpha = 0.65f))
                            .padding(horizontal = 14.dp, vertical = 6.dp)
                            .testTag("gallery-page-indicator"),
                    )
                }
            }
        }
    }
}

@Composable
private fun GalleryZoomablePage(source: ImageSource) {
    val context = LocalContext.current
    var attempt by remember(source.url) { mutableIntStateOf(0) }
    var failed by remember(source.url, attempt) { mutableStateOf(false) }
    val model = remember(source.url, attempt) { decodeImageModel(source.url) }
    val zoomableState = rememberZoomableImageState()

    Box(
        modifier = Modifier.fillMaxSize(),
        contentAlignment = Alignment.Center,
    ) {
        if (model == null || failed) {
            Column(
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                AppIcon(
                    resId = R.drawable.ic_broken_image,
                    contentDescription = null,
                    modifier = Modifier.size(32.dp),
                    tint = Color.White.copy(alpha = 0.7f),
                )
                Text("图片无法预览", color = Color.White, fontSize = 15.sp)
                TextButton(
                    onClick = {
                        failed = false
                        attempt += 1
                    },
                ) {
                    Text("重试", color = Color.White)
                }
            }
        } else {
            ZoomableAsyncImage(
                model = ImageRequest.Builder(context)
                    .data(model)
                    .listener(onError = { _, _ -> failed = true })
                    .build(),
                contentDescription = source.alt,
                state = zoomableState,
                modifier = Modifier.fillMaxSize().testTag("fullscreen-image"),
            )
        }
    }
}

// 解析图片数据源：支持内联 data URL (<= 15 MiB) 与无凭据 https 外链。
internal fun decodeImageModel(source: String): Any? {
    val trimmed = source.trim()
    if (trimmed.isEmpty()) return null
    val lower = trimmed.lowercase()
    if (lower.startsWith("data:image/")) {
        val marker = lower.indexOf(";base64,")
        if (marker == -1) return null
        val b64 = trimmed.substring(marker + ";base64,".length)
        if (b64.length > MAX_IMAGE_BYTES * 4 / 3 + 8) return null
        return runCatching { Base64.decode(b64, Base64.DEFAULT) }
            .getOrNull()
            ?.takeIf { it.isNotEmpty() && it.size <= MAX_IMAGE_BYTES }
    }
    val uri = runCatching { URI(trimmed) }.getOrNull() ?: return null
    if (uri.scheme?.lowercase() != "https" || uri.rawUserInfo != null) return null
    return trimmed
}

private suspend fun shareImageViaFileProvider(context: Context, source: ImageSource): Boolean =
    withContext(Dispatchers.IO) {
        val bytes = when (val model = decodeImageModel(source.url)) {
            is ByteArray -> model
            is String -> runCatching {
                val client = OkHttpClient.Builder().followRedirects(false).followSslRedirects(false).build()
                client.newCall(Request.Builder().url(model).build()).execute().use { resp ->
                    if (!resp.isSuccessful) return@use null
                    val body = resp.body?.bytes() ?: return@use null
                    if (body.size > MAX_IMAGE_BYTES) null else body
                }
            }.getOrNull()
            else -> null
        } ?: return@withContext false

        val extension = detectImageExtension(source.url, bytes)
        val mime = when (extension) {
            "jpg" -> "image/jpeg"
            "webp" -> "image/webp"
            "gif" -> "image/gif"
            else -> "image/png"
        }
        val dir = File(context.cacheDir, "shared-images").apply { mkdirs() }
        val hash = MessageDigest.getInstance("SHA-256").digest(bytes).take(8).joinToString("") { "%02x".format(it) }
        val file = File(dir, "image-$hash.$extension")
        file.writeBytes(bytes)
        val uri = FileProvider.getUriForFile(context, "${context.packageName}.fileprovider", file)
        val intent = Intent(Intent.ACTION_SEND).apply {
            type = mime
            putExtra(Intent.EXTRA_STREAM, uri)
            addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
        }
        withContext(Dispatchers.Main) {
            runCatching {
                context.startActivity(Intent.createChooser(intent, "分享图片").addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                true
            }.getOrDefault(false)
        }
    }

private fun detectImageExtension(url: String, bytes: ByteArray): String {
    if (bytes.size >= 3 && bytes[0] == 0xFF.toByte() && bytes[1] == 0xD8.toByte()) return "jpg"
    if (bytes.size >= 4 && bytes[0] == 'G'.code.toByte() && bytes[1] == 'I'.code.toByte()) return "gif"
    if (bytes.size >= 12 && String(bytes, 0, 4) == "RIFF" && String(bytes, 8, 4) == "WEBP") return "webp"
    val lower = url.lowercase()
    return when {
        lower.contains("image/jpeg") || lower.endsWith(".jpg") || lower.endsWith(".jpeg") -> "jpg"
        lower.contains("image/webp") || lower.endsWith(".webp") -> "webp"
        lower.contains("image/gif") || lower.endsWith(".gif") -> "gif"
        else -> "png"
    }
}

private const val MAX_IMAGE_BYTES = 15 * 1024 * 1024
