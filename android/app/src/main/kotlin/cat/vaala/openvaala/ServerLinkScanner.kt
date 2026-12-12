package cat.vaala.openvaala

import android.Manifest
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Matrix
import android.net.Uri
import android.provider.Settings
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.camera.core.CameraSelector
import androidx.camera.core.ImageAnalysis
import androidx.camera.core.ImageProxy
import androidx.camera.core.Preview
import androidx.camera.lifecycle.ProcessCameraProvider
import androidx.camera.view.PreviewView
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.core.content.ContextCompat
import androidx.exifinterface.media.ExifInterface
import androidx.lifecycle.compose.LocalLifecycleOwner
import com.google.zxing.BarcodeFormat
import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.PlanarYUVLuminanceSource
import com.google.zxing.RGBLuminanceSource
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.qrcode.QRCodeReader
import java.io.ByteArrayInputStream
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

// ServerLinkScannerSheet 提供 CameraX 扫码、从相册识别二维码与粘贴链接三个导入入口。
@Composable
fun ServerLinkScannerSheet(
    onImport: (String) -> Unit,
    onDismiss: () -> Unit,
    requestPermissionOnOpen: Boolean = true,
) {
    val colors = LocalAppColors.current
    val context = LocalContext.current
    val scope = rememberCoroutineScope()

    val hasCameraFeature = remember(context) {
        context.packageManager.hasSystemFeature(PackageManager.FEATURE_CAMERA_ANY)
    }
    var hasCameraPermission by remember {
        mutableStateOf(
            ContextCompat.checkSelfPermission(context, Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED,
        )
    }
    var permissionRequested by remember { mutableStateOf(false) }
    var cameraError by remember { mutableStateOf<String?>(null) }
    var photoError by remember { mutableStateOf<String?>(null) }
    var delivered by remember { mutableStateOf(false) }

    fun deliverOnce(raw: String) {
        if (delivered) return
        val trimmed = raw.trim()
        if (trimmed.isEmpty()) return
        delivered = true
        onImport(trimmed)
        onDismiss()
    }

    val permissionLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.RequestPermission(),
    ) { granted ->
        permissionRequested = true
        hasCameraPermission = granted
        if (!granted) {
            cameraError = "未允许访问相机"
        }
    }

    val photoPickerLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.PickVisualMedia(),
    ) { uri ->
        if (uri == null) return@rememberLauncherForActivityResult
        photoError = null
        scope.launch {
            val decoded = decodeQrFromUri(context, uri)
            if (decoded != null) {
                deliverOnce(decoded)
            } else {
                photoError = "未找到二维码，请重新选图。"
            }
        }
    }

    LaunchedEffect(hasCameraFeature, hasCameraPermission, requestPermissionOnOpen) {
        if (!hasCameraFeature) {
            cameraError = "此设备没有可用相机"
        } else if (!hasCameraPermission && requestPermissionOnOpen && !permissionRequested) {
            permissionLauncher.launch(Manifest.permission.CAMERA)
        } else if (!hasCameraPermission) {
            cameraError = "未允许访问相机"
        }
    }

    val unavailableReason: String? = when {
        !hasCameraFeature -> "此设备没有可用相机"
        !hasCameraPermission -> cameraError ?: "未允许访问相机"
        cameraError != null -> cameraError
        else -> null
    }

    AppBottomSheet(onDismissRequest = onDismiss) {
        AppSheetHeader(
            title = "扫描二维码",
            leadingText = "取消",
            onLeading = onDismiss,
        )
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            if (unavailableReason != null) {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(16.dp))
                        .background(colors.canvas)
                        .border(0.5.dp, colors.hairline, RoundedCornerShape(16.dp))
                        .padding(20.dp)
                        .testTag("scanner-unavailable"),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    AppIcon(
                        resId = R.drawable.ic_qr_code_scanner,
                        contentDescription = null,
                        modifier = Modifier.size(32.dp),
                        tint = colors.secondaryInk,
                    )
                    Text(
                        text = unavailableReason,
                        color = colors.ink,
                        fontSize = 16.sp,
                        fontWeight = FontWeight.SemiBold,
                        textAlign = TextAlign.Center,
                    )
                    Text(
                        text = "仍然可以从相册选择二维码或粘贴链接导入。",
                        color = colors.secondaryInk,
                        fontSize = 14.sp,
                        textAlign = TextAlign.Center,
                    )
                }
            } else {
                CameraQrPreview(
                    onDecoded = ::deliverOnce,
                    onUnavailable = { cameraError = "相机暂时不可用" },
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(240.dp)
                        .clip(RoundedCornerShape(16.dp)),
                )
                Text(
                    text = "将二维码放入取景范围",
                    color = colors.secondaryInk,
                    fontSize = 14.sp,
                    textAlign = TextAlign.Center,
                    modifier = Modifier.fillMaxWidth(),
                )
            }

            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(16.dp))
                    .background(colors.canvas)
                    .border(0.5.dp, colors.hairline, RoundedCornerShape(16.dp)),
            ) {
                ScannerActionRow(
                    iconRes = R.drawable.ic_photo_library,
                    title = "从相册选择",
                    testTag = "scanner-pick-photo",
                    onClick = {
                        photoError = null
                        photoPickerLauncher.launch(
                            PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly),
                        )
                    },
                )
                HorizontalDivider(thickness = 0.5.dp, color = colors.hairline, modifier = Modifier.padding(horizontal = 16.dp))
                ScannerActionRow(
                    iconRes = R.drawable.ic_link,
                    title = "粘贴链接",
                    testTag = "scanner-paste-link",
                    onClick = {
                        val pasted = readClipboardText(context)
                        if (pasted.isNullOrBlank()) {
                            photoError = "剪贴板里没有可用的链接。"
                        } else {
                            deliverOnce(pasted)
                        }
                    },
                )
                if (unavailableReason != null && hasCameraFeature) {
                    HorizontalDivider(thickness = 0.5.dp, color = colors.hairline, modifier = Modifier.padding(horizontal = 16.dp))
                    ScannerActionRow(
                        iconRes = R.drawable.ic_settings,
                        title = "前往设置",
                        testTag = "scanner-open-settings",
                        onClick = {
                            val intent = Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS).apply {
                                data = Uri.fromParts("package", context.packageName, null)
                                addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                            }
                            runCatching { context.startActivity(intent) }
                        },
                    )
                }
            }

            if (photoError != null) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    AppIcon(
                        resId = R.drawable.ic_error_outline,
                        contentDescription = null,
                        modifier = Modifier.size(16.dp),
                        tint = colors.danger,
                    )
                    Text(
                        text = photoError.orEmpty(),
                        color = colors.danger,
                        fontSize = 13.sp,
                    )
                }
            }
        }
    }
}

