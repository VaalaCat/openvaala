package cat.vaala.openvaala

import android.content.Context
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.windowInsetsBottomHeight
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.IconButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cat.vaala.openvaala.client.ConversationMessageRow
import cat.vaala.openvaala.client.ConversationRowMember
import cat.vaala.openvaala.client.ConversationScreen
import cat.vaala.openvaala.client.ConversationSync
import cat.vaala.openvaala.client.ConversationSyncState
import cat.vaala.openvaala.client.ProcessAggregation
import cat.vaala.openvaala.client.TurnView
import cat.vaala.openvaala.client.conversationRows
import cat.vaala.openvaala.client.getTurnSavedDurations
import cat.vaala.openvaala.protocol.Content
import cat.vaala.openvaala.protocol.ConversationID
import cat.vaala.openvaala.protocol.IdentityKind
import cat.vaala.openvaala.protocol.Item
import cat.vaala.openvaala.protocol.ItemID
import cat.vaala.openvaala.protocol.ListModelsParams
import cat.vaala.openvaala.protocol.ListSkillsParams
import cat.vaala.openvaala.protocol.RuntimeMethods
import cat.vaala.openvaala.protocol.SessionID
import cat.vaala.openvaala.protocol.SessionInputMode
import cat.vaala.openvaala.protocol.SessionState
import cat.vaala.openvaala.protocol.TurnID
import cat.vaala.openvaala.protocol.TurnStatus
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

private sealed interface TimelineEntry {
    val stableKey: String
    val extraTopDp: Int get() = 0

    data class EarlierButton(val isLoading: Boolean, val error: String?) : TimelineEntry {
        override val stableKey: String = "__earlier__"
    }

    data class ForkBanner(val conversationId: ConversationID, val title: String?) : TimelineEntry {
        override val stableKey: String = "__fork_origin__"
    }

    data class SingleItem(
        val member: ConversationRowMember,
        override val extraTopDp: Int,
    ) : TimelineEntry {
        override val stableKey: String = "item:${member.view.id}"
    }

    data class ProcessGroup(
        val id: ItemID,
        val group: ConversationMessageRow.Group,
        val members: List<ConversationRowMember>,
        val isTail: Boolean,
        override val extraTopDp: Int,
    ) : TimelineEntry {
        override val stableKey: String = "group:$id"
    }

    data class TurnFooter(
        val turnId: TurnID,
        val turn: TurnView,
        val durationMs: Long?,
        val replyText: String?,
    ) : TimelineEntry {
        override val stableKey: String = "turn:$turnId"
    }
}

private data class GalleryViewerState(
    val images: List<ImageSource>,
    val index: Int,
)

