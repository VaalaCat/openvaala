package cat.vaala.openvaala

import android.util.Base64
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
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
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.IconButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.OutlinedTextFieldDefaults
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cat.vaala.openvaala.client.ConnectionStatus
import cat.vaala.openvaala.client.RuntimeTransportException
import cat.vaala.openvaala.client.ServerEndpoint
import cat.vaala.openvaala.client.ServerLinkInput
import cat.vaala.openvaala.client.ServerProfile
import cat.vaala.openvaala.client.WorldLinkException
import cat.vaala.openvaala.client.WorldRoute
import cat.vaala.openvaala.client.WorldTarget
import cat.vaala.openvaala.client.parseServerLink
import java.net.URI
import kotlinx.coroutines.launch

// ServerManagerSheet 列出全部已保存服务器，展示连接状态、生效入口并提供显隐、编辑与新增入口。
@Composable
fun ServerManagerSheet(
    library: ServerLibrary,
    onSelectProfile: (String) -> Unit,
    onAddServer: () -> Unit,
    onEditServer: (ServerProfile) -> Unit,
    onDismiss: () -> Unit,
) {
    val colors = LocalAppColors.current
    val scope = rememberCoroutineScope()

    AppBottomSheet(onDismissRequest = onDismiss) {
        AppSheetHeader(
            title = "服务器",
            leadingContent = {
                IconButton(
                    onClick = onAddServer,
                    modifier = Modifier.testTag("add-server-button"),
                ) {
                    AppIcon(
                        resId = R.drawable.ic_add,
                        contentDescription = "添加服务器",
                        tint = colors.ink,
                    )
                }
            },
            trailingText = "完成",
            onTrailing = onDismiss,
        )

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            if (library.profiles.isEmpty()) {
                Text(
                    text = "还没有保存的服务器",
                    color = colors.secondaryInk,
                    fontSize = 14.sp,
                    modifier = Modifier.padding(vertical = 12.dp),
                )
            } else {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(16.dp))
                        .background(colors.canvas)
                        .border(0.5.dp, colors.hairline, RoundedCornerShape(16.dp)),
                ) {
                    library.profiles.forEachIndexed { index, profile ->
                        if (index > 0) {
                            HorizontalDivider(
                                thickness = 0.5.dp,
                                color = colors.hairline,
                                modifier = Modifier.padding(horizontal = 16.dp),
                            )
                        }
                        val status = library.getListStatus(profile.id)
                        val route = library.getWorldRoute(profile.id)
                        val isSelected = library.selectedProfileId == profile.id
                        val isVisible = !library.hiddenProfiles.contains(profile.id)
                        ServerProfileRow(
                            profile = profile,
                            status = status,
                            worldRoute = route,
                            isSelected = isSelected,
                            showVisibilitySwitch = library.profiles.size > 1,
                            isVisible = isVisible,
                            onSelect = {
                                onSelectProfile(profile.id)
                                onDismiss()
                            },
                            onToggleVisible = { library.toggleServerVisibility(profile.id) },
                            onReconnect = { scope.launch { library.getConnection(profile.id)?.reconnect() } },
                            onRetryList = { scope.launch { library.retryList(profile.id) } },
                            onEdit = { onEditServer(profile) },
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun ServerProfileRow(
    profile: ServerProfile,
    status: ServerListStatus,
    worldRoute: WorldRoute?,
    isSelected: Boolean,
    showVisibilitySwitch: Boolean,
    isVisible: Boolean,
    onSelect: () -> Unit,
    onToggleVisible: () -> Unit,
    onReconnect: () -> Unit,
    onRetryList: () -> Unit,
    onEdit: () -> Unit,
) {
    val colors = LocalAppColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clickable(onClick = onSelect)
            .padding(start = 16.dp, end = 8.dp, top = 12.dp, bottom = 12.dp)
            .testTag("server-row-${profile.id}"),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Box(
            modifier = Modifier
                .size(8.dp)
                .clip(CircleShape)
                .background(statusTint(status, colors)),
        )
        Column(
            modifier = Modifier.weight(1f),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Text(
                    text = profile.displayName,
                    color = colors.ink,
                    fontSize = 15.sp,
                    fontWeight = if (isSelected) FontWeight.SemiBold else FontWeight.Medium,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                if (isSelected) {
                    Text(
                        text = "当前",
                        color = colors.secondaryInk,
                        fontSize = 11.sp,
                        modifier = Modifier
                            .clip(RoundedCornerShape(6.dp))
                            .background(colors.quietFill)
                            .padding(horizontal = 6.dp, vertical = 2.dp),
                    )
                }
            }
            Text(
                text = status.title,
                color = colors.secondaryInk,
                fontSize = 12.sp,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            val endpointDetail = when {
                worldRoute != null -> "${worldRouteLabel(worldRoute)} ${worldRouteHost(worldRoute)}"
                profile.endpoint is ServerEndpoint.Direct ->
                    (profile.endpoint as ServerEndpoint.Direct).address
                else -> profile.endpointName
            }
            Text(
                text = endpointDetail,
                color = colors.secondaryInk,
                fontSize = 12.sp,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        if (status == ServerListStatus.Reconnecting) {
            TextButton(onClick = onReconnect, modifier = Modifier.testTag("server-reconnect-${profile.id}")) {
                Text("立即重连", color = colors.ink, fontSize = 12.sp)
            }
        } else if (status is ServerListStatus.ListFailed) {
            IconButton(onClick = onRetryList) {
                AppIcon(
                    resId = R.drawable.ic_refresh,
                    contentDescription = "重试列表",
                    modifier = Modifier.size(18.dp),
                    tint = colors.ink,
                )
            }
        }
        if (showVisibilitySwitch) {
            Switch(colors = appSwitchColors(),
                checked = isVisible,
                onCheckedChange = { onToggleVisible() },
                modifier = Modifier.testTag("server-visible-${profile.id}"),
            )
        }
        IconButton(
            onClick = onEdit,
            modifier = Modifier.testTag("server-edit-${profile.id}"),
        ) {
            AppIcon(
                resId = R.drawable.ic_edit,
                contentDescription = "编辑${profile.displayName}",
                modifier = Modifier.size(18.dp),
                tint = colors.secondaryInk,
            )
        }
    }
}

// ServerEditorSheet 编辑直连或 World 服务器，扫码、选图、粘贴统一交给 importServerLink 解析。
@Composable
fun ServerEditorSheet(
    library: ServerLibrary,
    editingProfile: ServerProfile?,
    onDismiss: () -> Unit,
    initialShowsScanner: Boolean = false,
    scannerRequestPermissionOnOpen: Boolean = true,
) {
    val colors = LocalAppColors.current
    val context = LocalContext.current
    val scope = rememberCoroutineScope()

    var name by remember(editingProfile) { mutableStateOf(editingProfile?.name.orEmpty()) }
    var address by remember(editingProfile) {
        mutableStateOf(
            when (val ep = editingProfile?.endpoint) {
                is ServerEndpoint.Direct -> ep.address
                else -> ""
            },
        )
    }
    var worldTarget by remember(editingProfile) {
        mutableStateOf((editingProfile?.endpoint as? ServerEndpoint.World)?.target)
    }
    var token by remember(editingProfile) { mutableStateOf("") }
    var allowsLocalPlaintext by remember(editingProfile) {
        mutableStateOf(editingProfile?.allowsLocalPlaintext ?: false)
    }
    var errorMessage by remember(editingProfile) { mutableStateOf<String?>(null) }
    var isTesting by remember(editingProfile) { mutableStateOf(false) }
    var testResult by remember(editingProfile) { mutableStateOf<ConnectionStatus?>(null) }
    var showsScanner by remember(editingProfile) { mutableStateOf(initialShowsScanner) }
    var confirmsDelete by remember(editingProfile) { mutableStateOf(false) }

    val existingProfile: ServerProfile? = remember(worldTarget, editingProfile, library.profiles) {
        val target = worldTarget ?: return@remember editingProfile
        val candidateId = ServerProfile(worldTarget = target, name = "", allowsLocalPlaintext = false).id
        library.profiles.firstOrNull { it.id == candidateId }
    }

    val canImport = editingProfile == null || editingProfile.endpoint is ServerEndpoint.World

    // 三个导入入口（扫码、相册、粘贴）统一调用此函数解析链接。
    fun importServerLink(rawText: String) {
        errorMessage = null
        testResult = null
        try {
            when (val parsed = parseServerLink(rawText)) {
                is ServerLinkInput.World -> {
                    val savedWorld = (editingProfile?.endpoint as? ServerEndpoint.World)?.target
                    if (savedWorld != null && !savedWorld.publicKey.contentEquals(parsed.target.publicKey)) {
                        errorMessage = "链接指向另一台服务器，请另行添加。"
                        return
                    }
                    val targetId = ServerProfile(worldTarget = parsed.target, name = "", allowsLocalPlaintext = false).id
                    val matched = library.profiles.firstOrNull { it.id == targetId }
                    if (worldTarget == null || !worldTarget!!.publicKey.contentEquals(parsed.target.publicKey)) {
                        name = matched?.name ?: parsed.target.displayName
                        allowsLocalPlaintext = matched?.allowsLocalPlaintext ?: false
                    }
                    worldTarget = parsed.target
                    address = ""
                    token = parsed.token.orEmpty()
                }
                is ServerLinkInput.Direct -> {
                    if (editingProfile != null && editingProfile.endpoint is ServerEndpoint.World) {
                        errorMessage = "当前正在编辑远程服务器，请使用远程访问链接。"
                        return
                    }
                    worldTarget = null
                    address = parsed.address
                    if (!parsed.token.isNullOrEmpty()) {
                        token = parsed.token!!
                    }
                }
            }
        } catch (error: WorldLinkException) {
            errorMessage = error.message ?: "无效的远程访问链接"
        } catch (error: RuntimeTransportException) {
            errorMessage = mapTransportError(error)
        } catch (error: Throwable) {
            errorMessage = error.message ?: "无法解析链接"
        }
    }

    val photoLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.PickVisualMedia(),
    ) { uri ->
        if (uri == null) return@rememberLauncherForActivityResult
        scope.launch {
            val decoded = decodeQrFromUri(context, uri)
            if (decoded != null) {
                importServerLink(decoded)
            } else {
                errorMessage = "未找到二维码，请重新选图。"
            }
        }
    }

    fun buildProfile(): ServerProfile {
        val target = worldTarget
        if (target != null) {
            return ServerProfile(
                worldTarget = target,
                name = name,
                allowsLocalPlaintext = allowsLocalPlaintext,
            )
        }
        val parsed = parseServerLink(address)
        val direct = parsed as? ServerLinkInput.Direct
            ?: throw RuntimeTransportException.InvalidAddress()
        return ServerProfile(
            address = direct.address,
            name = name,
            allowsLocalPlaintext = allowsLocalPlaintext,
        )
    }

    fun saveAndDismiss() {
        errorMessage = null
        try {
            val profile = buildProfile()
            library.save(profile, token.ifBlank { null })
            token = ""
            onDismiss()
        } catch (error: RuntimeTransportException) {
            errorMessage = mapTransportError(error)
        } catch (error: Throwable) {
            errorMessage = error.message ?: "保存失败"
        }
    }

    fun runConnectionTest() {
        if (isTesting) return
        errorMessage = null
        testResult = null
        val profile = try {
            buildProfile()
        } catch (error: RuntimeTransportException) {
            errorMessage = mapTransportError(error)
            return
        } catch (error: Throwable) {
            errorMessage = error.message ?: "服务器地址无效"
            return
        }
        isTesting = true
        scope.launch {
            try {
                val status = library.testConnection(profile, token)
                testResult = status
                errorMessage = when (status) {
                    ConnectionStatus.Connected -> null
                    ConnectionStatus.Unauthorized -> "访问令牌不正确。"
                    ConnectionStatus.UntrustedTarget -> ServerListStatus.UntrustedTarget.title
                    ConnectionStatus.Incompatible -> "服务器协议与当前版本不兼容。"
                    else -> if (worldTarget == null) {
                        "未能建立连接，请检查服务器地址与网络。"
                    } else {
                        "无法连接到远程服务器，请检查入口和网络。"
                    }
                }
            } catch (error: RuntimeTransportException) {
                errorMessage = mapTransportError(error)
            } catch (error: Throwable) {
                errorMessage = error.message ?: "测试连接失败"
            } finally {
                isTesting = false
            }
        }
    }

    val textFieldColors = OutlinedTextFieldDefaults.colors(
        focusedTextColor = colors.ink,
        unfocusedTextColor = colors.ink,
        disabledTextColor = colors.secondaryInk,
        cursorColor = colors.ink,
        focusedBorderColor = colors.ink,
        unfocusedBorderColor = colors.hairline,
        disabledBorderColor = colors.hairline,
        focusedLabelColor = colors.secondaryInk,
        unfocusedLabelColor = colors.secondaryInk,
        focusedContainerColor = colors.canvas,
        unfocusedContainerColor = colors.canvas,
        disabledContainerColor = colors.quietFill,
    )

    AppBottomSheet(
        onDismissRequest = {
            token = ""
            onDismiss()
        },
    ) {
        AppSheetHeader(
            title = if (editingProfile == null) "添加服务器" else "编辑服务器",
            leadingText = "取消",
            onLeading = {
                token = ""
                onDismiss()
            },
            trailingText = "保存",
            trailingEnabled = !isTesting,
            onTrailing = ::saveAndDismiss,
        )

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            if (worldTarget == null && canImport) {
                SectionCard(title = "远程访问或快捷导入") {
                    ImportActionRow(
                        iconRes = R.drawable.ic_qr_code_scanner,
                        title = "扫描二维码",
                        testTag = "editor-scan-qr",
                        enabled = !isTesting,
                        onClick = { showsScanner = true },
                    )
                    HorizontalDivider(thickness = 0.5.dp, color = colors.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                    ImportActionRow(
                        iconRes = R.drawable.ic_photo_library,
                        title = "从相册选择",
                        testTag = "editor-pick-photo",
                        enabled = !isTesting,
                        onClick = {
                            photoLauncher.launch(
                                PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly),
                            )
                        },
                    )
                    HorizontalDivider(thickness = 0.5.dp, color = colors.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                    ImportActionRow(
                        iconRes = R.drawable.ic_link,
                        title = "粘贴链接",
                        testTag = "editor-paste-link",
                        enabled = !isTesting,
                        onClick = {
                            val pasted = readClipboardText(context)
                            if (pasted.isNullOrBlank()) {
                                errorMessage = "剪贴板里没有可用的链接。"
                            } else {
                                importServerLink(pasted)
                            }
                        },
                    )
                }
            }

            SectionCard(title = if (worldTarget == null) "普通直连" else "确认远程服务器") {
                Column(
                    modifier = Modifier.padding(14.dp),
                    verticalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    OutlinedTextField(
                        value = name,
                        onValueChange = { name = it },
                        label = { Text("显示名称（可选）") },
                        placeholder = { Text(worldTarget?.displayName ?: "我的服务器", color = colors.disabledInk) },
                        singleLine = true,
                        colors = textFieldColors,
                        shape = RoundedCornerShape(12.dp),
                        modifier = Modifier
                            .fillMaxWidth()
                            .testTag("server-name-input"),
                    )

                    val currentWorld = worldTarget
                    if (currentWorld != null) {
                        WorldTargetSummaryCard(target = currentWorld)
                    } else {
                        OutlinedTextField(
                            value = address,
                            onValueChange = { input ->
                                testResult = null
                                errorMessage = null
                                if (input.contains("#world=") || Regex("""[?&#]world=""").containsMatchIn(input)) {
                                    importServerLink(input)
                                } else if (input.contains("token=")) {
                                    runCatching { parseServerLink(input) }.getOrNull()?.let { parsed ->
                                        if (parsed is ServerLinkInput.Direct) {
                                            address = parsed.address
                                            if (!parsed.token.isNullOrEmpty()) token = parsed.token!!
                                        } else {
                                            address = input
                                        }
                                    } ?: run { address = input }
                                } else {
                                    address = input
                                }
                            },
                            label = { Text("服务器地址") },
                            placeholder = { Text("wss://serve.example.com", color = colors.disabledInk) },
                            enabled = editingProfile == null,
                            singleLine = true,
                            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri),
                            colors = textFieldColors,
                            shape = RoundedCornerShape(12.dp),
                            modifier = Modifier
                                .fillMaxWidth()
                                .testTag("server-address-input"),
                        )
                    }

                    OutlinedTextField(
                        value = token,
                        onValueChange = {
                            token = it
                            if (!isTesting) testResult = null
                        },
                        label = { Text("访问令牌") },
                        placeholder = {
                            Text(
                                if (existingProfile == null) "请输入访问令牌" else "留空则保留已存令牌",
                                color = colors.disabledInk,
                            )
                        },
                        singleLine = true,
                        visualTransformation = PasswordVisualTransformation(),
                        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Password),
                        colors = textFieldColors,
                        shape = RoundedCornerShape(12.dp),
                        modifier = Modifier
                            .fillMaxWidth()
                            .testTag("server-token-input"),
                    )
                }
            }

            if (worldTarget != null || editingProfile == null) {
                SectionCard(title = "局域网安全选项") {
                    Column(
                        modifier = Modifier.padding(horizontal = 14.dp, vertical = 10.dp),
                        verticalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        Row(
                            modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween,
                        ) {
                            Text(
                                text = "允许局域网明文连接",
                                color = colors.ink,
                                fontSize = 15.sp,
                                modifier = Modifier.weight(1f),
                            )
                            Switch(colors = appSwitchColors(),
                                checked = allowsLocalPlaintext,
                                onCheckedChange = {
                                    allowsLocalPlaintext = it
                                    if (!isTesting) testResult = null
                                },
                                modifier = Modifier.testTag("server-allow-lan-switch"),
                            )
                        }
                        Text(
                            text = if (worldTarget == null) {
                                "公共网络请使用 wss。仅在信任此局域网时启用 ws。"
                            } else {
                                "只在信任此局域网时启用。无论经哪条入口拨号，对话始终端到端加密。"
                            },
                            color = colors.secondaryInk,
                            fontSize = 12.sp,
                        )
                    }
                }
            }

            SectionCard(title = null) {
                Column(
                    modifier = Modifier.padding(14.dp),
                    verticalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    val canTest = !isTesting && (worldTarget != null || address.isNotBlank())
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .heightIn(min = 48.dp)
                            .clip(RoundedCornerShape(12.dp))
                            .background(if (canTest) colors.quietFill else colors.quietFill.copy(alpha = 0.5f))
                            .clickable(enabled = canTest, onClick = ::runConnectionTest)
                            .padding(horizontal = 14.dp)
                            .testTag("server-test-connection"),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                    ) {
                        if (isTesting) {
                            CircularProgressIndicator(
                                modifier = Modifier.size(16.dp),
                                strokeWidth = 1.5.dp,
                                color = colors.ink,
                            )
                            Text("正在测试连接", color = colors.ink, fontSize = 15.sp)
                        } else {
                            AppIcon(
                                resId = R.drawable.ic_language,
                                contentDescription = null,
                                modifier = Modifier.size(18.dp),
                                tint = if (canTest) colors.ink else colors.disabledInk,
                            )
                            Text(
                                text = "测试连接",
                                color = if (canTest) colors.ink else colors.disabledInk,
                                fontSize = 15.sp,
                                fontWeight = FontWeight.Medium,
                            )
                        }
                    }

                    if (testResult == ConnectionStatus.Connected) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                            modifier = Modifier.testTag("server-test-success"),
                        ) {
                            AppIcon(
                                resId = R.drawable.ic_check_circle,
                                contentDescription = null,
                                modifier = Modifier.size(16.dp),
                                tint = colors.success,
                            )
                            Text("连接成功", color = colors.success, fontSize = 14.sp)
                        }
                    }
                    if (errorMessage != null) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                            modifier = Modifier.testTag("server-editor-error"),
                        ) {
                            AppIcon(
                                resId = R.drawable.ic_error_outline,
                                contentDescription = null,
                                modifier = Modifier.size(16.dp),
                                tint = colors.danger,
                            )
                            Text(errorMessage.orEmpty(), color = colors.danger, fontSize = 13.sp)
                        }
                    }
                }
            }

            if (worldTarget != null && editingProfile == null) {
                TextButton(
                    onClick = {
                        worldTarget = null
                        address = ""
                        token = ""
                        name = ""
                        allowsLocalPlaintext = false
                        errorMessage = null
                        testResult = null
                    },
                    modifier = Modifier.fillMaxWidth(),
                ) {
                    Text("改用普通直连", color = colors.secondaryInk, fontSize = 14.sp)
                }
            }

            if (editingProfile != null) {
                TextButton(
                    onClick = { confirmsDelete = true },
                    colors = ButtonDefaults.textButtonColors(contentColor = colors.danger),
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 48.dp)
                        .testTag("server-delete-button"),
                ) {
                    Text("删除服务器", color = colors.danger, fontSize = 15.sp, fontWeight = FontWeight.Medium)
                }
            }
        }
    }

    if (showsScanner) {
        ServerLinkScannerSheet(
            onImport = ::importServerLink,
            onDismiss = { showsScanner = false },
            requestPermissionOnOpen = scannerRequestPermissionOnOpen,
        )
    }

    if (confirmsDelete && editingProfile != null) {
        AlertDialog(
            onDismissRequest = { confirmsDelete = false },
            containerColor = colors.sheet,
            titleContentColor = colors.ink,
            textContentColor = colors.secondaryInk,
            title = { Text("删除服务器？") },
            text = { Text("将同时删除本机保存的访问令牌。") },
            confirmButton = {
                TextButton(
                    onClick = {
                        confirmsDelete = false
                        library.remove(editingProfile.id)
                        token = ""
                        onDismiss()
                    },
                ) {
                    Text("确认删除", color = colors.danger, fontWeight = FontWeight.SemiBold)
                }
            },
            dismissButton = {
                TextButton(onClick = { confirmsDelete = false }) {
                    Text("取消", color = colors.ink)
                }
            },
        )
    }
}

