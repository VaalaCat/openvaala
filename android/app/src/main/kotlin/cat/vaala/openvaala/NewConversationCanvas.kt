package cat.vaala.openvaala

import android.content.Context
import androidx.compose.ui.platform.LocalContext
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.IconButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.OutlinedTextFieldDefaults
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cat.vaala.openvaala.client.ConnectionStatus
import cat.vaala.openvaala.client.RuntimeConnection
import cat.vaala.openvaala.protocol.AgentInfo
import cat.vaala.openvaala.protocol.AgentOptionsRequest
import cat.vaala.openvaala.protocol.AgentType
import cat.vaala.openvaala.client.uploadConversationAttachment
import cat.vaala.openvaala.protocol.Conversation
import cat.vaala.openvaala.protocol.CreateConversationParams
import cat.vaala.openvaala.protocol.EmptyParams
import cat.vaala.openvaala.protocol.ExecutorSettings
import cat.vaala.openvaala.protocol.ExternalOptionSelection
import cat.vaala.openvaala.protocol.ExternalOptions
import cat.vaala.openvaala.protocol.ExternalSessionInfo
import cat.vaala.openvaala.protocol.ExternalSessionPreview
import cat.vaala.openvaala.protocol.ExternalSessionRequest
import cat.vaala.openvaala.protocol.ExternalSessionsRequest
import cat.vaala.openvaala.protocol.ForkConversationParams
import cat.vaala.openvaala.protocol.ImportSessionRequest
import cat.vaala.openvaala.protocol.ListExecutorsParams
import cat.vaala.openvaala.protocol.ListSkillsParams
import cat.vaala.openvaala.protocol.ListModelsParams
import cat.vaala.openvaala.protocol.ModelList
import cat.vaala.openvaala.protocol.ModelRef
import cat.vaala.openvaala.protocol.ModelSelection
import cat.vaala.openvaala.protocol.ResolveDirectoryParams
import cat.vaala.openvaala.protocol.RuntimeMethods
import cat.vaala.openvaala.protocol.SessionInputMode
import cat.vaala.openvaala.protocol.SubmitInputParams
import cat.vaala.openvaala.protocol.TurnID
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

data class NewConversationDraft(
    val forkSource: ConversationRoute? = null,
    val beforeTurnId: TurnID? = null,
    val crossAgent: Boolean = false,
    val initialText: String? = null,
)

internal class PendingFirstSubmission(
    val route: ConversationRoute,
    val message: ComposerSubmission,
    val draft: ComposerState,
)

