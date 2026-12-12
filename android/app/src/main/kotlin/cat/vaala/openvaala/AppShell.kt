package cat.vaala.openvaala

import androidx.activity.compose.BackHandler
import androidx.activity.compose.PredictiveBackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DrawerValue
import androidx.compose.material3.LocalContentColor
import androidx.compose.material3.IconButton
import androidx.compose.material3.ModalDrawerSheet
import androidx.compose.material3.ModalNavigationDrawer
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.rememberDrawerState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.key
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.hideFromAccessibility
import androidx.compose.ui.platform.LocalContext
import android.content.Context
import kotlinx.coroutines.flow.collectLatest
import cat.vaala.openvaala.client.RuntimeConnectionException
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cat.vaala.openvaala.client.ConnectionStatus
import cat.vaala.openvaala.client.ConversationSync
import cat.vaala.openvaala.client.ServerProfile
import cat.vaala.openvaala.protocol.ConversationID
import cat.vaala.openvaala.protocol.ConversationParams
import cat.vaala.openvaala.protocol.GetSessionParams
import cat.vaala.openvaala.protocol.RuntimeMethods
import cat.vaala.openvaala.protocol.SessionID
import java.util.UUID
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

// AppShell 组合左侧抽屉、主画布（ConversationPage / NewConversationCanvas）、子会话栈与管理半屏。
@Composable
fun AppShell(
    library: ServerLibrary,
    initialDrawerOpen: Boolean = false,
    initialShowsServers: Boolean = false,
    initialShowsEditor: Boolean = false,
    initialShowsScanner: Boolean = false,
    initialShowsArchived: Boolean = false,
    initialShowsConversationInfo: Boolean = false,
    scannerRequestPermissionOnOpen: Boolean = true,
) {
    val colors = LocalAppColors.current
    val scope = rememberCoroutineScope()
    val drawerState = rememberDrawerState(
        initialValue = if (initialDrawerOpen) DrawerValue.Open else DrawerValue.Closed,
    )
    val configuration = LocalConfiguration.current
    val drawerWidth = minOf((configuration.screenWidthDp * 0.84f).dp, 340.dp)
    val density = LocalDensity.current

    var showsServers by remember { mutableStateOf(initialShowsServers) }
    var showsSettings by remember { mutableStateOf(false) }
    val focusManager = LocalFocusManager.current
    fun openSettings() {
        focusManager.clearFocus(force = true)
        showsSettings = true
        scope.launch { drawerState.close() }
    }
    var showsArchived by remember { mutableStateOf(initialShowsArchived) }
    var editorState by remember {
        mutableStateOf<EditorDialogState?>(
            if (initialShowsEditor) EditorDialogState(profile = null, openScanner = initialShowsScanner) else null,
        )
    }
    var newCanvasSeed by remember { mutableStateOf(UUID.randomUUID().toString()) }
    var forkDraft by remember { mutableStateOf<NewConversationDraft?>(null) }
    val drafts = LocalContext.current.getSharedPreferences("composer_drafts", Context.MODE_PRIVATE)
    val workspaces = remember(library) { mutableMapOf<WorkspaceKey, ConversationWorkspaceItems>() }
    var predictiveBackProgress by remember { mutableFloatStateOf(0f) }

    val currentRoute = library.lastRoute
    val isRouteInvalid = currentRoute != null && (
        library.profiles.none { it.id == currentRoute.profileId } ||
            (library.getServerId(currentRoute.profileId)?.let { it != currentRoute.serverId } == true) ||
            library.getStatus(currentRoute.profileId).let {
                it == ConnectionStatus.Unauthorized ||
                    it == ConnectionStatus.UntrustedTarget ||
                    it == ConnectionStatus.Incompatible
            }
        )

    val activeConnection = currentRoute?.takeUnless { isRouteInvalid }?.let { library.getConnection(it.profileId) }
    var workspace by remember { mutableStateOf<ConversationWorkspaceItems?>(null) }
    val selectedWorkspace = workspace?.takeIf { it.route.workspaceKey() == currentRoute?.workspaceKey() && it.connection === activeConnection }
    val destinationStack = remember(currentRoute?.workspaceKey(), activeConnection) { mutableStateListOf<WorkspaceDestination>() }
    var showsWorkspace by remember(selectedWorkspace) { mutableStateOf(false) }
    var closeTarget by remember(selectedWorkspace) { mutableStateOf<Any?>(null) }
    val destination = destinationStack.lastOrNull()
    val workspaceEntries = library.profiles.associate { profile ->
        profile.id to (library.getServerId(profile.id) to library.getConnection(profile.id))
    }
    LaunchedEffect(workspaceEntries, currentRoute?.workspaceKey(), activeConnection) {
        val expired = workspaces.values.filter {
            val entry = workspaceEntries[it.route.profileId]
            entry == null || (entry.first != null && (entry.first != it.route.serverId || entry.second !== it.connection))
        }
        expired.forEach {
            workspaces.remove(it.route.workspaceKey())
            it.stopItems()
        }
        workspace = if (currentRoute != null && activeConnection != null &&
            workspaceEntries[currentRoute.profileId]?.first == currentRoute.serverId) {
            workspaces.getOrPut(currentRoute.workspaceKey()) {
                ConversationWorkspaceItems(currentRoute, activeConnection, drafts, scope).also { it.restoreItems() }
            }
        } else null
    }
    LaunchedEffect(library) {
        snapshotFlow { workspace }.collectLatest { selected -> selected?.runRoot(library) }
    }
    val sides = selectedWorkspace?.sides?.toList().orEmpty()
    LaunchedEffect(sides, destination) {
        destinationStack.removeAll { item -> item is WorkspaceDestination.Side && sides.none { it.id == item.id } }
    }
    fun navigate(next: WorkspaceDestination?, replace: Boolean) {
        showsWorkspace = false
        if (destinationStack.lastOrNull() == next) return
        if (next == null) destinationStack.clear()
        else {
            if (replace && destinationStack.isNotEmpty()) destinationStack.removeAt(destinationStack.lastIndex)
            destinationStack.add(next)
        }
    }
    val back: () -> Unit = { if (destinationStack.isNotEmpty()) destinationStack.removeAt(destinationStack.lastIndex) }

    LaunchedEffect(isRouteInvalid) {
        if (isRouteInvalid) {
            library.lastRoute = null
            destinationStack.clear()
        }
    }

    fun openConversation(route: ConversationRoute) {
        library.select(route.profileId)
        library.rememberNewConversationEnvironment(
            ConversationEnvironment(
                agentName = route.agentName,
                executorId = route.workspaceExecutorId,
                directory = route.workspaceDirectory,
            ),
            serverId = route.serverId,
        )
        forkDraft = null
        destinationStack.clear()
        library.lastRoute = route
        scope.launch { drawerState.close() }
    }

    fun startNewConversation(profileId: String? = null, fork: NewConversationDraft? = null) {
        val targetProfile = profileId ?: fork?.forkSource?.profileId
        if (targetProfile != null) library.select(targetProfile)
        forkDraft = fork
        destinationStack.clear()
        library.lastRoute = null
        newCanvasSeed = UUID.randomUUID().toString()
        scope.launch { drawerState.close() }
    }

    fun openRelatedConversation(conversationId: ConversationID, fromRoute: ConversationRoute) {
        val conn = library.getConnection(fromRoute.profileId) ?: return
        scope.launch {
            runCatching {
                val conv = conn.call(RuntimeMethods.conversationRead, ConversationParams(conversationID = conversationId)).conversation
                val root = conn.call(RuntimeMethods.sessionGet, GetSessionParams(sessionID = conv.rootSessionID)).session
                if (library.lastRoute?.workspaceKey() != fromRoute.workspaceKey()) return@launch
                openConversation(
                    ConversationRoute.fromConversation(
                        serverId = fromRoute.serverId,
                        profileId = fromRoute.profileId,
                        conversation = conv,
                        root = root,
                    ),
                )
            }
        }
    }

    BackHandler(enabled = drawerState.isOpen && !showsSettings) {
        scope.launch { drawerState.close() }
    }

    PredictiveBackHandler(enabled = !showsSettings && destinationStack.isNotEmpty() && !drawerState.isOpen) { progressFlow ->
        try {
            progressFlow.collect { backEvent ->
                predictiveBackProgress = backEvent.progress
            }
            if (destinationStack.isNotEmpty()) {
                back()
            }
        } catch (e: CancellationException) {
            throw e
        } finally {
            predictiveBackProgress = 0f
        }
    }

    CompositionLocalProvider(LocalMarkdownFonts provides library.markdownFonts) {
      Box(Modifier.fillMaxSize()) {
        ModalNavigationDrawer(
            drawerState = drawerState,
            modifier = if (showsSettings) Modifier.clearAndSetSemantics { hideFromAccessibility() } else Modifier,
            gesturesEnabled = !showsSettings && destinationStack.isEmpty() && library.profiles.isNotEmpty(),
            scrimColor = Color.Black.copy(alpha = 0.32f),
            drawerContent = {
                ModalDrawerSheet(
                    modifier = Modifier.width(drawerWidth).fillMaxHeight(),
                    drawerContainerColor = colors.canvas,
                    drawerContentColor = colors.ink,
                    drawerTonalElevation = 0.dp,
                ) {
                    ConversationDrawerContent(
                        library = library,
                        currentRoute = library.lastRoute,
                        onOpenConversation = ::openConversation,
                        onNewInProject = { profileId, executorId, directory ->
                            library.getServerId(profileId)?.let { sid ->
                                val prev = library.getNewConversationEnvironment(sid)
                                library.rememberNewConversationEnvironment(
                                    ConversationEnvironment(
                                        agentName = prev?.agentName,
                                        executorId = executorId,
                                        directory = directory,
                                    ),
                                    serverId = sid,
                                )
                            }
                            startNewConversation(profileId = profileId)
                        },
                        onForkConversation = { route ->
                            startNewConversation(fork = NewConversationDraft(forkSource = route))
                        },
                        onOpenServers = {
                            scope.launch { drawerState.close() }
                            showsServers = true
                        },
                        onEditServer = { profile ->
                            scope.launch { drawerState.close() }
                            editorState = EditorDialogState(profile = profile)
                        },
                        onOpenSettings = ::openSettings,
                        onOpenArchived = {
                            scope.launch { drawerState.close() }
                            showsArchived = true
                        },
                        onConversationDeleted = { deleted ->
                            val opened = library.lastRoute
                            if (opened?.serverId == deleted.serverId && opened.conversationId == deleted.conversationId) {
                                startNewConversation()
                            }
                        },
                    )
                }
            },
        ) {
            val activeRoute = library.lastRoute
            val shiftPx = with(density) { (predictiveBackProgress * 72.dp.toPx()) }
            Box(
                modifier = Modifier
                    .fillMaxSize()
                    .background(colors.canvas)
                    .graphicsLayer { translationX = shiftPx },
            ) {
                when {
                    library.profiles.isEmpty() -> {
                        EmptyServerCanvas(
                            onAddServer = { editorState = EditorDialogState(profile = null) },
                            onOpenSettings = ::openSettings,
                        )
                    }
                    activeRoute != null && !isRouteInvalid -> {
                        val items = selectedWorkspace
                        val rootSync = items?.rootSync
                        if (items != null && rootSync != null) {
                            key(items, destination) {
                                val side = (destination as? WorkspaceDestination.Side)?.let { target -> items.sides.firstOrNull { it.id == target.id } }
                                val terminal = (destination as? WorkspaceDestination.Terminal)?.let { target -> items.terminals.firstOrNull { it.id == target.id } }
                                val sub = (destination as? WorkspaceDestination.SubSession)?.let { items.rootScreen?.sessions?.get(it.id) }
                                val subSync = if (sub == null) null else remember(rootSync, sub.session.id) {
                                    ConversationSync(activeRoute.conversationId, items.connection, activeRoute.sessionId, activeRoute.title, sub)
                                }
                                LaunchedEffect(subSync) { subSync?.run() }
                                if (terminal != null) {
                                    TerminalPage(terminal.display, back, { showsWorkspace = true }, { closeTarget = terminal }, {
                                        val restarted = items.openTerminal(restart = terminal)
                                        navigate(WorkspaceDestination.Terminal(restarted.id), replace = true)
                                    })
                                } else {
                                    ConversationPage(
                                        library = library,
                                        route = side?.let { activeRoute.copy(conversationId = it.id, sessionId = it.rootSessionID, archived = false) } ?: activeRoute,
                                        sync = side?.sync ?: subSync ?: rootSync,
                                        sessionId = sub?.session?.id,
                                        onOpenSession = { sid ->
                                            if (sid != activeRoute.sessionId) navigate(WorkspaceDestination.SubSession(sid), replace = false)
                                        },
                                        onOpenDrawer = { scope.launch { drawerState.open() } },
                                        onNewConversation = { startNewConversation() },
                                        onBack = back,
                                        onFork = if (side == null) ({ draft -> startNewConversation(fork = draft) }) else null,
                                        onOpenConversation = if (side == null) ({ relatedId -> openRelatedConversation(relatedId, activeRoute) }) else null,
                                        initialShowsInfoSheet = initialShowsConversationInfo,
                                        workspace = items,
                                        side = side,
                                        onOpenSideConversation = { id ->
                                            if (library.lastRoute?.workspaceKey() == items.route.workspaceKey()) navigate(WorkspaceDestination.Side(id), replace = true)
                                        },
                                        onWorkspace = { showsWorkspace = true },
                                        onCloseSide = side?.let { { closeTarget = it } },
                                    )
                                }
                            }
                        } else {
                            ConnectingConversationPlaceholder(
                                title = activeRoute.title.ifEmpty { "对话" },
                                isConnecting = library.getStatus(activeRoute.profileId).let {
                                    it == null || it == ConnectionStatus.Connecting
                                },
                                onOpenDrawer = { scope.launch { drawerState.open() } },
                                onNewConversation = { startNewConversation() },
                            )
                        }
                    }
                    else -> {
                        NewConversationCanvas(
                            library = library,
                            draft = forkDraft ?: NewConversationDraft(),
                            onCreated = { createdRoute, connection, remainingDraft ->
                                if (remainingDraft != null) {
                                    val target = workspaces.getOrPut(createdRoute.workspaceKey()) {
                                        ConversationWorkspaceItems(createdRoute, connection, drafts, scope).also { it.restoreItems() }
                                    }
                                    remainingDraft.moveDraftTo(target.mainDraft)
                                }
                                openConversation(createdRoute)
                                scope.launch { library.refresh() }
                            },
                            onOpenDrawer = { scope.launch { drawerState.open() } },
                            onCancelFork = { forkDraft = null },
                        )
                    }
                }
            }
        }

        if (showsSettings) {
            Box(Modifier.fillMaxSize().background(colors.canvas).pointerInput(Unit) {
                awaitPointerEventScope { while (true) awaitPointerEvent() }
            }) {
                CompositionLocalProvider(LocalContentColor provides colors.ink) {
                    SettingsPage(
                        library = library,
                        openedRoute = selectedWorkspace?.route,
                        onBack = { showsSettings = false },
                        onOpenServers = { showsServers = true },
                        onEditServer = { editorState = EditorDialogState(profile = it) },
                    )
                }
            }
        }
      }

        val items = selectedWorkspace
        val rootSync = items?.rootSync
        val root = items?.rootScreen
        if (showsWorkspace && items != null && rootSync != null && root != null) {
            WorkspaceSheet(root, rootSync, items, destination,
                library.getRunningTerminals(items.route.profileId, items.route.conversationId).orEmpty(),
                onSelect = { navigate(it, replace = true) },
                onCloseSide = { closeTarget = it }, onCloseTerminal = { closeTarget = it },
                onNewSide = {
                    showsWorkspace = false
                    val source = root.conversation
                    if (source != null) scope.launch {
                        try {
                            val side = items.openSideConversation("", source)
                            if (library.lastRoute?.workspaceKey() == items.route.workspaceKey()) navigate(WorkspaceDestination.Side(side.id), replace = true)
                        } catch (error: Exception) {
                            if (error is CancellationException) throw error
                            items.notice = error.message ?: "无法新建旁支"
                        }
                    }
                },
                onDismiss = { showsWorkspace = false },
            )
        }
        if (items != null) when (val target = closeTarget) {
            is WorkspaceTerminal -> TerminalCloseConfirmation({ closeTarget = null }) {
                closeTarget = null
                scope.launch {
                    try {
                        items.closeTerminal(target)
                        destinationStack.remove(WorkspaceDestination.Terminal(target.id))
                    } catch (error: RuntimeConnectionException) {
                        items.notice = error.message ?: "关闭终端未确认"
                    }
                }
            }
            is SideConversation -> androidx.compose.material3.AlertDialog(
                onDismissRequest = { closeTarget = null }, title = { Text("关闭旁支？") },
                text = { Text("此旁支将从工作区移除，不影响主对话。") },
                dismissButton = { androidx.compose.material3.TextButton(onClick = { closeTarget = null }) { Text("取消") } },
                confirmButton = { androidx.compose.material3.TextButton(onClick = {
                    closeTarget = null
                    scope.launch { items.closeSideConversation(target.id) }
                }) { Text("关闭旁支", color = colors.danger) } },
            )
        }
        items?.notice?.takeUnless { showsSettings }?.let { notice ->
            androidx.compose.material3.AlertDialog(onDismissRequest = { items.notice = null },
                text = { Text(notice) }, confirmButton = {
                    androidx.compose.material3.TextButton(onClick = { items.notice = null }) { Text("完成") }
                })
        }

        if (showsServers) {
            ServerManagerSheet(
                library = library,
                onSelectProfile = { profileId ->
                    if (library.selectedProfileId != profileId) {
                        startNewConversation(profileId = profileId)
                    } else {
                        library.select(profileId)
                    }
                },
                onAddServer = {
                    showsServers = false
                    editorState = EditorDialogState(profile = null)
                },
                onEditServer = { profile ->
                    showsServers = false
                    editorState = EditorDialogState(profile = profile)
                },
                onDismiss = { showsServers = false },
            )
        }

        val currentEditor = editorState
        if (currentEditor != null) {
            ServerEditorSheet(
                library = library,
                editingProfile = currentEditor.profile,
                onDismiss = { editorState = null },
                initialShowsScanner = currentEditor.openScanner,
                scannerRequestPermissionOnOpen = scannerRequestPermissionOnOpen,
            )
        }

        if (showsArchived) {
            ArchivedConversationsSheet(
                library = library,
                onOpenConversation = ::openConversation,
                onDismiss = { showsArchived = false },
            )
        }
    }
}