@Composable
private fun WorldTargetSummaryCard(target: WorldTarget) {
    val colors = LocalAppColors.current
    val fingerprint = remember(target.publicKey) {
        Base64.encodeToString(target.publicKey, Base64.URL_SAFE or Base64.NO_PADDING or Base64.NO_WRAP).take(8)
    }
    val entryCount = target.entries.directUrls.size + target.entries.relays.size
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(colors.quietFill)
            .padding(12.dp)
            .testTag("world-import-summary"),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text("远程目标", color = colors.secondaryInk, fontSize = 12.sp)
            Text(target.displayName, color = colors.ink, fontSize = 14.sp, fontWeight = FontWeight.Medium)
        }
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text("公钥指纹", color = colors.secondaryInk, fontSize = 12.sp)
            Text(
                text = fingerprint,
                color = colors.ink,
                fontSize = 14.sp,
                fontFamily = FontFamily.Monospace,
                modifier = Modifier.testTag("world-fingerprint"),
            )
        }
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text("可用入口", color = colors.secondaryInk, fontSize = 12.sp)
            Text(
                text = "$entryCount 个（直连 ${target.entries.directUrls.size}，中继 ${target.entries.relays.size}）",
                color = colors.ink,
                fontSize = 13.sp,
            )
        }
        target.entries.directUrls.take(2).forEach { url ->
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text("加密直连", color = colors.secondaryInk, fontSize = 12.sp)
                Text(endpointHost(url), color = colors.secondaryInk, fontSize = 12.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
        target.entries.relays.take(2).forEach { url ->
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text("中继入口", color = colors.secondaryInk, fontSize = 12.sp)
                Text(endpointHost(url), color = colors.secondaryInk, fontSize = 12.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
    }
}

@Composable
private fun SectionCard(
    title: String?,
    content: @Composable () -> Unit,
) {
    val colors = LocalAppColors.current
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        if (!title.isNullOrEmpty()) {
            Text(
                text = title,
                color = colors.secondaryInk,
                fontSize = 12.sp,
                fontWeight = FontWeight.Medium,
                modifier = Modifier.padding(start = 6.dp),
            )
        }
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(16.dp))
                .background(colors.canvas)
                .border(0.5.dp, colors.hairline, RoundedCornerShape(16.dp)),
        ) {
            content()
        }
    }
}