// ConversationPage 渲染对话顶栏、时间线、轮末行、回底浮球、输入卡与对话信息半屏。
@Composable
internal fun ConversationPage(
    library: ServerLibrary,
    route: ConversationRoute,
    sync: ConversationSync,
    sessionId: SessionID?,
    onOpenSession: (SessionID) -> Unit,
    onOpenDrawer: () -> Unit,
    onNewConversation: () -> Unit,
    onBack: (() -> Unit)? = null,
    onFork: ((NewConversationDraft) -> Unit)? = null,
    onOpenConversation: ((ConversationID) -> Unit)? = null,
    onMissing: (() -> Unit)? = null,
    initialShowsInfoSheet: Boolean = false,
    workspace: ConversationWorkspaceItems? = null,
    side: SideConversation? = null,
    onOpenSideConversation: ((ConversationID) -> Unit)? = null,
    onWorkspace: () -> Unit = {},
    onCloseSide: (() -> Unit)? = null,
) {
    val colors = LocalAppColors.current
    val context = LocalContext.current
    val scope = rememberCoroutineScope()

    val isSubSession = sessionId != null && sessionId != route.sessionId
    val targetSessionId = sessionId ?: route.sessionId

    var screen by remember(sync, targetSessionId) { mutableStateOf<ConversationScreen?>(null) }
    var isLoadingEarlier by remember(sync, targetSessionId) { mutableStateOf(false) }
    var pagingError by remember(sync, targetSessionId) { mutableStateOf<String?>(null) }
    var gallery by remember { mutableStateOf<GalleryViewerState?>(null) }
    var showsInfoSheet by remember(route.conversationId, targetSessionId) { mutableStateOf(initialShowsInfoSheet) }
    var showsSettingsSheet by remember(targetSessionId) { mutableStateOf(false) }
    var showsContextSheet by remember(targetSessionId) { mutableStateOf(false) }
    var showsModelSheet by remember(targetSessionId) { mutableStateOf(false) }
    var pendingRewindTurnId by remember { mutableStateOf<TurnID?>(null) }
    var submitError by remember { mutableStateOf<String?>(null) }

    val composerState = side?.draft ?: workspace?.mainDraft ?: remember(route.serverId, route.conversationId) {
        ComposerState(
            placeholder = "输入消息",
            draftPreferences = context.getSharedPreferences("composer_drafts", Context.MODE_PRIVATE),
            draftKey = "${route.serverId}/${route.conversationId}",
        )
    }

    // 跟随选中的会话并持续收集画面流。
    LaunchedEffect(sync, targetSessionId) {
        if (side != null || (workspace != null && !isSubSession)) return@LaunchedEffect
        sync.follow(targetSessionId)
        sync.screens(targetSessionId).collect { next ->
            if (next.state is ConversationSyncState.Missing) {
                onMissing?.invoke()
                return@collect
            }
            screen = next
        }
    }

    // 同步完成后拉取轮次详情（耗时、Token 用量、错误状态）。
    val currentScreen = when {
        side != null -> side.screen
        workspace != null && !isSubSession -> workspace.rootScreen
        else -> screen
    }
    val turnLookupKey = currentScreen?.let {
        "${it.items.firstOrNull()?.id}:${it.lastDeliveredOrdinal}:${it.state}:${it.sessions[targetSessionId]?.lastTurnID}"
    }
    LaunchedEffect(turnLookupKey) {
        if (currentScreen?.state == ConversationSyncState.Synced) {
            sync.loadTurnDetails(targetSessionId)
        }
    }

    val visibleScreen = if (side == null) currentScreen else currentScreen?.let {
        it.copy(items = sideVisibleItems(it.items, side.boundary), earlierCursor = null,
            conversation = it.conversation?.copy(forkedFromID = null))
    }
    val isArchived = route.archived == true || currentScreen?.conversation?.archivedAt != null
    composerState.allowsSideConversation = workspace != null && side == null && !isSubSession &&
        canOpenSideConversation(currentScreen, isArchived)
    val connection = library.getConnection(route.profileId)
    val session = currentScreen?.sessions?.get(targetSessionId)
    val supportsSteer = session?.session?.external == null || currentScreen?.externalCapabilities?.supportsSteer == true
    val selectedModel = session?.session?.model ?: session?.activeTurnModel
    val externalOptions = currentScreen?.externalOptions
    val externalModel = externalOptions?.model
    val externalDetail = externalOptions?.thought ?: externalOptions?.mode ?: externalOptions?.others?.firstOrNull()
    val modelLabel = externalModel?.options?.firstOrNull { it.value == externalModel.currentValue }?.label
        ?: selectedModel?.ref?.modelID ?: session?.session?.agentName ?: route.agentName ?: "模型"
    val modelDetail = externalDetail?.options?.firstOrNull { it.value == externalDetail.currentValue }?.label
        ?: externalDetail?.currentValue ?: selectedModel?.reasoningEffort
    val executorId = currentScreen?.conversation?.executorSettings?.defaultExecutorID?.ifBlank { null }
        ?: route.workspaceExecutorId

    val wantsSlash = !isSubSession && composerState.text.startsWith('/')
    LaunchedEffect(connection, wantsSlash, currentScreen?.externalCommands, currentScreen?.state) {
        if (!wantsSlash || currentScreen?.state != ConversationSyncState.Synced) return@LaunchedEffect
        val skills = if (connection == null) emptyList() else try {
            connection.call(RuntimeMethods.skillList, ListSkillsParams(conversationID = route.conversationId)).orEmpty()
        } catch (error: CancellationException) {
            throw error
        } catch (_: Exception) {
            emptyList()
        }
        composerState.slashCandidates = (
            currentScreen.externalCommands.orEmpty().map { ComposerSlashCandidate("/${it.name.trimStart('/')}", it.description.orEmpty()) } +
                skills.map { ComposerSlashCandidate("/${it.name.trimStart('/')}", it.description) }
            ).distinctBy { it.command }
    }

    fun runInputAction(action: suspend () -> Unit) {
        submitError = null
        scope.launch {
            try {
                action()
            } catch (error: CancellationException) {
                throw error
            } catch (error: Exception) {
                submitError = error.message ?: "无法处理消息"
            }
        }
    }
    val isTurnRunning = currentScreen?.turns?.values?.any { it.status == TurnStatus.Running } == true ||
        currentScreen?.sessions?.get(targetSessionId)?.state == SessionState.Running

    composerState.isRunning = isTurnRunning
    composerState.canSendOverride = !isArchived && !isSubSession && currentScreen?.state == ConversationSyncState.Synced

    val pageTitle = when {
        side != null -> side.title.ifEmpty { "旁支" }
        isSubSession -> currentScreen?.sessions?.get(targetSessionId)?.session?.let { it.taskName ?: it.agentName } ?: "子会话"
        !currentScreen?.title.isNullOrEmpty() -> currentScreen!!.title
        route.title.isNotEmpty() -> route.title
        else -> "未命名对话"
    }

    val displayDirectory = currentScreen?.sessions?.get(targetSessionId)?.session?.external?.cwd
        ?: currentScreen?.conversation?.executorSettings?.let { settings ->
            val exec = settings.defaultExecutorID?.ifEmpty { null } ?: "local"
            settings.workspaceDirectories?.get(exec)
        }
        ?: route.workspaceDirectory

    val subtitle = when {
        isSubSession -> displayDirectory?.let(::directoryName)
        !route.projectName.isNullOrEmpty() -> route.projectName
        !displayDirectory.isNullOrEmpty() -> directoryName(displayDirectory)
        else -> null
    }

    val childSessions = workspace?.rootScreen?.let { root -> root.sessions.values.filter { it.session.id != root.rootSessionId } }
        .orEmpty()
    val hasRunningChild = childSessions.any { it.state == SessionState.Running }

    val actions = remember(sync, currentScreen, route, pageTitle, isSubSession) {
        object : TimelineActions {
            override fun copy(text: String) {
                copyPlainText(context, text)
            }

            override fun openImages(images: List<ImageSource>, index: Int) {
                if (images.isNotEmpty()) gallery = GalleryViewerState(images, index)
            }

            override fun openSession(id: SessionID) {
                if (id != targetSessionId) onOpenSession(id)
            }

            override fun rewind(beforeTurnId: TurnID) {
                pendingRewindTurnId = beforeTurnId
            }

            override fun fork(itemId: ItemID, crossAgent: Boolean) {
                val itemTurn = currentScreen?.items?.firstOrNull { it.id == itemId }?.turnId
                onFork?.invoke(
                    NewConversationDraft(
                        forkSource = route.copy(title = pageTitle),
                        beforeTurnId = itemTurn?.ifEmpty { null },
                        crossAgent = crossAgent,
                    ),
                )
            }

            override fun loadEarlier() {
                if (isLoadingEarlier || currentScreen?.state != ConversationSyncState.Synced) return
                isLoadingEarlier = true
                pagingError = null
                scope.launch {
                    try {
                        sync.loadEarlier(targetSessionId)
                    } catch (error: Throwable) {
                        pagingError = error.message ?: "加载更早消息失败"
                    } finally {
                        isLoadingEarlier = false
                    }
                }
            }

            override fun openConversation(id: ConversationID) {
                onOpenConversation?.invoke(id)
            }
        }
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(colors.canvas)
            .statusBarsPadding()
            .testTag("conversation-page"),
    ) {
        // 顶栏：根页左抽屉、子会话左返回；中单行标题+项目/目录副标题；右子会话按钮(按需)与新建按钮
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(54.dp)
                .padding(horizontal = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            if ((isSubSession || side != null) && onBack != null) {
                IconButton(
                    onClick = onBack,
                    modifier = Modifier.testTag("subsession-back-button"),
                ) {
                    AppIcon(R.drawable.ic_arrow_back, "返回", tint = colors.ink)
                }
            } else {
                IconButton(
                    onClick = onOpenDrawer,
                    modifier = Modifier.testTag("open-drawer-button"),
                ) {
                    AppIcon(R.drawable.ic_menu, "打开对话列表", tint = colors.ink)
                }
            }

            Column(
                modifier = Modifier
                    .weight(1f)
                    .heightIn(min = 48.dp)
                    .clip(RoundedCornerShape(10.dp))
                    .clickable(enabled = side == null) { showsInfoSheet = true }
                    .padding(horizontal = 6.dp)
                    .testTag("conversation-title-button"),
                verticalArrangement = Arrangement.Center,
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(3.dp),
                ) {
                    Text(
                        text = pageTitle,
                        color = colors.ink,
                        fontSize = 16.sp,
                        fontWeight = FontWeight.SemiBold,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f, fill = false),
                    )
                    AppIcon(
                        resId = R.drawable.ic_chevron_down,
                        contentDescription = null,
                        modifier = Modifier.size(14.dp),
                        tint = colors.disabledInk,
                    )
                }
                if (!subtitle.isNullOrEmpty()) {
                    Text(
                        text = subtitle,
                        color = colors.secondaryInk,
                        fontSize = 11.5.sp,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }

            if (workspace != null) {
                IconButton(
                    onClick = onWorkspace,
                    modifier = Modifier.testTag("workspace-button"),
                ) {
                    Box {
                        AppIcon(R.drawable.ic_call_split, "工作区", tint = colors.ink)
                        if (hasRunningChild) {
                            Box(
                                modifier = Modifier
                                    .size(7.dp)
                                    .align(Alignment.TopEnd)
                                    .offset(x = 2.dp, y = (-2).dp)
                                    .clip(CircleShape)
                                    .background(colors.successIndicator),
                            )
                        }
                    }
                }
            }

            if (!isSubSession && side == null) {
                IconButton(
                    onClick = onNewConversation,
                    modifier = Modifier.testTag("new-conversation-button"),
                ) {
                    AppIcon(R.drawable.ic_edit_square, "新建对话", tint = colors.ink)
                }
            } else if (onCloseSide != null) {
                IconButton(onClick = onCloseSide) { AppIcon(R.drawable.ic_close, "关闭旁支", tint = colors.ink) }
            } else {
                Spacer(Modifier.size(48.dp))
            }
        }

        // 状态横幅（失败 / 同步中 / 发送报错）
        val syncState = currentScreen?.state
        if (syncState is ConversationSyncState.Failed) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(colors.quietFill)
                    .padding(horizontal = 16.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                AppIcon(R.drawable.ic_error_outline, null, Modifier.size(16.dp), colors.danger)
                Text(syncState.message, color = colors.ink, fontSize = 13.sp, modifier = Modifier.weight(1f), maxLines = 2)
                TextButton(onClick = { scope.launch { sync.retry() } }) {
                    Text("重试", color = colors.ink, fontSize = 13.sp)
                }
            }
        } else if (submitError != null || side?.submissionNotice != null) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(colors.quietFill)
                    .padding(horizontal = 16.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                AppIcon(R.drawable.ic_error_outline, null, Modifier.size(16.dp), colors.danger)
                Text(submitError ?: side?.submissionNotice.orEmpty(), color = colors.danger, fontSize = 13.sp, modifier = Modifier.weight(1f))
                TextButton(onClick = { submitError = null; side?.submissionNotice = null }) {
                    Text("关闭", color = colors.secondaryInk, fontSize = 12.5.sp)
                }
            }
        }

        // 时间线铺满顶栏下方，底部控件居中叠在时间线之上。
    var bottomControlsHeightPx by remember { mutableIntStateOf(0) }
    val bottomControlsHeight = with(LocalDensity.current) { bottomControlsHeightPx.toDp() }
        Box(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth(),
        ) {
            when {
                currentScreen == null -> {
                    Box(modifier = Modifier.fillMaxSize().padding(bottom = bottomControlsHeight), contentAlignment = Alignment.Center) {
                        CircularProgressIndicator(modifier = Modifier.size(22.dp), strokeWidth = 2.dp, color = colors.ink)
                    }
                }
                visibleScreen?.items.isNullOrEmpty() && visibleScreen?.conversation?.forkedFromID == null -> {
                    Box(modifier = Modifier.fillMaxSize().padding(bottom = bottomControlsHeight), contentAlignment = Alignment.Center) {
                        if (currentScreen.state == ConversationSyncState.Syncing) {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                            ) {
                                CircularProgressIndicator(modifier = Modifier.size(16.dp), strokeWidth = 1.5.dp, color = colors.ink)
                                Text("正在读取对话", color = colors.secondaryInk, fontSize = 14.sp)
                            }
                        } else {
                            Text(if (side == null) "暂无消息" else "问个旁支问题", color = colors.secondaryInk, fontSize = 14.sp)
                        }
                    }
                }
                else -> {
                    ConversationTimeline(
                        screen = checkNotNull(visibleScreen),
                        actions = actions,
                        isReadOnly = isSubSession,
                        isArchived = isArchived || side != null,
                        isLoadingEarlier = isLoadingEarlier,
                        pagingError = pagingError,
                        bottomControlsHeight = bottomControlsHeight,
                        listState = side?.scroll ?: if (isSubSession) rememberLazyListState() else workspace?.mainScroll ?: rememberLazyListState(),
                    )
                }
            }

            // 顶部 12dp 滚动渐隐，正文滚到顶栏下沿不硬切。
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(12.dp)
                    .align(Alignment.TopCenter)
                    .background(
                        Brush.verticalGradient(
                            colors = listOf(colors.canvas, Color.Transparent),
                        ),
                    ),
            )

            // 只在输入卡下方铺画布底色，覆盖系统栏与键盘下沿。
            if (!isSubSession && !isArchived) {
                Spacer(
                    Modifier.align(Alignment.BottomCenter)
                        .fillMaxWidth()
                        .background(colors.canvas)
                        .padding(bottom = ComposerBottomPadding)
                        .windowInsetsBottomHeight(WindowInsets.navigationBars.union(WindowInsets.ime)),
                )
            }

            Box(
                modifier = Modifier
                    .align(Alignment.BottomCenter)
                    .onSizeChanged { bottomControlsHeightPx = it.height },
            ) {
                if (!isSubSession && !isArchived) {
                    val pending = currentScreen?.pendingInputs?.takeUnless { it.inputs.isNullOrEmpty() }
                    Composer(
                        state = composerState,
                        modelLabel = modelLabel,
                        modelDetail = modelDetail,
                        onModel = { showsModelSheet = true },
                        contextUsage = session?.context,
                        onContext = { showsContextSheet = true },
                        supportsSteer = supportsSteer,
                        pendingInputs = if (pending == null) null else {
                            {
                                PendingInputs(pending, PendingInputActions(
                                    runningTurnId = session?.activeTurnID ?: currentScreen?.turns?.entries?.firstOrNull { it.value.status == TurnStatus.Running }?.key,
                                    steer = if (!supportsSteer) null else { itemId, turnId -> runInputAction { sync.steerInput(itemId, turnId) } },
                                    interruptWithInput = { itemId, turnId -> runInputAction { sync.interruptTurnWithInput(turnId, itemId) } },
                                    edit = { itemId ->
                                        val revision = composerState.draftRevision
                                        runInputAction { composerState.restoreWithdrawnInput(sync.withdrawInput(itemId), revision) }
                                    },
                                    discard = { itemId -> runInputAction { sync.withdrawInput(itemId, returnContent = false) } },
                                ))
                            }
                        },
                        onSend = { mode ->
                            val sentText = composerState.text
                            val sideQuestion = composerState.sideQuestion
                            val source = currentScreen?.conversation
                            val sentAttachments = composerState.attachments
                            composerState.isBusy = true
                            runInputAction {
                                try {
                                    if (sideQuestion != null && workspace != null && source != null) {
                                        val openedSide = workspace.openSideConversation(sideQuestion, source)
                                        if (openedSide.submissionNotice == null) composerState.clearSideCommand(sentText)
                                        onOpenSideConversation?.invoke(openedSide.id)
                                        return@runInputAction
                                    }
                                    val content = composerState.prepareMessageContent { file -> sync.uploadAttachment(file, executorId) }
                                    sync.submit(content = content, mode = mode)
                                    composerState.clearSentDraft(sentText, sentAttachments)
                                } finally {
                                    composerState.isBusy = false
                                }
                            }
                        },
                        onStop = { runInputAction { sync.interruptTurn() } },
                    )
                } else if (isSubSession) {
                    Row(
                        Modifier.fillMaxWidth().background(colors.canvas).navigationBarsPadding().padding(horizontal = 16.dp, vertical = 8.dp)
                            .testTag("sub-session-readonly-bar"),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                    ) {
                        AppIcon(R.drawable.ic_lock, null, Modifier.size(15.dp), colors.secondaryInk)
                        Text("只读子会话", color = colors.secondaryInk, fontSize = 13.sp)
                        Box(Modifier.weight(1f)) { ComposerModelCapsule(modelLabel, modelDetail) { showsModelSheet = true } }
                        ComposerContextButton(session?.context) { showsContextSheet = true }
                    }
                } else if (isArchived) {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .heightIn(min = 48.dp)
                            .background(colors.canvas)
                            .padding(horizontal = 16.dp, vertical = 12.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        Text("已归档，取消归档后可继续对话", color = colors.secondaryInk, fontSize = 13.sp)
                    }
                }
            }
        }
    }

    // 图片全屏预览
    val currentGallery = gallery
    if (currentGallery != null) {
        ImageGalleryDialog(
            images = currentGallery.images,
            initialIndex = currentGallery.index,
            onDismiss = { gallery = null },
        )
    }

    // 对话信息半屏
    if (showsInfoSheet) {
        val serverName = library.profiles.firstOrNull { it.id == route.profileId }?.displayName ?: route.profileId
        val agentName = currentScreen?.sessions?.get(targetSessionId)?.session?.agentName ?: route.agentName ?: "default"
        ConversationInfoSheet(
            title = pageTitle,
            serverName = serverName,
            agentName = agentName,
            directory = displayDirectory,
            onCopyDirectory = { dir -> copyPlainText(context, dir) },
            onSettings = if (isSubSession || connection == null || currentScreen?.conversation == null) null else {
                { showsInfoSheet = false; showsSettingsSheet = true }
            },
            onDismiss = { showsInfoSheet = false },
        )
    }

    if (showsSettingsSheet && currentScreen != null && connection != null) {
        ConversationSettingsSheet(currentScreen, sync, connection, onDismiss = { showsSettingsSheet = false })
    }
    if (showsContextSheet && currentScreen != null) {
        ContextUsageSheet(currentScreen, sync, onDismiss = { showsContextSheet = false })
    }
    if (showsModelSheet && connection != null && session != null) {
        ModelPickerSheet(
            connection = connection,
            agentId = session.session.agentName,
            selection = selectedModel,
            externalOptions = externalOptions,
            onSelectModel = { sync.setModel(targetSessionId, it) },
            onSetExternalOption = if (session.session.external == null) null else ({ option -> sync.setExternalOption(targetSessionId, option) }),
            onDismiss = { showsModelSheet = false },
            catalogParams = ListModelsParams(conversationID = route.conversationId, sessionID = targetSessionId),
        )
    }

    // 从这里重来确认对话框
    val rewindTurn = pendingRewindTurnId
    if (rewindTurn != null) {
        AlertDialog(
            onDismissRequest = { pendingRewindTurnId = null },
            containerColor = colors.sheet,
            titleContentColor = colors.ink,
            textContentColor = colors.secondaryInk,
            title = { Text("从这里重来？") },
            text = { Text("将从该轮之前分叉出新对话，并带回这条消息供重新发送。") },
            confirmButton = {
                TextButton(
                    onClick = {
                        pendingRewindTurnId = null
                        val userText = currentScreen?.items
                            ?.firstOrNull {
                                it.turnId == rewindTurn &&
                                    (it.item as? Item.Message)?.payload?.from?.kind == IdentityKind.User
                            }
                            ?.let { view ->
                                (view.item as? Item.Message)?.payload?.content?.filterNotNull()?.mapNotNull { part ->
                                    if (part is Content.Text && part.payload?.isContext != true) part.payload?.text else null
                                }?.joinToString("\n\n")
                            }
                        onFork?.invoke(
                            NewConversationDraft(
                                forkSource = route.copy(title = pageTitle),
                                beforeTurnId = rewindTurn,
                                initialText = userText,
                            ),
                        )
                    },
                    modifier = Modifier.testTag("confirm-rewind-button"),
                ) {
                    Text("确认", color = colors.ink, fontWeight = FontWeight.SemiBold)
                }
            },
            dismissButton = {
                TextButton(onClick = { pendingRewindTurnId = null }) {
                    Text("取消", color = colors.secondaryInk)
                }
            },
        )
    }
}