// NewConversationCanvas 提供空白新对话画布、环境胶囊、ACP 外部选项校验、外部会话导入与首条失败重试。
@Composable
fun NewConversationCanvas(
    library: ServerLibrary,
    draft: NewConversationDraft = NewConversationDraft(),
    onCreated: (ConversationRoute, RuntimeConnection, ComposerState?) -> Unit,
    onOpenDrawer: () -> Unit = {},
    onCancelFork: () -> Unit = {},
    initialShowsWorkLocation: Boolean = false,
    initialShowsImport: Boolean = false,
    initialComposerFocused: Boolean = false,
) {
    val colors = LocalAppColors.current
    val profileId = library.selectedProfileId
    val connection = profileId?.let { library.getConnection(it) }
    val serverId = profileId?.let { library.getServerId(it) }

    if (profileId == null || connection == null || serverId == null) {
        Column(
            modifier = Modifier
                .fillMaxSize()
                .background(colors.canvas)
                .statusBarsPadding(),
        ) {
            NewCanvasTopBar(onOpenDrawer = onOpenDrawer)
            Column(
                modifier = Modifier
                    .fillMaxSize()
                    .padding(24.dp),
                verticalArrangement = Arrangement.Center,
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                Text("OpenVaala", color = colors.ink, fontSize = 31.sp, fontWeight = FontWeight.SemiBold)
                Spacer(Modifier.height(12.dp))
                val status = profileId?.let { library.getStatus(it) }
                if (status != null && status != ConnectionStatus.Connecting) {
                    Text("服务器未连接", color = colors.secondaryInk, fontSize = 14.sp)
                } else {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        CircularProgressIndicator(modifier = Modifier.size(16.dp), strokeWidth = 1.5.dp, color = colors.ink)
                        Text("正在连接服务器", color = colors.secondaryInk, fontSize = 14.sp)
                    }
                }
            }
        }
        return
    }

    ConnectedNewConversationCanvas(
        library = library,
        draft = draft,
        connection = connection,
        serverId = serverId,
        profileId = profileId,
        connected = library.getStatus(profileId) == ConnectionStatus.Connected,
        onOpenDrawer = onOpenDrawer,
        onCancelFork = onCancelFork,
        onCreated = onCreated,
        initialShowsWorkLocation = initialShowsWorkLocation,
        initialShowsImport = initialShowsImport,
        initialComposerFocused = initialComposerFocused,
    )
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ConnectedNewConversationCanvas(
    library: ServerLibrary,
    draft: NewConversationDraft,
    connection: RuntimeConnection,
    serverId: String,
    profileId: String,
    connected: Boolean,
    onOpenDrawer: () -> Unit,
    onCancelFork: () -> Unit,
    onCreated: (ConversationRoute, RuntimeConnection, ComposerState?) -> Unit,
    initialShowsWorkLocation: Boolean,
    initialShowsImport: Boolean,
    initialComposerFocused: Boolean,
) {
    val colors = LocalAppColors.current
    val scope = rememberCoroutineScope()

    var agents by remember(profileId) { mutableStateOf<List<AgentInfo>>(emptyList()) }
    var location by remember(profileId) { mutableStateOf(WorkLocation(emptyList(), null, emptyList(), "")) }
    var agentName by remember(profileId) { mutableStateOf("") }
    var models by remember(profileId) { mutableStateOf<ModelList?>(null) }
    var externalOptions by remember(profileId) { mutableStateOf<ExternalOptions?>(null) }
    var externalOptionsReadyKey by remember(profileId) { mutableStateOf<String?>(null) }
    var optionsError by remember(profileId) { mutableStateOf<String?>(null) }
    var catalogError by remember(profileId) { mutableStateOf<String?>(null) }
    var catalogReload by remember(profileId) { mutableIntStateOf(0) }
    var optionsReload by remember(profileId) { mutableIntStateOf(0) }
    var selections by remember(profileId) { mutableStateOf<List<ExternalOptionSelection>>(emptyList()) }

    val pendingRetry = library.pendingFirstSubmissions[serverId]
    var sendInProgress by remember(profileId) { mutableStateOf(false) }
    var sendError by remember(profileId) { mutableStateOf<String?>(null) }

    var showsModelSheet by remember { mutableStateOf(false) }
    var selectedModel by remember(agentName) { mutableStateOf<ModelSelection?>(null) }
    var showsServerMenu by remember { mutableStateOf(false) }
    var showsAgentMenu by remember { mutableStateOf(false) }
    var showsExecutorMenu by remember { mutableStateOf(false) }
    var showsDirectorySheet by remember { mutableStateOf(initialShowsWorkLocation) }
    var showsImportSheet by remember { mutableStateOf(initialShowsImport) }
    var composerFocused by remember { mutableStateOf(initialComposerFocused) }
    val imeVisible = WindowInsets.ime.getBottom(LocalDensity.current) > 0
    val brandCollapsed = initialComposerFocused || (composerFocused && imeVisible)

    val context = LocalContext.current
    val composerState = remember(serverId, draft.forkSource?.conversationId, draft.beforeTurnId) {
        pendingRetry?.draft ?: ComposerState(
            initialText = draft.initialText.orEmpty(),
            placeholder = "输入首条消息开始新对话",
            draftPreferences = context.getSharedPreferences("composer_drafts", Context.MODE_PRIVATE),
            draftKey = "$serverId/new",
        ).apply { draft.initialText?.let { text = it } }
    }

    val isExternal = agents.firstOrNull { it.name == agentName }?.let { it.type != AgentType.Native } == true
    val selectedDirectory = location.directoryInput.ifEmpty { null } ?: location.rootDirectory
    val optionsKey = "$agentName:${location.executorId}:${selectedDirectory.orEmpty()}:$optionsReload"

    val optionsLocked = sendInProgress || pendingRetry != null
    val canCreateAndSend = connected &&
        !sendInProgress &&
        pendingRetry == null &&
        agentName.isNotEmpty() &&
        location.executorId.isNotEmpty() &&
        (!isExternal || (externalOptionsReadyKey == optionsKey && optionsError == null))

    composerState.isBusy = sendInProgress
    composerState.canSendOverride = canCreateAndSend

    val wantsSlash = composerState.text.startsWith('/')
    LaunchedEffect(connection, wantsSlash, agentName, location, connected) {
        if (!wantsSlash || !connected || agentName.isEmpty()) return@LaunchedEffect
        composerState.slashCandidates = try {
            connection.call(RuntimeMethods.skillList, ListSkillsParams(
                agentName = agentName,
                executorSettings = ExecutorSettings(defaultExecutorID = location.executorId,
                    workspaceDirectories = selectedDirectory?.let { mapOf(location.executorId to it) }),
            )).orEmpty().map { ComposerSlashCandidate("/${it.name.trimStart('/')}", it.description) }
        } catch (error: CancellationException) {
            throw error
        } catch (_: Exception) {
            emptyList()
        }
    }

    // 加载 Agent 与执行环境列表，沿用上次环境设置。
    LaunchedEffect(profileId, connected, catalogReload, draft.forkSource, draft.crossAgent) {
        if (!connected) return@LaunchedEffect
        catalogError = null
        try {
            val (agentsRes, execRes) = coroutineScope {
                val a = async { connection.call(RuntimeMethods.agentList, EmptyParams) }
                val e = async { connection.call(RuntimeMethods.executorList, ListExecutorsParams()) }
                a.await() to e.await()
            }
            val loadedAgents = agentsRes.agents.orEmpty()
            agents = loadedAgents
            val preset = draft.forkSource?.let { src ->
                ConversationEnvironment(
                    agentName = if (draft.crossAgent) null else src.agentName,
                    executorId = src.workspaceExecutorId,
                    directory = src.workspaceDirectory,
                )
            } ?: library.getNewConversationEnvironment(serverId)
            val execSettings = preset?.let { env ->
                ExecutorSettings(
                    defaultExecutorID = env.executorId,
                    workspaceDirectories = env.directory?.let { mapOf(env.executorId to it) },
                )
            }
            val recent = library.pages[ServerListKey(profileId = profileId, filter = ServerListFilter())]?.rows.orEmpty()
            location = WorkLocation.create(execRes.executors.orEmpty(), execSettings, recent)
            val defaultAgent = if (draft.crossAgent) {
                loadedAgents.firstOrNull { it.name != draft.forkSource?.agentName }?.name
            } else {
                loadedAgents.firstOrNull { it.name == preset?.agentName }?.name
            }
            agentName = defaultAgent
                ?: loadedAgents.firstOrNull { it.name == "default" }?.name
                ?: loadedAgents.firstOrNull()?.name.orEmpty()
            if (agentName.isEmpty() || location.executorId.isEmpty()) {
                catalogError = "服务器未提供可用的 Agent 或执行环境。"
            }
        } catch (error: Throwable) {
            catalogError = error.message ?: "无法读取服务器环境"
        }
    }

    // 加载模型列表。
    LaunchedEffect(agentName, location.executorId, selectedDirectory) {
        if (agentName.isEmpty() || location.executorId.isEmpty()) return@LaunchedEffect
        runCatching {
            models = connection.call(
                RuntimeMethods.modelList,
                ListModelsParams(agentName = agentName, executorID = location.executorId, cwd = selectedDirectory),
            )
        }
    }

    // 外部 Agent 必须成功读取动态选项后才允许创建。
    LaunchedEffect(isExternal, optionsKey) {
        if (!isExternal || location.executorId.isEmpty()) {
            externalOptions = null
            optionsError = null
            externalOptionsReadyKey = null
            return@LaunchedEffect
        }
        optionsError = null
        externalOptionsReadyKey = null
        try {
            val loaded = connection.call(
                RuntimeMethods.agentGetOptions,
                AgentOptionsRequest(
                    agentName = agentName,
                    executorID = location.executorId,
                    cwd = selectedDirectory,
                    selections = selections.ifEmpty { null },
                    refresh = if (optionsReload > 0) true else null,
                ),
            )
            externalOptions = loaded
            externalOptionsReadyKey = optionsKey
        } catch (error: Throwable) {
            externalOptions = null
            optionsError = error.message ?: "无法读取外部 Agent 选项"
        }
    }

    // 记住最近选择的新建环境。
    LaunchedEffect(agentName, location.executorId, location.directoryInput) {
        if (agentName.isNotEmpty() && location.executorId.isNotEmpty()) {
            library.rememberNewConversationEnvironment(
                ConversationEnvironment(
                    agentName = agentName,
                    executorId = location.executorId,
                    directory = location.directoryInput.ifEmpty { null },
                ),
                serverId = serverId,
            )
        }
    }

    fun finishSubmission(submission: PendingFirstSubmission) {
        // 1. 只移除原消息，先把余稿交给目标对话，再解除原目标锁定。
        if (connection.serverId.value != submission.route.serverId) return
        submission.draft.clearSentDraft(submission.message)
        onCreated(submission.route.copy(profileId = profileId), connection, submission.draft)
        library.pendingFirstSubmissions.remove(serverId)
        sendError = null
    }

    fun submitFirst(retryExisting: Boolean) {
        if (sendInProgress) return
        val existing = pendingRetry
        if (retryExisting && (existing == null || connection.serverId.value != existing.route.serverId)) return
        if (!retryExisting && (existing != null || !canCreateAndSend)) return
        if (existing == null && !composerState.hasInput) return
        val message = existing?.message ?: composerState.captureSubmission()

        sendInProgress = true
        sendError = null
        scope.launch {
            try {
                val submission: PendingFirstSubmission = if (existing != null) {
                    existing
                } else {
                    val execId = location.executorId
                    val resolvedDir = location.confirmedDirectory ?: if (location.directoryInput.isNotEmpty()) {
                        connection.call(
                            RuntimeMethods.executorResolveDirectory,
                            ResolveDirectoryParams(
                                executorID = execId,
                                directory = location.directoryInput,
                                baseDirectory = location.baseDirectory,
                            ),
                        ).workspaceDirectory
                    } else {
                        location.rootDirectory
                    }
                    val execSettings = ExecutorSettings(
                        defaultExecutorID = execId,
                        workspaceDirectories = resolvedDir?.let { mapOf(execId to it) },
                    )
                    val modelSelection = if (isExternal) {
                        ModelSelection(ref = ModelRef(providerID = agentName, modelID = "default"))
                    } else {
                        selectedModel ?: models?.agentDefaultModel?.let { ModelSelection(ref = it) }
                    }
                    val initialOpts = if (isExternal && selections.isNotEmpty()) selections else null
                    val created = if (draft.forkSource != null) {
                        connection.call(
                            RuntimeMethods.conversationFork,
                            ForkConversationParams(
                                sourceSessionID = draft.forkSource.sessionId,
                                conversationID = draft.forkSource.conversationId,
                                beforeTurnID = draft.beforeTurnId,
                                agentName = agentName,
                                initialOptions = initialOpts,
                                model = modelSelection,
                                executorSettings = execSettings,
                            ),
                        ).conversation
                    } else {
                        connection.call(
                            RuntimeMethods.conversationCreate,
                            CreateConversationParams(
                                initialOptions = initialOpts,
                                agentName = agentName,
                                model = modelSelection,
                                executorSettings = execSettings,
                            ),
                        ).conversation
                    }
                    // 1. 创建回包到达即登记目标和原稿；上传与首次提交均在登记之后。
                    val route = ConversationRoute(
                        serverId = serverId,
                        profileId = profileId,
                        conversationId = created.id,
                        sessionId = created.rootSessionID,
                        executorId = execId,
                        title = created.title.orEmpty(),
                        workspaceExecutorId = execId,
                        workspaceDirectory = created.executorSettings.workspaceDirectories?.get(execId),
                        agentName = agentName,
                    )
                    PendingFirstSubmission(route, message, composerState).also {
                        library.pendingFirstSubmissions[serverId] = it
                    }
                }

                val content = message.prepareMessageContent { file ->
                    uploadConversationAttachment(file, connection, submission.route.conversationId, submission.route.executorId)
                }
                connection.call(
                    RuntimeMethods.conversationSubmitInput,
                    SubmitInputParams(
                        conversationID = submission.route.conversationId,
                        inputID = message.inputId,
                        mode = SessionInputMode.Normal,
                        content = content,
                    ),
                )
                finishSubmission(submission)
            } catch (error: CancellationException) {
                throw error
            } catch (error: Throwable) {
                sendError = error.message ?: "发送首条消息失败"
            } finally {
                sendInProgress = false
            }
        }
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(colors.canvas)
            .statusBarsPadding()
            .testTag("new-conversation-canvas"),
    ) {
        NewCanvasTopBar(onOpenDrawer = onOpenDrawer)

        Box(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth(),
            contentAlignment = if (brandCollapsed) Alignment.TopCenter else Alignment.Center,
        ) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .verticalScroll(rememberScrollState())
                    .padding(horizontal = 24.dp, vertical = 12.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(14.dp),
            ) {
                if (!brandCollapsed) {
                    Text(
                        text = "OpenVaala",
                        color = colors.ink,
                        fontSize = 31.sp,
                        fontWeight = FontWeight.SemiBold,
                        modifier = Modifier.testTag("new-canvas-brand"),
                    )
                } else {
                    // 键盘聚焦时收起品牌区，仅展示一行精简环境摘要。
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                        modifier = Modifier.testTag("new-canvas-compact-env"),
                    ) {
                        AppIcon(R.drawable.ic_computer, null, Modifier.size(14.dp), colors.secondaryInk)
                        if (agentName.isNotEmpty()) Text(agentName, color = colors.secondaryInk, fontSize = 13.sp)
                        if (location.executorId.isNotEmpty()) Text(location.executorId, color = colors.secondaryInk, fontSize = 13.sp)
                        if (!selectedDirectory.isNullOrEmpty()) {
                            Text(directoryName(selectedDirectory), color = colors.secondaryInk, fontSize = 13.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        }
                    }
                }

                // 分叉来源提示条
                if (draft.forkSource != null) {
                    Row(
                        modifier = Modifier
                            .widthIn(max = 360.dp)
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(12.dp))
                            .background(colors.quietFill)
                            .padding(start = 12.dp, end = 4.dp, top = 6.dp, bottom = 6.dp)
                            .testTag("fork-draft-notice"),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        AppIcon(R.drawable.ic_call_split, null, Modifier.size(16.dp), colors.secondaryInk)
                        Column(modifier = Modifier.weight(1f)) {
                            Text(
                                text = if (draft.beforeTurnId != null) "从这里重来" else if (draft.crossAgent) "跨 Agent 分叉自" else "分叉自",
                                color = colors.secondaryInk,
                                fontSize = 11.5.sp,
                            )
                            Text(
                                text = draft.forkSource.title.ifEmpty { "未命名对话" },
                                color = colors.ink,
                                fontSize = 13.5.sp,
                                fontWeight = FontWeight.Medium,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                        IconButton(onClick = onCancelFork, enabled = !optionsLocked) {
                            AppIcon(R.drawable.ic_close, "取消分叉", Modifier.size(16.dp), colors.secondaryInk)
                        }
                    }
                }

                // 环境选择胶囊组
                if (!brandCollapsed) {
                    FlowRow(
                        horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.CenterHorizontally),
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                        modifier = Modifier.fillMaxWidth(),
                    ) {
                        if (library.profiles.size > 1) {
                            Box {
                                val currentServerName = library.profiles.firstOrNull { it.id == profileId }?.displayName ?: "服务器"
                                EnvironmentPill(
                                    iconRes = R.drawable.ic_dns,
                                    label = currentServerName,
                                    enabled = !optionsLocked && draft.forkSource == null,
                                    tag = "new-pill-server",
                                    onClick = { showsServerMenu = true },
                                )
                                DropdownMenu(
                                    expanded = showsServerMenu,
                                    onDismissRequest = { showsServerMenu = false },
                                    containerColor = colors.sheet,
                                ) {
                                    library.profiles.forEach { prof ->
                                        DropdownMenuItem(
                                            text = { Text(prof.displayName, color = colors.ink) },
                                            trailingIcon = if (prof.id == profileId) {
                                                { AppIcon(R.drawable.ic_check, null, Modifier.size(16.dp), colors.ink) }
                                            } else null,
                                            onClick = {
                                                showsServerMenu = false
                                                library.select(prof.id)
                                            },
                                        )
                                    }
                                }
                            }
                        }

                        if (agents.isNotEmpty()) {
                            Box {
                                EnvironmentPill(
                                    iconRes = R.drawable.ic_auto_awesome,
                                    label = agentName.ifEmpty { "Agent" },
                                    enabled = !optionsLocked,
                                    tag = "new-pill-agent",
                                    onClick = { showsAgentMenu = true },
                                )
                                DropdownMenu(
                                    expanded = showsAgentMenu,
                                    onDismissRequest = { showsAgentMenu = false },
                                    containerColor = colors.sheet,
                                ) {
                                    agents.forEach { agent ->
                                        DropdownMenuItem(
                                            text = { Text(agent.name, color = colors.ink) },
                                            trailingIcon = if (agent.name == agentName) {
                                                { AppIcon(R.drawable.ic_check, null, Modifier.size(16.dp), colors.ink) }
                                            } else null,
                                            onClick = {
                                                showsAgentMenu = false
                                                agentName = agent.name
                                                selections = emptyList()
                                            },
                                            modifier = Modifier.testTag("agent-option-${agent.name}"),
                                        )
                                    }
                                }
                            }
                        }

                        if (location.executors.isNotEmpty()) {
                            Box {
                                EnvironmentPill(
                                    iconRes = R.drawable.ic_computer,
                                    label = location.executorId.ifEmpty { "执行环境" },
                                    enabled = !optionsLocked,
                                    tag = "new-pill-executor",
                                    onClick = { showsExecutorMenu = true },
                                )
                                DropdownMenu(
                                    expanded = showsExecutorMenu,
                                    onDismissRequest = { showsExecutorMenu = false },
                                    containerColor = colors.sheet,
                                ) {
                                    location.executors.forEach { exec ->
                                        DropdownMenuItem(
                                            text = { Text(exec.id, color = colors.ink) },
                                            trailingIcon = if (exec.id == location.executorId) {
                                                { AppIcon(R.drawable.ic_check, null, Modifier.size(16.dp), colors.ink) }
                                            } else null,
                                            onClick = {
                                                showsExecutorMenu = false
                                                location = location.withExecutor(exec.id)
                                                selections = emptyList()
                                            },
                                            modifier = Modifier.testTag("executor-option-${exec.id}"),
                                        )
                                    }
                                }
                            }
                        }

                        if (location.executorId.isNotEmpty()) {
                            EnvironmentPill(
                                iconRes = R.drawable.ic_folder,
                                label = selectedDirectory?.let(::directoryName) ?: "工作目录",
                                chevronRes = R.drawable.ic_chevron_right,
                                enabled = !optionsLocked,
                                tag = "new-pill-directory",
                                onClick = { showsDirectorySheet = true },
                            )
                        }
                    }

                    if (isExternal && draft.forkSource == null && pendingRetry == null) {
                        EnvironmentPill(
                            iconRes = R.drawable.ic_download,
                            label = "导入外部会话",
                            chevronRes = R.drawable.ic_chevron_right,
                            enabled = connected && !sendInProgress && location.executorId.isNotEmpty(),
                            tag = "new-import-external-session",
                            onClick = { showsImportSheet = true },
                        )
                    }
                }

                // 首条消息失败待重试面板
                val retry = pendingRetry
                if (retry != null) {
                    Column(
                        modifier = Modifier
                            .widthIn(max = 360.dp)
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(16.dp))
                            .background(colors.quietFill)
                            .padding(14.dp)
                            .testTag("first-submission-retry-panel"),
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            AppIcon(R.drawable.ic_refresh, null, Modifier.size(16.dp), colors.warning)
                            Text("首条消息待重试", color = colors.ink, fontSize = 14.sp, fontWeight = FontWeight.SemiBold)
                        }
                        Text(
                            text = retry.message.text.ifBlank { "附件" },
                            color = colors.ink,
                            fontSize = 13.5.sp,
                            maxLines = 3,
                            overflow = TextOverflow.Ellipsis,
                        )
                        if (!sendError.isNullOrEmpty()) {
                            Text(sendError.orEmpty(), color = colors.danger, fontSize = 12.5.sp)
                        }
                        Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                            Button(
                                onClick = { submitFirst(retryExisting = true) },
                                enabled = connected && !sendInProgress,
                                shape = CircleShape,
                                colors = ButtonDefaults.buttonColors(
                                    containerColor = colors.actionFill,
                                    contentColor = colors.actionInk,
                                ),
                                modifier = Modifier.testTag("retry-original-message"),
                            ) {
                                Text("重试原消息", fontSize = 13.5.sp, fontWeight = FontWeight.SemiBold)
                            }
                            TextButton(
                                onClick = { finishSubmission(retry) },
                                enabled = !sendInProgress,
                                modifier = Modifier.testTag("abandon-retry-message"),
                            ) {
                                Text("放弃重试", color = colors.secondaryInk, fontSize = 13.5.sp)
                            }
                        }
                    }
                } else if (optionsError != null) {
                    Column(
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.spacedBy(6.dp),
                        modifier = Modifier.testTag("external-options-error"),
                    ) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            AppIcon(R.drawable.ic_error_outline, null, Modifier.size(16.dp), colors.danger)
                            Text("无法读取外部选项", color = colors.danger, fontSize = 13.5.sp, fontWeight = FontWeight.Medium)
                        }
                        Text(
                            text = optionsError.orEmpty(),
                            color = colors.secondaryInk,
                            fontSize = 12.5.sp,
                            textAlign = TextAlign.Center,
                        )
                        TextButton(onClick = { optionsReload += 1 }) {
                            Text("重新读取选项", color = colors.ink, fontSize = 13.5.sp)
                        }
                    }
                } else if (catalogError != null) {
                    Column(
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        Text(catalogError.orEmpty(), color = colors.danger, fontSize = 13.sp)
                        TextButton(onClick = { catalogReload += 1 }) {
                            Text("重新读取", color = colors.ink, fontSize = 13.5.sp)
                        }
                    }
                } else if (sendError != null) {
                    Text(sendError.orEmpty(), color = colors.danger, fontSize = 13.sp, textAlign = TextAlign.Center)
                } else if (!connected) {
                    Text("服务器未连接", color = colors.secondaryInk, fontSize = 13.sp)
                } else if (agentName.isEmpty()) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        CircularProgressIndicator(modifier = Modifier.size(15.dp), strokeWidth = 1.5.dp, color = colors.ink)
                        Text("正在读取环境", color = colors.secondaryInk, fontSize = 13.sp)
                    }
                }
            }
        }

        Composer(
            state = composerState,
            modelLabel = externalOptions?.model?.let { group -> group.options?.firstOrNull { it.value == group.currentValue }?.label ?: group.currentValue }
                ?: selectedModel?.ref?.modelID ?: models?.agentDefaultModel?.modelID ?: "模型",
            modelDetail = externalOptions?.thought?.let { group -> group.options?.firstOrNull { it.value == group.currentValue }?.label ?: group.currentValue }
                ?: selectedModel?.reasoningEffort,
            onModel = if (optionsLocked || agentName.isEmpty()) null else ({ showsModelSheet = true }),
            onSend = { submitFirst(retryExisting = false) },
            onStop = {},
            onFocusChanged = { composerFocused = it },
        )
    }

    if (showsModelSheet) {
        ModelPickerSheet(
            connection = connection,
            agentId = agentName,
            selection = selectedModel ?: models?.agentDefaultModel?.let { ModelSelection(ref = it) },
            externalOptions = externalOptions,
            onSelectModel = { selectedModel = it },
            onSetExternalOption = if (!isExternal) null else { option ->
                selections = selections.filterNot { it.id == option.id && it.kind == option.kind } + option
                optionsReload++
            },
            onDismiss = { showsModelSheet = false },
            catalogParams = ListModelsParams(agentName = agentName, executorID = location.executorId, cwd = selectedDirectory),
            modelCatalog = models,
        )
    }

    if (showsDirectorySheet && location.executorId.isNotEmpty()) {
        WorkLocationSheet(
            connection = connection,
            executorId = location.executorId,
            baseDirectory = location.baseDirectory,
            initialPath = location.directoryInput,
            recentProjects = library.getRecentProjects(profileId, location.executorId),
            recentDirectories = location.recentDirectories,
            onChoose = { dir -> location = location.chooseDirectory(dir) },
            onDismiss = { showsDirectorySheet = false },
        )
    }

    if (showsImportSheet && agentName.isNotEmpty() && location.executorId.isNotEmpty()) {
        ImportExternalSessionSheet(
            connection = connection,
            agentName = agentName,
            executorId = location.executorId,
            directory = selectedDirectory,
            onImported = { conv ->
                val wsExec = conv.executorSettings.defaultExecutorID?.ifEmpty { null } ?: location.executorId
                onCreated(
                    ConversationRoute(
                        serverId = serverId,
                        profileId = profileId,
                        conversationId = conv.id,
                        sessionId = conv.rootSessionID,
                        executorId = wsExec,
                        title = conv.title.orEmpty(),
                        workspaceExecutorId = wsExec,
                        workspaceDirectory = conv.executorSettings.workspaceDirectories?.get(wsExec),
                        agentName = agentName,
                    ),
                    connection,
                    null,
                )
            },
            onDismiss = { showsImportSheet = false },
        )
    }
}