@Composable
private fun ImportActionRow(
    iconRes: Int,
    title: String,
    testTag: String,
    enabled: Boolean,
    onClick: () -> Unit,
) {
    val colors = LocalAppColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = 48.dp)
            .clickable(enabled = enabled, onClick = onClick)
            .padding(horizontal = 14.dp, vertical = 12.dp)
            .testTag(testTag),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        AppIcon(
            resId = iconRes,
            contentDescription = null,
            modifier = Modifier.size(20.dp),
            tint = if (enabled) colors.ink else colors.disabledInk,
        )
        Text(
            text = title,
            color = if (enabled) colors.ink else colors.disabledInk,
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

private fun statusTint(status: ServerListStatus, colors: AppColors): Color = when (status) {
    ServerListStatus.Connected -> colors.successIndicator
    ServerListStatus.Inactive, ServerListStatus.Loading -> colors.secondaryInk
    ServerListStatus.Unauthorized, ServerListStatus.UntrustedTarget -> colors.danger
    else -> colors.warning
}

internal fun worldRouteLabel(route: WorldRoute): String = when (route) {
    is WorldRoute.Direct -> "加密直连"
    is WorldRoute.Relay -> "中继实例"
}

internal fun worldRouteHost(route: WorldRoute): String = when (route) {
    is WorldRoute.Direct -> endpointHost(route.url)
    is WorldRoute.Relay -> endpointHost(route.instance)
}

internal fun endpointHost(rawUrl: String): String {
    val uri = runCatching { URI(rawUrl) }.getOrNull() ?: return "未知入口"
    val host = uri.host ?: return "未知入口"
    return if (uri.port > 0) "$host:${uri.port}" else host
}

private fun mapTransportError(error: RuntimeTransportException): String = when (error) {
    is RuntimeTransportException.InsecureAddress -> "公共地址必须使用 wss；局域网 ws 需显式允许。"
    is RuntimeTransportException.InvalidAddress -> "请输入不含令牌的 ws 或 wss 服务器地址。"
    is RuntimeTransportException.Unauthorized -> "访问令牌不正确。"
    is RuntimeTransportException.UntrustedTarget -> ServerListStatus.UntrustedTarget.title
}