// ConversationTimeline 渲染稳定 key 的时间线，负责上翻加载锚点保位、不抢用户滚动与居中回底浮球。
@Composable
fun ConversationTimeline(
    screen: ConversationScreen,
    actions: TimelineActions,
    isReadOnly: Boolean = false,
    isArchived: Boolean = false,
    isLoadingEarlier: Boolean = false,
    pagingError: String? = null,
    initialExpandProcessGroups: Boolean = false,
    listState: LazyListState = rememberLazyListState(),
    modifier: Modifier = Modifier,
    bottomControlsHeight: Dp = 0.dp,
) {
    val colors = LocalAppColors.current
    val scope = rememberCoroutineScope()

    val entries = remember(
        screen.itemStructureId,
        screen.items,
        screen.turns,
        screen.earlierCursor,
        screen.conversation?.forkedFromID,
        isLoadingEarlier,
        pagingError,
    ) {
        buildTimelineEntries(screen, isLoadingEarlier = isLoadingEarlier, pagingError = pagingError)
    }

    // 检测当前是否在底部附近，用户主动上翻后停止自动拉底。
    val isAtBottom by remember {
        derivedStateOf {
            val layout = listState.layoutInfo
            val total = layout.totalItemsCount
            if (total == 0) return@derivedStateOf true
            val lastVisible = layout.visibleItemsInfo.lastOrNull() ?: return@derivedStateOf true
            lastVisible.index >= total - 1 &&
                (lastVisible.offset + lastVisible.size) <= (layout.viewportEndOffset - layout.afterContentPadding + 48)
        }
    }

    var initializedScroll by remember(screen.conversationId, screen.sessionId) { mutableStateOf(false) }
    var earlierAnchor by remember(screen.conversationId, screen.sessionId) { mutableStateOf<Pair<ULong?, String>?>(null) }
    val currentKeys = remember(entries) { entries.map { it.stableKey } }
    val tailContentKey = screen.items.lastOrNull()?.contentId.orEmpty()

    // 新内容布局前取旧视口的位置；已上翻的读者继续由 LazyColumn 按稳定 key 保位。
    val wasAtBottom = remember(currentKeys, tailContentKey, bottomControlsHeight) { isAtBottom }
    LaunchedEffect(screen.conversationId, screen.sessionId, screen.earlierCursor, currentKeys, tailContentKey, bottomControlsHeight) {
        if (entries.isEmpty()) return@LaunchedEffect
        val anchor = earlierAnchor
        if (anchor != null && anchor.first != screen.earlierCursor) {
            earlierAnchor = null
            val anchorIndex = currentKeys.indexOf(anchor.second)
            if (anchorIndex >= 0) listState.scrollToItem(anchorIndex)
        } else if (!initializedScroll || (wasAtBottom && !listState.isScrollInProgress)) {
            listState.scrollToItem(entries.lastIndex)
            initializedScroll = true
        }
    }

    Box(modifier = modifier.fillMaxSize()) {
        LazyColumn(
            state = listState,
            contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 12.dp, bottom = bottomControlsHeight + 20.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
            modifier = Modifier
                .fillMaxSize()
                .testTag("conversation-timeline"),
        ) {
            itemsIndexed(
                items = entries,
                key = { _, entry -> entry.stableKey },
            ) { _, entry ->
                val topPad = entry.extraTopDp.dp
                Box(modifier = Modifier.fillMaxWidth().padding(top = topPad)) {
                    when (entry) {
                        is TimelineEntry.EarlierButton -> {
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .heightIn(min = 48.dp)
                                    .clickable(enabled = !entry.isLoading) {
                                        val firstMessageKey = listState.layoutInfo.visibleItemsInfo.firstNotNullOfOrNull {
                                            (it.key as? String)?.takeIf { key -> key.startsWith("item:") || key.startsWith("group:") }
                                        }
                                        earlierAnchor = firstMessageKey?.let { screen.earlierCursor to it }
                                        actions.loadEarlier()
                                    }
                                    .testTag("load-earlier-button"),
                                horizontalArrangement = Arrangement.Center,
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                if (entry.isLoading) {
                                    CircularProgressIndicator(modifier = Modifier.size(14.dp), strokeWidth = 1.5.dp, color = colors.secondaryInk)
                                    Spacer(Modifier.width(8.dp))
                                } else {
                                    AppIcon(R.drawable.ic_arrow_upward, null, Modifier.size(14.dp), colors.secondaryInk)
                                    Spacer(Modifier.width(6.dp))
                                }
                                Text(
                                    text = when {
                                        entry.isLoading -> "正在读取较早消息"
                                        entry.error != null -> "加载失败，点按重试"
                                        else -> "加载更早的消息"
                                    },
                                    color = colors.secondaryInk,
                                    fontSize = 13.sp,
                                )
                            }
                        }
                        is TimelineEntry.ForkBanner -> {
                            ForkOriginRow(
                                title = "分叉自 ${entry.title?.ifEmpty { null } ?: "原对话"}",
                                onClick = { actions.openConversation(entry.conversationId) },
                            )
                        }
                        is TimelineEntry.SingleItem -> {
                            ConversationRowItemView(
                                member = entry.member,
                                screen = screen,
                                actions = actions,
                                isReadOnly = isReadOnly,
                                isArchived = isArchived,
                            )
                        }
                        is TimelineEntry.ProcessGroup -> {
                            ProcessGroupRow(
                                group = entry.group,
                                members = entry.members,
                                isTail = entry.isTail,
                                screen = screen,
                                actions = actions,
                                isReadOnly = isReadOnly,
                                isArchived = isArchived,
                                initialExpanded = initialExpandProcessGroups,
                            )
                        }
                        is TimelineEntry.TurnFooter -> {
                            TurnFooterRow(
                                turn = entry.turn,
                                durationMs = entry.durationMs,
                                replyText = entry.replyText,
                                onCopy = actions::copy,
                                modifier = Modifier.testTag(entry.stableKey),
                            )
                        }
                    }
                }
            }
        }

        // 回底浮球：36dp 圆形，水平居中位于输入卡上方 12dp（触控热区 48dp）
        if (!isAtBottom && entries.isNotEmpty()) {
            Box(
                modifier = Modifier
                    .align(Alignment.BottomCenter)
                    .padding(bottom = bottomControlsHeight + 6.dp)
                    .size(48.dp)
                    .clickable {
                        scope.launch {
                            listState.animateScrollToItem(entries.lastIndex)
                        }
                    }
                    .testTag("scroll-to-bottom-fab"),
                contentAlignment = Alignment.Center,
            ) {
                Box(
                    modifier = Modifier
                        .size(36.dp)
                        .shadow(elevation = 4.dp, shape = CircleShape, ambientColor = Color.Black.copy(alpha = 0.14f), spotColor = Color.Black.copy(alpha = 0.14f))
                        .clip(CircleShape)
                        .background(colors.sheet)
                        .border(0.5.dp, colors.hairline, CircleShape),
                    contentAlignment = Alignment.Center,
                ) {
                    AppIcon(
                        resId = R.drawable.ic_arrow_downward,
                        contentDescription = "回到底部",
                        modifier = Modifier.size(18.dp),
                        tint = colors.ink,
                    )
                }
            }
        }
    }
}