@Composable
private fun ScannerActionRow(
    iconRes: Int,
    title: String,
    testTag: String,
    onClick: () -> Unit,
) {
    val colors = LocalAppColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = 48.dp)
            .clickable(onClick = onClick)
            .padding(horizontal = 16.dp, vertical = 12.dp)
            .testTag(testTag),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        AppIcon(
            resId = iconRes,
            contentDescription = null,
            modifier = Modifier.size(20.dp),
            tint = colors.ink,
        )
        Text(
            text = title,
            color = colors.ink,
            fontSize = 15.sp,
            modifier = Modifier.weight(1f),
        )
        AppIcon(
            resId = R.drawable.ic_chevron_right,
            contentDescription = null,
            modifier = Modifier.size(18.dp),
            tint = colors.secondaryInk,
        )
    }
}

@Composable
private fun CameraQrPreview(
    onDecoded: (String) -> Unit,
    onUnavailable: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val context = LocalContext.current
    val lifecycleOwner = LocalLifecycleOwner.current
    val analysisExecutor = remember { Executors.newSingleThreadExecutor() }
    val found = remember { AtomicBoolean(false) }
    val previewView = remember { PreviewView(context) }

    DisposableEffect(lifecycleOwner) {
        val providerFuture = ProcessCameraProvider.getInstance(context)
        val mainExecutor = ContextCompat.getMainExecutor(context)
        var boundProvider: ProcessCameraProvider? = null
        providerFuture.addListener(
            {
                try {
                    val provider = providerFuture.get()
                    boundProvider = provider
                    val preview = Preview.Builder().build().also {
                        it.surfaceProvider = previewView.surfaceProvider
                    }
                    val analysis = ImageAnalysis.Builder()
                        .setBackpressureStrategy(ImageAnalysis.STRATEGY_KEEP_ONLY_LATEST)
                        .build()
                    val reader = QRCodeReader()
                    analysis.setAnalyzer(analysisExecutor) { proxy ->
                        try {
                            if (found.get()) return@setAnalyzer
                            val text = decodeQrFromYPlane(proxy, reader)
                            if (!text.isNullOrEmpty() && found.compareAndSet(false, true)) {
                                mainExecutor.execute { onDecoded(text) }
                            }
                        } finally {
                            proxy.close()
                        }
                    }
                    provider.unbindAll()
                    provider.bindToLifecycle(
                        lifecycleOwner,
                        CameraSelector.DEFAULT_BACK_CAMERA,
                        preview,
                        analysis,
                    )
                } catch (_: Throwable) {
                    onUnavailable()
                }
            },
            mainExecutor,
        )
        onDispose {
            boundProvider?.unbindAll()
            analysisExecutor.shutdown()
        }
    }

    AndroidView(
        factory = { previewView },
        modifier = modifier,
    )
}