private data class EditorDialogState(
    val profile: ServerProfile?,
    val openScanner: Boolean = false,
)

@Composable
private fun EmptyServerCanvas(onAddServer: () -> Unit, onOpenSettings: () -> Unit) {
    val colors = LocalAppColors.current
    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(colors.canvas)
            .safeDrawingPadding()
            .padding(28.dp),
        verticalArrangement = Arrangement.Center,
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        AppIcon(
            resId = R.drawable.ic_dns,
            contentDescription = null,
            modifier = Modifier.size(36.dp),
            tint = colors.ink,
        )
        Spacer(Modifier.height(14.dp))
        Text(
            text = "还没有服务器",
            color = colors.ink,
            fontSize = 23.sp,
            fontWeight = FontWeight.SemiBold,
        )
        Spacer(Modifier.height(8.dp))
        Text(
            text = "连接一台 OpenVaala 服务器，即可开始对话。",
            color = colors.secondaryInk,
            fontSize = 15.sp,
            textAlign = TextAlign.Center,
        )
        Spacer(Modifier.height(22.dp))
        Button(
            onClick = onAddServer,
            shape = CircleShape,
            colors = ButtonDefaults.buttonColors(
                containerColor = colors.actionFill,
                contentColor = colors.actionInk,
            ),
            modifier = Modifier
                .height(48.dp)
                .testTag("empty-add-server"),
        ) {
            Text(
                text = "添加服务器",
                fontSize = 15.sp,
                fontWeight = FontWeight.SemiBold,
                modifier = Modifier.padding(horizontal = 12.dp),
            )
        }
        TextButton(onClick = onOpenSettings, modifier = Modifier.height(48.dp).testTag("empty-settings")) {
            AppIcon(resId = R.drawable.ic_settings, contentDescription = null, tint = colors.ink)
            Spacer(Modifier.width(8.dp))
            Text("设置", color = colors.ink)
        }
    }
}