@Composable
private fun NewCanvasTopBar(onOpenDrawer: () -> Unit) {
    val colors = LocalAppColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .height(52.dp)
            .padding(horizontal = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        IconButton(
            onClick = onOpenDrawer,
            modifier = Modifier.testTag("open-drawer-button"),
        ) {
            AppIcon(R.drawable.ic_menu, "打开对话列表", tint = colors.ink)
        }
        Spacer(Modifier.weight(1f))
        Text("新对话", color = colors.ink, fontSize = 16.sp, fontWeight = FontWeight.SemiBold)
        Spacer(Modifier.weight(1f))
        Spacer(Modifier.size(48.dp))
    }
}

@Composable
private fun EnvironmentPill(
    iconRes: Int,
    label: String,
    chevronRes: Int = R.drawable.ic_unfold_more,
    enabled: Boolean = true,
    tag: String,
    onClick: () -> Unit,
) {
    val colors = LocalAppColors.current
    Box(
        modifier = Modifier
            .heightIn(min = 48.dp)
            .clickable(enabled = enabled, onClick = onClick)
            .testTag(tag),
        contentAlignment = Alignment.Center,
    ) {
        Row(
            modifier = Modifier
                .height(34.dp)
                .clip(CircleShape)
                .background(if (enabled) colors.quietFill else colors.quietFill.copy(alpha = 0.5f))
                .padding(horizontal = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            AppIcon(
                resId = iconRes,
                contentDescription = null,
                modifier = Modifier.size(14.dp),
                tint = if (enabled) colors.secondaryInk else colors.disabledInk,
            )
            Text(
                text = label,
                color = if (enabled) colors.ink else colors.disabledInk,
                fontSize = 13.5.sp,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            AppIcon(
                resId = chevronRes,
                contentDescription = null,
                modifier = Modifier.size(14.dp),
                tint = if (enabled) colors.secondaryInk else colors.disabledInk,
            )
        }
    }
}

// ImportExternalSessionSheet 走 agent/listSessions -> agent/previewSession -> session/import 导入外部会话。
@Composable
private fun ImportExternalSessionSheet(
    connection: RuntimeConnection,
    agentName: String,
    executorId: String,
    directory: String?,
    onImported: (Conversation) -> Unit,
    onDismiss: () -> Unit,
) {
    val colors = LocalAppColors.current
    val scope = rememberCoroutineScope()
    var search by remember { mutableStateOf("") }
    var rows by remember { mutableStateOf<List<ExternalSessionInfo>>(emptyList()) }
    var selectedId by remember { mutableStateOf<String?>(null) }
    var preview by remember { mutableStateOf<ExternalSessionPreview?>(null) }
    var listError by remember { mutableStateOf<String?>(null) }
    var importError by remember { mutableStateOf<String?>(null) }
    var manualId by remember { mutableStateOf("") }
    var loading by remember { mutableStateOf(true) }
    var importing by remember { mutableStateOf(false) }

    LaunchedEffect(search) {
        if (search.isNotEmpty()) delay(250)
        loading = true
        listError = null
        try {
            val res = connection.call(
                RuntimeMethods.agentListSessions,
                ExternalSessionsRequest(
                    agentName = agentName,
                    executorID = executorId,
                    cwd = directory,
                    query = search.trim().ifEmpty { null },
                ),
            )
            rows = res.sessions.orEmpty().sortedByDescending { it.updatedAt }
        } catch (error: Throwable) {
            listError = error.message ?: "无法读取外部会话列表"
        } finally {
            loading = false
        }
    }

    val selectedRow = rows.firstOrNull { it.sessionID == selectedId }
    LaunchedEffect(selectedId) {
        preview = null
        val row = selectedRow ?: return@LaunchedEffect
        runCatching {
            preview = connection.call(
                RuntimeMethods.agentPreviewSession,
                ExternalSessionRequest(
                    agentName = agentName,
                    executorID = executorId,
                    cwd = row.cwd.ifEmpty { null } ?: directory,
                    externalSessionID = row.sessionID,
                ),
            )
        }
    }

    val targetId = if (listError == null) selectedId else manualId.trim().ifEmpty { null }

    AppBottomSheet(onDismissRequest = { if (!importing) onDismiss() }) {
        AppSheetHeader(
            title = "导入外部会话",
            leadingText = "取消",
            leadingEnabled = !importing,
            onLeading = onDismiss,
            trailingText = "导入",
            trailingEnabled = targetId != null && !importing,
            onTrailing = {
                val sid = targetId ?: return@AppSheetHeader
                importing = true
                importError = null
                scope.launch {
                    try {
                        val result = connection.call(
                            RuntimeMethods.sessionImport,
                            ImportSessionRequest(
                                agentName = agentName,
                                executorID = executorId,
                                cwd = selectedRow?.cwd?.ifEmpty { null } ?: directory,
                                externalSessionID = sid,
                                title = selectedRow?.title?.ifEmpty { null },
                            ),
                        )
                        onDismiss()
                        onImported(result.conversation)
                    } catch (error: Throwable) {
                        importError = error.message ?: "导入失败"
                    } finally {
                        importing = false
                    }
                }
            },
        )

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(16.dp)
                .testTag("import-external-session-sheet"),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            if (listError != null) {
                OutlinedTextField(
                    value = manualId,
                    onValueChange = { manualId = it },
                    label = { Text("外部会话 ID") },
                    singleLine = true,
                    colors = OutlinedTextFieldDefaults.colors(
                        focusedTextColor = colors.ink,
                        unfocusedTextColor = colors.ink,
                        cursorColor = colors.ink,
                        focusedBorderColor = colors.ink,
                        unfocusedBorderColor = colors.hairline,
                        focusedContainerColor = colors.canvas,
                        unfocusedContainerColor = colors.canvas,
                    ),
                    shape = RoundedCornerShape(12.dp),
                    modifier = Modifier.fillMaxWidth(),
                )
                Text(listError.orEmpty(), color = colors.secondaryInk, fontSize = 13.sp)
            } else {
                OutlinedTextField(
                    value = search,
                    onValueChange = { search = it },
                    placeholder = { Text("搜索外部会话", color = colors.secondaryInk) },
                    singleLine = true,
                    colors = OutlinedTextFieldDefaults.colors(
                        focusedTextColor = colors.ink,
                        unfocusedTextColor = colors.ink,
                        cursorColor = colors.ink,
                        focusedBorderColor = colors.ink,
                        unfocusedBorderColor = colors.hairline,
                        focusedContainerColor = colors.canvas,
                        unfocusedContainerColor = colors.canvas,
                    ),
                    shape = RoundedCornerShape(12.dp),
                    modifier = Modifier.fillMaxWidth(),
                )

                if (loading) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        CircularProgressIndicator(modifier = Modifier.size(16.dp), strokeWidth = 1.5.dp, color = colors.ink)
                        Text("正在读取外部会话", color = colors.secondaryInk, fontSize = 13.5.sp)
                    }
                } else if (rows.isEmpty()) {
                    Text("没有匹配的外部会话", color = colors.secondaryInk, fontSize = 14.sp)
                } else {
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(16.dp))
                            .background(colors.canvas)
                            .border(0.5.dp, colors.hairline, RoundedCornerShape(16.dp)),
                    ) {
                        rows.forEachIndexed { idx, row ->
                            if (idx > 0) {
                                HorizontalDivider(thickness = 0.5.dp, color = colors.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                            }
                            val selected = selectedId == row.sessionID
                            Column(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clickable { selectedId = if (selected) null else row.sessionID }
                                    .padding(horizontal = 14.dp, vertical = 12.dp)
                                    .testTag("external-session-row-${row.sessionID}"),
                                verticalArrangement = Arrangement.spacedBy(4.dp),
                            ) {
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.SpaceBetween,
                                    modifier = Modifier.fillMaxWidth(),
                                ) {
                                    Text(
                                        text = row.title.ifEmpty { "未命名会话 ${row.sessionID.take(8)}" },
                                        color = colors.ink,
                                        fontSize = 15.sp,
                                        fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                        modifier = Modifier.weight(1f),
                                    )
                                    if (selected) {
                                        AppIcon(R.drawable.ic_check, null, Modifier.size(18.dp), colors.ink)
                                    }
                                }
                                Text(
                                    text = row.cwd,
                                    color = colors.secondaryInk,
                                    fontSize = 12.sp,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                                if (selected && preview != null) {
                                    Column(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .padding(top = 6.dp)
                                            .clip(RoundedCornerShape(10.dp))
                                            .background(colors.quietFill)
                                            .padding(10.dp),
                                        verticalArrangement = Arrangement.spacedBy(4.dp),
                                    ) {
                                        Text(preview!!.firstUserMessage, color = colors.ink, fontSize = 12.5.sp, maxLines = 2, overflow = TextOverflow.Ellipsis)
                                        if (preview!!.lastUserMessage != preview!!.firstUserMessage) {
                                            Text(preview!!.lastUserMessage, color = colors.secondaryInk, fontSize = 12.sp, maxLines = 2, overflow = TextOverflow.Ellipsis)
                                        }
                                    }
                                }
                            }
                        }
                    }
                }
            }
            if (importError != null) {
                Text(importError.orEmpty(), color = colors.danger, fontSize = 13.sp)
            }
        }
    }
}