// TurnFooterRow 轮末行：左侧复制图标（点后短暂变绿勾），右侧耗时和等宽 ↑输入 ↓输出，失败/中断在同一行展示原因。
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun TurnFooterRow(
    turn: TurnView,
    durationMs: Long?,
    replyText: String?,
    onCopy: (String) -> Unit,
    modifier: Modifier = Modifier,
) {
    // 1. 显示复制回复后的短暂确认状态。
    val colors = LocalAppColors.current
    var copied by remember { mutableStateOf(false) }

    LaunchedEffect(copied) {
        if (copied) {
            delay(1800)
            copied = false
        }
    }

    // 2. 居中排列状态、耗时与用量，在下方显示失败或中断原因。
    Column(
        modifier = modifier
            .fillMaxWidth()
            .testTag("turn-footer-${turn.status?.rawValue ?: "unknown"}"),
        verticalArrangement = Arrangement.spacedBy(3.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth().heightIn(min = 36.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            if (!replyText.isNullOrEmpty() && turn.status != TurnStatus.Running) {
                Box(
                    modifier = Modifier
                        .size(44.dp)
                        .clickable {
                            onCopy(replyText)
                            copied = true
                        }
                        .testTag("turn-copy-button"),
                    contentAlignment = Alignment.CenterStart,
                ) {
                    AppIcon(
                        resId = if (copied) R.drawable.ic_check else R.drawable.ic_content_copy,
                        contentDescription = if (copied) "已复制" else "复制回复",
                        modifier = Modifier.size(15.dp),
                        tint = if (copied) colors.success else colors.secondaryInk,
                    )
                }
            } else {
                Spacer(Modifier.width(4.dp))
            }

            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.End),
                verticalArrangement = Arrangement.spacedBy(4.dp),
                itemVerticalAlignment = Alignment.CenterVertically,
                modifier = Modifier.weight(1f),
            ) {
                when (turn.status) {
                    TurnStatus.Running -> {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(5.dp),
                        ) {
                            CircularProgressIndicator(
                                modifier = Modifier.size(12.dp),
                                strokeWidth = 1.5.dp,
                                color = colors.ink,
                            )
                            Text("运行中", color = colors.secondaryInk, fontSize = 12.sp)
                        }
                    }
                    TurnStatus.Completed -> {
                        AppIcon(R.drawable.ic_check, "已完成", Modifier.size(14.dp), colors.success)
                    }
                    TurnStatus.Failed -> {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(4.dp),
                        ) {
                            AppIcon(R.drawable.ic_error_outline, null, Modifier.size(14.dp), colors.danger)
                            Text("失败", color = colors.danger, fontSize = 12.sp)
                        }
                    }
                    TurnStatus.Interrupted -> {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(4.dp),
                        ) {
                            AppIcon(R.drawable.ic_stop_circle, null, Modifier.size(14.dp), colors.warning)
                            Text("已中断", color = colors.warning, fontSize = 12.sp)
                        }
                    }
                    else -> Unit
                }

                if (turn.status != TurnStatus.Running) {
                    if (durationMs != null && durationMs >= 0L) {
                        Text(
                            text = durationLabel(durationMs),
                            color = colors.secondaryInk,
                            fontSize = 12.sp,
                            fontFamily = JetBrainsMonoFamily,
                        )
                    }
                    if (turn.inputTokens > 0L || turn.outputTokens > 0L) {
                        Text(
                            text = "↑${compactTokenCount(turn.inputTokens)} ↓${compactTokenCount(turn.outputTokens)}",
                            color = colors.secondaryInk,
                            fontSize = 12.sp,
                            fontFamily = JetBrainsMonoFamily,
                        )
                    }
                }
            }
        }

        if (!turn.error.isNullOrEmpty() && (turn.status == TurnStatus.Failed || turn.status == TurnStatus.Interrupted)) {
            Text(
                text = turn.error!!.lineSequence().distinct().joinToString("\n"),
                color = if (turn.status == TurnStatus.Failed) colors.danger else colors.warning,
                fontSize = 12.5.sp,
                modifier = Modifier.testTag("turn-error-reason"),
            )
        }
    }
}