@Composable
private fun ConnectingConversationPlaceholder(
    title: String,
    isConnecting: Boolean,
    onOpenDrawer: () -> Unit,
    onNewConversation: () -> Unit,
) {
    val colors = LocalAppColors.current
    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(colors.canvas)
            .safeDrawingPadding()
            .padding(8.dp),
    ) {
        IconButton(
            onClick = onOpenDrawer,
            modifier = Modifier.align(Alignment.TopStart).testTag("open-drawer-button"),
        ) {
            AppIcon(R.drawable.ic_menu, "打开对话列表", tint = colors.ink)
        }
        IconButton(
            onClick = onNewConversation,
            modifier = Modifier.align(Alignment.TopEnd).testTag("new-conversation-button"),
        ) {
            AppIcon(R.drawable.ic_edit_square, "新建对话", tint = colors.ink)
        }
        Column(
            modifier = Modifier.align(Alignment.Center),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Text(title, color = colors.ink, fontSize = 17.sp, fontWeight = FontWeight.SemiBold)
            if (isConnecting) {
                CircularProgressIndicator(modifier = Modifier.size(18.dp), strokeWidth = 1.5.dp, color = colors.ink)
                Text("正在连接服务器", color = colors.secondaryInk, fontSize = 13.5.sp)
            } else {
                AppIcon(R.drawable.ic_wifi_off, null, Modifier.size(28.dp), colors.secondaryInk)
                Text("服务器未连接", color = colors.secondaryInk, fontSize = 13.5.sp)
            }
        }
    }
}