private fun decodeQrFromYPlane(proxy: ImageProxy, reader: QRCodeReader): String? {
    val plane = proxy.planes.firstOrNull() ?: return null
    val buffer = plane.buffer
    val bytes = ByteArray(buffer.remaining())
    buffer.get(bytes)
    val rowStride = plane.rowStride
    val width = proxy.width
    val height = proxy.height
    val yData = if (rowStride == width) {
        bytes
    } else {
        ByteArray(width * height).also { compact ->
            for (row in 0 until height) {
                val srcOffset = row * rowStride
                val copyLen = minOf(width, bytes.size - srcOffset)
                if (copyLen > 0) {
                    System.arraycopy(bytes, srcOffset, compact, row * width, copyLen)
                }
            }
        }
    }
    val source = PlanarYUVLuminanceSource(yData, width, height, 0, 0, width, height, false)
    val bitmap = BinaryBitmap(HybridBinarizer(source))
    return try {
        reader.decode(bitmap).text
    } catch (_: Throwable) {
        null
    } finally {
        reader.reset()
    }
}

// 从选中的图片 URI 读取并按 EXIF 旋转后识别第一个二维码。
suspend fun decodeQrFromUri(context: Context, uri: Uri): String? = withContext(Dispatchers.IO) {
    val bytes = runCatching {
        context.contentResolver.openInputStream(uri)?.use { it.readBytes() }
    }.getOrNull() ?: return@withContext null
    decodeQrFromBytes(bytes)
}

internal fun decodeQrFromBytes(bytes: ByteArray): String? {
    // 1. 按采样率限制解码尺寸避免大图 OOM。
    val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    BitmapFactory.decodeByteArray(bytes, 0, bytes.size, bounds)
    if (bounds.outWidth <= 0 || bounds.outHeight <= 0) return null
    var sampleSize = 1
    val maxSide = maxOf(bounds.outWidth, bounds.outHeight)
    while (maxSide / sampleSize > 2048) {
        sampleSize *= 2
    }
    val decoded = BitmapFactory.decodeByteArray(
        bytes,
        0,
        bytes.size,
        BitmapFactory.Options().apply { inSampleSize = sampleSize },
    ) ?: return null

    // 2. 应用 EXIF 方向旋转后使用 ZXing TRY_HARDER 解码。
    val orientation = runCatching {
        ExifInterface(ByteArrayInputStream(bytes)).getAttributeInt(
            ExifInterface.TAG_ORIENTATION,
            ExifInterface.ORIENTATION_NORMAL,
        )
    }.getOrDefault(ExifInterface.ORIENTATION_NORMAL)
    val bitmap = rotateBitmapByExif(decoded, orientation)
    try {
        val width = bitmap.width
        val height = bitmap.height
        val pixels = IntArray(width * height)
        bitmap.getPixels(pixels, 0, width, 0, 0, width, height)
        val source = RGBLuminanceSource(width, height, pixels)
        val binary = BinaryBitmap(HybridBinarizer(source))
        val hints = mapOf(
            DecodeHintType.TRY_HARDER to true,
            DecodeHintType.POSSIBLE_FORMATS to listOf(BarcodeFormat.QR_CODE),
        )
        return runCatching { QRCodeReader().decode(binary, hints).text }.getOrNull()
    } finally {
        if (bitmap !== decoded) bitmap.recycle()
        decoded.recycle()
    }
}

private fun rotateBitmapByExif(bitmap: Bitmap, orientation: Int): Bitmap {
    val matrix = Matrix()
    when (orientation) {
        ExifInterface.ORIENTATION_ROTATE_90 -> matrix.postRotate(90f)
        ExifInterface.ORIENTATION_ROTATE_180 -> matrix.postRotate(180f)
        ExifInterface.ORIENTATION_ROTATE_270 -> matrix.postRotate(270f)
        ExifInterface.ORIENTATION_FLIP_HORIZONTAL -> matrix.postScale(-1f, 1f)
        ExifInterface.ORIENTATION_FLIP_VERTICAL -> matrix.postScale(1f, -1f)
        else -> return bitmap
    }
    return Bitmap.createBitmap(bitmap, 0, 0, bitmap.width, bitmap.height, matrix, true)
}

fun readClipboardText(context: Context): String? {
    val clipboard = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return null
    val clip = clipboard.primaryClip ?: return null
    if (clip.itemCount <= 0) return null
    return clip.getItemAt(0).coerceToText(context)?.toString()
}