@Composable
private fun ConversationInfoSheet(
    title: String,
    serverName: String,
    agentName: String,
    directory: String?,
    onCopyDirectory: (String) -> Unit,
    onSettings: (() -> Unit)?,
    onDismiss: () -> Unit,
) {
    val colors = LocalAppColors.current
    var copiedDir by remember { mutableStateOf(false) }

    LaunchedEffect(copiedDir) {
        if (copiedDir) {
            delay(2_000)
            copiedDir = false
        }
    }

    AppBottomSheet(onDismissRequest = onDismiss) {
        AppSheetHeader(
            title = "对话信息",
            trailingText = "完成",
            onTrailing = onDismiss,
        )
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(16.dp)
                .testTag("conversation-info-sheet"),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(16.dp))
                    .background(colors.canvas)
                    .border(0.5.dp, colors.hairline, RoundedCornerShape(16.dp)),
            ) {
                InfoRow(label = "标题", value = title)
                HorizontalDivider(thickness = 0.5.dp, color = colors.hairline, modifier = Modifier.padding(horizontal = 16.dp))
                InfoRow(label = "服务器", value = serverName)
                HorizontalDivider(thickness = 0.5.dp, color = colors.hairline, modifier = Modifier.padding(horizontal = 16.dp))
                InfoRow(label = "Agent", value = agentName)
                HorizontalDivider(thickness = 0.5.dp, color = colors.hairline, modifier = Modifier.padding(horizontal = 16.dp))
                if (!directory.isNullOrEmpty()) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .heightIn(min = 52.dp)
                            .clickable {
                                onCopyDirectory(directory)
                                copiedDir = true
                            }
                            .padding(horizontal = 16.dp, vertical = 12.dp)
                            .testTag("info-copy-directory"),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                    ) {
                        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                            Text(
                                text = if (copiedDir) "已复制工作目录" else "工作目录",
                                color = if (copiedDir) colors.success else colors.secondaryInk,
                                fontSize = 12.sp,
                            )
                            Text(
                                text = directory,
                                color = colors.ink,
                                fontSize = 14.sp,
                                fontFamily = JetBrainsMonoFamily,
                            )
                        }
                        AppIcon(
                            resId = if (copiedDir) R.drawable.ic_check else R.drawable.ic_content_copy,
                            contentDescription = "复制工作目录",
                            modifier = Modifier.size(18.dp),
                            tint = if (copiedDir) colors.success else colors.secondaryInk,
                        )
                    }
                } else {
                    InfoRow(label = "工作目录", value = "未设置")
                }
            }
            if (onSettings != null) {
                Row(
                    Modifier.fillMaxWidth().clip(RoundedCornerShape(16.dp)).background(colors.quietFill)
                        .clickable(onClick = onSettings).padding(14.dp).testTag("conversation-settings-button"),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    AppIcon(R.drawable.ic_settings, null, Modifier.size(18.dp), colors.ink)
                    Text("对话设置", modifier = Modifier.weight(1f), color = colors.ink, fontSize = 14.sp)
                    AppIcon(R.drawable.ic_chevron_right, null, Modifier.size(16.dp), colors.secondaryInk)
                }
            }
        }
    }
}

@Composable
private fun InfoRow(label: String, value: String) {
    val colors = LocalAppColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = 48.dp)
            .padding(horizontal = 16.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        Text(label, color = colors.secondaryInk, fontSize = 14.sp)
        Spacer(Modifier.width(12.dp))
        Text(
            text = value,
            color = colors.ink,
            fontSize = 14.sp,
            fontWeight = FontWeight.Medium,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

private fun buildTimelineEntries(
    screen: ConversationScreen,
    isLoadingEarlier: Boolean,
    pagingError: String?,
): List<TimelineEntry> {
    val rows = conversationRows(
        items = screen.items,
        pageSeams = screen.pageSeams,
        aggregation = ProcessAggregation(subagentMessages = false),
    )
    val durations = getTurnSavedDurations(screen.items)
    val lastRowByTurn = LinkedHashMap<TurnID, ItemID>()
    val finalReplyByTurn = LinkedHashMap<TurnID, String>()
    for (row in rows) {
        if (row.turnId.isNotEmpty()) {
            lastRowByTurn[row.turnId] = row.id
        }
        if (row.group == null) {
            val first = row.members.firstOrNull()?.view?.item as? Item.Message
            val msg = first?.payload
            if (msg != null && msg.from?.kind != IdentityKind.User && msg.agentSender == null && msg.subagentNotification == null) {
                val text = msg.content?.filterNotNull()?.mapNotNull { part ->
                    (part as? Content.Text)?.payload?.text
                }?.joinToString("\n\n").orEmpty()
                if (text.isNotEmpty()) {
                    finalReplyByTurn[row.turnId] = text
                }
            }
        }
    }

    val result = mutableListOf<TimelineEntry>()
    if (screen.earlierCursor != null) {
        result.add(TimelineEntry.EarlierButton(isLoading = isLoadingEarlier, error = pagingError))
    }
    screen.conversation?.forkedFromID?.let { originId ->
        result.add(TimelineEntry.ForkBanner(conversationId = originId, title = null))
    }

    rows.forEachIndexed { index, row ->
        val startsNewTurn = index > 0 && rows[index - 1].turnId != row.turnId
        val extraTop = if (startsNewTurn) 16 else 0 // 叠加 8dp item spacing = 24dp 轮间距
        val isTail = index + 1 == rows.size || rows[index + 1].segment != row.segment || rows[index + 1].turnId != row.turnId
        if (row.group != null) {
            result.add(
                TimelineEntry.ProcessGroup(
                    id = row.id,
                    group = row.group!!,
                    members = row.members,
                    isTail = isTail,
                    extraTopDp = extraTop,
                ),
            )
        } else if (row.members.isNotEmpty()) {
            result.add(TimelineEntry.SingleItem(member = row.members.first(), extraTopDp = extraTop))
        }
        val turn = screen.turns[row.turnId]
        if (lastRowByTurn[row.turnId] == row.id && turn != null && turn.status != null) {
            result.add(
                TimelineEntry.TurnFooter(
                    turnId = row.turnId,
                    turn = turn,
                    durationMs = durations[row.turnId],
                    replyText = finalReplyByTurn[row.turnId],
                ),
            )
        }
    }
    return result
}
