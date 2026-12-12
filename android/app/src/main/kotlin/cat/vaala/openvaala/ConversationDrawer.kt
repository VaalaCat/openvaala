package cat.vaala.openvaala

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.OutlinedTextFieldDefaults
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cat.vaala.openvaala.client.ConnectionStatus
import cat.vaala.openvaala.client.RuntimeConnection
import cat.vaala.openvaala.client.ServerProfile
import cat.vaala.openvaala.protocol.ConversationParams
import cat.vaala.openvaala.protocol.ProjectParams
import cat.vaala.openvaala.protocol.RuntimeMethods
import cat.vaala.openvaala.protocol.SetConversationArchivedParams
import cat.vaala.openvaala.protocol.SetConversationTitleParams
import cat.vaala.openvaala.protocol.SetProjectNameParams
import cat.vaala.openvaala.protocol.TurnStatus
import java.text.SimpleDateFormat
import java.util.Calendar
import java.util.Date
import java.util.Locale
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

// ConversationDrawer 提供搜索、分组、来源/服务器筛选、项目与对话操作、服务器管理与设置入口。
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun ConversationDrawerContent(
    library: ServerLibrary,
    currentRoute: ConversationRoute?,
    onOpenConversation: (ConversationRoute) -> Unit,
    onNewInProject: (profileId: String, executorId: String, directory: String) -> Unit,
    onForkConversation: (ConversationRoute) -> Unit,
    onOpenServers: () -> Unit,
    onEditServer: (ServerProfile) -> Unit,
    onOpenSettings: () -> Unit,
    onOpenArchived: () -> Unit,
    onConversationDeleted: (ConversationRoute) -> Unit,
    modifier: Modifier = Modifier,
) {
    val colors = LocalAppColors.current
    val scope = rememberCoroutineScope()

    var searchInput by remember { mutableStateOf(library.filter.search) }
    var grouping by remember { mutableStateOf(ConversationGrouping.Project) }
    var showsFilterMenu by remember { mutableStateOf(false) }
    var renameDialog by remember { mutableStateOf<DrawerRenameTarget?>(null) }
    var deleteDialog by remember { mutableStateOf<DrawerDeleteTarget?>(null) }
    var actionError by remember { mutableStateOf<String?>(null) }

    LaunchedEffect(searchInput) {
        if (searchInput.isNotEmpty()) delay(250)
        library.setSearch(searchInput)
    }

    val sections = library.getSections(grouping)
    val showServerSubtitle = library.profiles.size > 1
    val notices = library.visibleProfiles.filter { profile ->
        when (library.getListStatus(profile.id)) {
            is ServerListStatus.ListFailed,
            ServerListStatus.Unauthorized,
            ServerListStatus.UntrustedTarget,
            is ServerListStatus.CredentialsUnavailable,
            ServerListStatus.Incompatible,
            ServerListStatus.Reconnecting,
            ServerListStatus.Disconnected,
            -> true
            else -> false
        }
    }

    Column(
        modifier = modifier
            .fillMaxHeight()
            .background(colors.canvas)
            .statusBarsPadding()
            .navigationBarsPadding(),
    ) {
        // 顶部搜索与分组区
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 10.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Row(
                    modifier = Modifier
                        .weight(1f)
                        .height(40.dp)
                        .clip(CircleShape)
                        .background(colors.quietFill)
                        .padding(horizontal = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    AppIcon(
                        resId = R.drawable.ic_search,
                        contentDescription = null,
                        modifier = Modifier.size(16.dp),
                        tint = colors.secondaryInk,
                    )
                    Box(modifier = Modifier.weight(1f), contentAlignment = Alignment.CenterStart) {
                        if (searchInput.isEmpty()) {
                            Text("搜索对话", color = colors.secondaryInk, fontSize = 15.sp, maxLines = 1)
                        }
                        BasicTextField(
                            value = searchInput,
                            onValueChange = { searchInput = it },
                            singleLine = true,
                            textStyle = TextStyle(color = colors.ink, fontSize = 15.sp),
                            cursorBrush = SolidColor(colors.ink),
                            modifier = Modifier.fillMaxWidth().testTag("drawer-search-input"),
                        )
                    }
                    if (searchInput.isNotEmpty()) {
                        Box(
                            modifier = Modifier
                                .size(28.dp)
                                .clip(CircleShape)
                                .clickable { searchInput = "" },
                            contentAlignment = Alignment.Center,
                        ) {
                            AppIcon(
                                resId = R.drawable.ic_close,
                                contentDescription = "清空搜索",
                                modifier = Modifier.size(16.dp),
                                tint = colors.secondaryInk,
                            )
                        }
                    }
                }

                Box {
                    val isFiltered = library.filter.source != ServerListSource.Local.rawValue || library.hiddenProfiles.isNotEmpty()
                    Box(
                        modifier = Modifier
                            .size(48.dp)
                            .clickable { showsFilterMenu = true }
                            .testTag("drawer-filter-button"),
                        contentAlignment = Alignment.Center,
                    ) {
                        Box(
                            modifier = Modifier
                                .size(38.dp)
                                .clip(CircleShape)
                                .background(if (isFiltered) colors.actionFill else colors.quietFill),
                            contentAlignment = Alignment.Center,
                        ) {
                            AppIcon(
                                resId = R.drawable.ic_filter_list,
                                contentDescription = "筛选对话",
                                modifier = Modifier.size(18.dp),
                                tint = if (isFiltered) colors.actionInk else colors.ink,
                            )
                        }
                    }

                    DropdownMenu(
                        expanded = showsFilterMenu,
                        onDismissRequest = { showsFilterMenu = false },
                        containerColor = colors.sheet,
                    ) {
                        ServerListSource.entries.forEach { source ->
                            val selected = library.filter.source == source.rawValue
                            DropdownMenuItem(
                                text = { Text(source.title, color = colors.ink) },
                                trailingIcon = if (selected) {
                                    {
                                        AppIcon(
                                            resId = R.drawable.ic_check,
                                            contentDescription = null,
                                            modifier = Modifier.size(16.dp),
                                            tint = colors.ink,
                                        )
                                    }
                                } else null,
                                onClick = {
                                    showsFilterMenu = false
                                    scope.launch { library.setSource(source) }
                                },
                                modifier = Modifier.testTag("drawer-source-${source.rawValue}"),
                            )
                        }
                        if (library.profiles.size > 1) {
                            HorizontalDivider(thickness = 0.5.dp, color = colors.hairline)
                            library.profiles.forEach { profile ->
                                val visible = !library.hiddenProfiles.contains(profile.id)
                                DropdownMenuItem(
                                    text = { Text(profile.displayName, color = colors.ink, maxLines = 1, overflow = TextOverflow.Ellipsis) },
                                    trailingIcon = {
                                        AppIcon(
                                            resId = if (visible) R.drawable.ic_check else R.drawable.ic_visibility_off,
                                            contentDescription = null,
                                            modifier = Modifier.size(16.dp),
                                            tint = if (visible) colors.ink else colors.secondaryInk,
                                        )
                                    },
                                    onClick = { library.toggleServerVisibility(profile.id) },
                                )
                            }
                        }
                        HorizontalDivider(thickness = 0.5.dp, color = colors.hairline)
                        DropdownMenuItem(
                            text = { Text("已归档", color = colors.ink) },
                            leadingIcon = {
                                AppIcon(
                                    resId = R.drawable.ic_archive,
                                    contentDescription = null,
                                    modifier = Modifier.size(18.dp),
                                    tint = colors.secondaryInk,
                                )
                            },
                            onClick = {
                                showsFilterMenu = false
                                onOpenArchived()
                            },
                            modifier = Modifier.testTag("drawer-open-archived"),
                        )
                    }
                }
            }

            // 按项目 / 按时间 分段切换
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(36.dp)
                    .clip(RoundedCornerShape(10.dp))
                    .background(colors.quietFill)
                    .padding(3.dp),
                horizontalArrangement = Arrangement.spacedBy(3.dp),
            ) {
                ConversationGrouping.entries.forEach { mode ->
                    val selected = grouping == mode
                    Box(
                        modifier = Modifier
                            .weight(1f)
                            .fillMaxHeight()
                            .clip(RoundedCornerShape(8.dp))
                            .background(if (selected) colors.canvas else Color.Transparent)
                            .clickable { grouping = mode }
                            .testTag("drawer-grouping-${mode.name.lowercase()}"),
                        contentAlignment = Alignment.Center,
                    ) {
                        Text(
                            text = mode.title,
                            color = if (selected) colors.ink else colors.secondaryInk,
                            fontSize = 13.sp,
                            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal,
                            maxLines = 1,
                        )
                    }
                }
            }

            // 离线、凭据错误、列表读取失败提示
            notices.forEach { profile ->
                val status = library.getListStatus(profile.id)
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 36.dp)
                        .clip(RoundedCornerShape(10.dp))
                        .background(colors.quietFill)
                        .padding(horizontal = 10.dp, vertical = 6.dp)
                        .testTag("drawer-status-notice-${profile.id}"),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    AppIcon(
                        resId = R.drawable.ic_error_outline,
                        contentDescription = null,
                        modifier = Modifier.size(15.dp),
                        tint = if (status.editsCredentials) colors.danger else colors.warning,
                    )
                    Text(
                        text = profile.displayName,
                        color = colors.ink,
                        fontSize = 12.sp,
                        fontWeight = FontWeight.Medium,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    Text(
                        text = status.title,
                        color = colors.secondaryInk,
                        fontSize = 12.sp,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f),
                    )
                    if (status == ServerListStatus.Reconnecting) {
                        Text(
                            text = "立即重连",
                            color = colors.ink,
                            fontSize = 12.sp,
                            fontWeight = FontWeight.SemiBold,
                            modifier = Modifier
                                .testTag("drawer-reconnect-${profile.id}")
                                .clickable { scope.launch { library.getConnection(profile.id)?.reconnect() } }
                                .padding(horizontal = 6.dp, vertical = 4.dp),
                        )
                    } else if (status is ServerListStatus.ListFailed) {
                        Text(
                            text = "重试",
                            color = colors.ink,
                            fontSize = 12.sp,
                            fontWeight = FontWeight.SemiBold,
                            modifier = Modifier
                                .clickable { scope.launch { library.retryList(profile.id) } }
                                .padding(horizontal = 6.dp, vertical = 4.dp),
                        )
                    } else if (status.editsCredentials) {
                        Text(
                            text = "编辑",
                            color = colors.ink,
                            fontSize = 12.sp,
                            fontWeight = FontWeight.SemiBold,
                            modifier = Modifier
                                .clickable { onEditServer(profile) }
                                .padding(horizontal = 6.dp, vertical = 4.dp),
                        )
                    }
                }
            }
        }

        // 中部可滚动对话列表
        LazyColumn(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .padding(horizontal = 12.dp),
        ) {
            if (sections.isEmpty()) {
                item(key = "empty-placeholder") {
                    Text(
                        text = if (searchInput.isEmpty()) "暂无对话" else "未找到对话",
                        color = colors.secondaryInk,
                        fontSize = 13.sp,
                        modifier = Modifier.padding(horizontal = 12.dp, vertical = 14.dp),
                    )
                }
            }
            sections.forEach { section ->
                stickyHeader(key = "header-${section.storageKey}") {
                    DrawerSectionHeader(
                        section = section,
                        showServerDetail = showServerSubtitle,
                        isCollapsed = library.isProjectCollapsed(section),
                        connection = (section.id as? ConversationSection.Id.Project)?.let { library.getConnection(it.profileId) },
                        onToggleCollapse = { library.toggleProjectCollapse(section.storageKey) },
                        onNewInProject = {
                            val id = section.id as? ConversationSection.Id.Project ?: return@DrawerSectionHeader
                            onNewInProject(id.profileId, id.executorId, id.directory)
                        },
                        onRenameProject = { conn, params, currentName ->
                            renameDialog = DrawerRenameTarget.ProjectTarget(conn, params, currentName)
                        },
                        onDeleteProject = { conn, params ->
                            deleteDialog = DrawerDeleteTarget.ProjectTarget(conn, params)
                        },
                    )
                }
                if (!library.isProjectCollapsed(section)) {
                    items(
                        items = section.rows,
                        key = { "${it.id.serverId}:${it.id.conversationId}" },
                    ) { row ->
                        val isSelected = currentRoute?.serverId == row.id.serverId &&
                            currentRoute.conversationId == row.id.conversationId
                        DrawerConversationRow(
                            row = row,
                            isSelected = isSelected,
                            showSubtitle = grouping == ConversationGrouping.Time &&
                                (showServerSubtitle || row.id.workspaceDirectory != null),
                            showServer = showServerSubtitle && grouping == ConversationGrouping.Time,
                            connection = library.getConnection(row.profileId),
                            onClick = { onOpenConversation(row.id) },
                            onRename = { conn ->
                                renameDialog = DrawerRenameTarget.ConversationTarget(conn, row.id, row.entry.conversation.title.orEmpty())
                            },
                            onFork = { onForkConversation(row.id) },
                            onToggleArchive = { conn ->
                                scope.launch {
                                    runCatching {
                                        val archived = row.id.archived == true
                                        conn.call(
                                            RuntimeMethods.conversationSetArchived,
                                            SetConversationArchivedParams(conversationID = row.id.conversationId, archived = !archived),
                                        )
                                        library.removeCachedConversation(row.id)
                                        library.refresh()
                                    }.onFailure { actionError = it.message ?: "操作失败" }
                                }
                            },
                            onDelete = { conn ->
                                deleteDialog = DrawerDeleteTarget.ConversationTarget(conn, row.id)
                            },
                        )
                    }
                }
            }

            // 分页加载更多
            library.visibleProfiles.forEach { profile ->
                val key = ServerListKey(profileId = profile.id, filter = library.filter)
                val page = library.pages[key]
                if (library.getStatus(profile.id) == ConnectionStatus.Connected && page?.canLoadNext == true) {
                    item(key = "load-more-${profile.id}") {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .heightIn(min = 48.dp)
                                .clickable { scope.launch { runCatching { library.loadNextPage(key) } } }
                                .padding(horizontal = 12.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            Text("加载更多", color = colors.ink, fontSize = 13.sp)
                            if (showServerSubtitle) {
                                Text(profile.displayName, color = colors.secondaryInk, fontSize = 12.sp)
                            }
                        }
                    }
                }
            }
        }

        HorizontalDivider(thickness = 0.5.dp, color = colors.hairline)

        // 底栏：左服务器管理，右设置，同一行水平中线对齐
        val onlineCount = library.profiles.count { library.getStatus(it.id) == ConnectionStatus.Connected }
        val dotColor = when {
            onlineCount == 0 && library.profiles.any { library.getStatus(it.id) == ConnectionStatus.Reconnecting } -> colors.warning
            onlineCount == 0 -> colors.secondaryInk
            onlineCount == library.profiles.size -> colors.successIndicator
            else -> colors.warning
        }
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Box(
                modifier = Modifier
                    .weight(1f, fill = false)
                    .heightIn(min = 48.dp)
                    .clickable(onClick = onOpenServers)
                    .testTag("drawer-server-manager"),
                contentAlignment = Alignment.CenterStart,
            ) {
                Row(
                    modifier = Modifier
                        .height(38.dp)
                        .clip(CircleShape)
                        .background(colors.quietFill)
                        .padding(horizontal = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Box(
                        modifier = Modifier
                            .size(8.dp)
                            .clip(CircleShape)
                            .background(dotColor),
                    )
                    AppIcon(
                        resId = R.drawable.ic_dns,
                        contentDescription = null,
                        modifier = Modifier.size(16.dp),
                        tint = colors.ink,
                    )
                    Text(
                        text = if (library.profiles.size == 1) {
                            library.profiles.first().displayName
                        } else {
                            "$onlineCount 台在线"
                        },
                        color = colors.ink,
                        fontSize = 14.sp,
                        fontWeight = FontWeight.Medium,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f, fill = false),
                    )
                    AppIcon(
                        resId = R.drawable.ic_chevron_right,
                        contentDescription = null,
                        modifier = Modifier.size(16.dp),
                        tint = colors.secondaryInk,
                    )
                }
            }

            Spacer(Modifier.width(8.dp))

            Box(
                modifier = Modifier
                    .size(48.dp)
                    .clickable(onClick = onOpenSettings)
                    .testTag("drawer-settings"),
                contentAlignment = Alignment.Center,
            ) {
                Box(
                    modifier = Modifier
                        .size(38.dp)
                        .clip(CircleShape)
                        .background(colors.quietFill),
                    contentAlignment = Alignment.Center,
                ) {
                    AppIcon(
                        resId = R.drawable.ic_settings,
                        contentDescription = "设置",
                        modifier = Modifier.size(18.dp),
                        tint = colors.ink,
                    )
                }
            }
        }
    }

    // 重命名对话框
    val rename = renameDialog
    if (rename != null) {
        var draftText by remember(rename) { mutableStateOf(rename.initialValue) }
        AlertDialog(
            onDismissRequest = { renameDialog = null },
            containerColor = colors.sheet,
            titleContentColor = colors.ink,
            title = { Text("重命名") },
            text = {
                OutlinedTextField(
                    value = draftText,
                    onValueChange = { draftText = it },
                    singleLine = true,
                    colors = OutlinedTextFieldDefaults.colors(
                        focusedTextColor = colors.ink,
                        unfocusedTextColor = colors.ink,
                        cursorColor = colors.ink,
                        focusedBorderColor = colors.ink,
                        unfocusedBorderColor = colors.hairline,
                    ),
                )
            },
            confirmButton = {
                TextButton(
                    enabled = draftText.trim().isNotEmpty(),
                    onClick = {
                        val trimmed = draftText.trim()
                        renameDialog = null
                        scope.launch {
                            runCatching {
                                when (rename) {
                                    is DrawerRenameTarget.ConversationTarget -> {
                                        rename.connection.call(
                                            RuntimeMethods.conversationSetTitle,
                                            SetConversationTitleParams(conversationID = rename.route.conversationId, title = trimmed),
                                        )
                                    }
                                    is DrawerRenameTarget.ProjectTarget -> {
                                        rename.connection.call(
                                            RuntimeMethods.projectSetName,
                                            SetProjectNameParams(
                                                executorID = rename.params.executorID,
                                                directory = rename.params.directory,
                                                name = trimmed,
                                            ),
                                        )
                                    }
                                }
                                library.refresh()
                            }.onFailure { actionError = it.message ?: "重命名失败" }
                        }
                    },
                ) {
                    Text("确认", color = colors.ink, fontWeight = FontWeight.SemiBold)
                }
            },
            dismissButton = {
                TextButton(onClick = { renameDialog = null }) {
                    Text("取消", color = colors.secondaryInk)
                }
            },
        )
    }

    // 删除二次确认对话框
    val delete = deleteDialog
    if (delete != null) {
        AlertDialog(
            onDismissRequest = { deleteDialog = null },
            containerColor = colors.sheet,
            titleContentColor = colors.ink,
            textContentColor = colors.secondaryInk,
            title = {
                Text(if (delete is DrawerDeleteTarget.ConversationTarget) "删除对话？" else "删除项目？")
            },
            text = { Text("删除后无法恢复。") },
            confirmButton = {
                TextButton(
                    onClick = {
                        deleteDialog = null
                        scope.launch {
                            runCatching {
                                when (delete) {
                                    is DrawerDeleteTarget.ConversationTarget -> {
                                        delete.connection.call(
                                            RuntimeMethods.conversationDelete,
                                            ConversationParams(conversationID = delete.route.conversationId),
                                        )
                                        library.removeCachedConversation(delete.route)
                                        onConversationDeleted(delete.route)
                                    }
                                    is DrawerDeleteTarget.ProjectTarget -> {
                                        delete.connection.call(RuntimeMethods.projectDelete, delete.params)
                                    }
                                }
                                library.refresh()
                            }.onFailure { actionError = it.message ?: "删除失败" }
                        }
                    },
                ) {
                    Text("确认删除", color = colors.danger, fontWeight = FontWeight.SemiBold)
                }
            },
            dismissButton = {
                TextButton(onClick = { deleteDialog = null }) {
                    Text("取消", color = colors.ink)
                }
            },
        )
    }

    if (actionError != null) {
        AlertDialog(
            onDismissRequest = { actionError = null },
            containerColor = colors.sheet,
            titleContentColor = colors.ink,
            textContentColor = colors.secondaryInk,
            title = { Text("操作失败") },
            text = { Text(actionError.orEmpty()) },
            confirmButton = {
                TextButton(onClick = { actionError = null }) {
                    Text("确定", color = colors.ink)
                }
            },
        )
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun DrawerSectionHeader(
    section: ConversationSection,
    showServerDetail: Boolean,
    isCollapsed: Boolean,
    connection: RuntimeConnection?,
    onToggleCollapse: () -> Unit,
    onNewInProject: () -> Unit,
    onRenameProject: (RuntimeConnection, ProjectParams, String) -> Unit,
    onDeleteProject: (RuntimeConnection, ProjectParams) -> Unit,
) {
    val colors = LocalAppColors.current
    var menuExpanded by remember { mutableStateOf(false) }
    val projectId = section.id as? ConversationSection.Id.Project
    val isRealProject = projectId != null && projectId.directory.isNotEmpty()

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .height(48.dp)
            .background(colors.canvas)
            .padding(start = 12.dp, end = 0.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(modifier = Modifier.weight(1f)) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(48.dp)
                    .then(
                        if (isRealProject) {
                            Modifier.combinedClickable(
                                onClick = onToggleCollapse,
                                onLongClick = { if (connection != null) menuExpanded = true },
                            )
                        } else {
                            Modifier
                        },
                    ),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Text(
                    text = section.title,
                    color = colors.secondaryInk,
                    fontSize = 12.sp,
                    fontWeight = FontWeight.Medium,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                if (showServerDetail && !section.detail.isNullOrEmpty()) {
                    Text(
                        text = section.detail,
                        color = colors.disabledInk,
                        fontSize = 11.sp,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                if (isRealProject) {
                    AppIcon(
                        resId = if (isCollapsed) R.drawable.ic_chevron_right else R.drawable.ic_chevron_down,
                        contentDescription = null,
                        modifier = Modifier.size(14.dp),
                        tint = colors.secondaryInk,
                    )
                }
            }

            if (isRealProject && connection != null && projectId != null) {
                DropdownMenu(
                    expanded = menuExpanded,
                    onDismissRequest = { menuExpanded = false },
                    containerColor = colors.sheet,
                ) {
                    val params = ProjectParams(executorID = projectId.executorId, directory = projectId.directory)
                    DropdownMenuItem(
                        text = { Text("重命名项目", color = colors.ink) },
                        onClick = {
                            menuExpanded = false
                            onRenameProject(connection, params, section.project?.name ?: section.title)
                        },
                    )
                    if (section.project?.hasConversations == false) {
                        DropdownMenuItem(
                            text = { Text("删除项目", color = colors.danger) },
                            onClick = {
                                menuExpanded = false
                                onDeleteProject(connection, params)
                            },
                        )
                    }
                }
            }
        }

        if (isRealProject) {
            Box(
                modifier = Modifier
                    .size(48.dp)
                    .clickable(onClick = onNewInProject)
                    .testTag("drawer-project-new-${projectId?.directory}"),
                contentAlignment = Alignment.Center,
            ) {
                AppIcon(
                    resId = R.drawable.ic_add,
                    contentDescription = "在${section.title}中新建对话",
                    modifier = Modifier.size(18.dp),
                    tint = colors.secondaryInk,
                )
            }
        }
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun DrawerConversationRow(
    row: ConversationRow,
    isSelected: Boolean,
    showSubtitle: Boolean,
    showServer: Boolean,
    connection: RuntimeConnection?,
    onClick: () -> Unit,
    onRename: (RuntimeConnection) -> Unit,
    onFork: () -> Unit,
    onToggleArchive: (RuntimeConnection) -> Unit,
    onDelete: (RuntimeConnection) -> Unit,
) {
    val colors = LocalAppColors.current
    var menuExpanded by remember { mutableStateOf(false) }

    Box(modifier = Modifier.fillMaxWidth()) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .height(48.dp)
                .clip(RoundedCornerShape(10.dp))
                .background(if (isSelected) colors.selection else Color.Transparent)
                .combinedClickable(
                    onClick = onClick,
                    onLongClick = { if (connection != null) menuExpanded = true },
                )
                .padding(horizontal = 12.dp)
                .testTag("drawer-conversation-${row.id.conversationId}"),
            verticalArrangement = Arrangement.Center,
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Text(
                    text = row.title,
                    color = colors.ink,
                    fontSize = 15.sp,
                    fontWeight = if (isSelected) FontWeight.Medium else FontWeight.Normal,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                if (row.isRunning == true) {
                    CircularProgressIndicator(
                        modifier = Modifier.size(12.dp),
                        strokeWidth = 1.5.dp,
                        color = colors.ink,
                    )
                } else if (row.lastResult == TurnStatus.Failed) {
                    AppIcon(
                        resId = R.drawable.ic_error_outline,
                        contentDescription = "失败",
                        modifier = Modifier.size(14.dp),
                        tint = colors.danger,
                    )
                } else if (row.lastResult == TurnStatus.Interrupted) {
                    AppIcon(
                        resId = R.drawable.ic_stop_circle,
                        contentDescription = "已中断",
                        modifier = Modifier.size(14.dp),
                        tint = colors.warning,
                    )
                }
                row.entry.conversation.updatedAt?.let { stamp ->
                    Text(
                        text = relativeConversationTime(stamp),
                        color = colors.secondaryInk,
                        fontSize = 12.sp,
                        maxLines = 1,
                    )
                }
            }
            if (showSubtitle) {
                val path = row.entry.rootSession.external?.cwd ?: row.id.workspaceDirectory
                Row(
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    if (showServer) {
                        Text(row.serverName, color = colors.secondaryInk, fontSize = 11.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    }
                    if (!path.isNullOrEmpty()) {
                        Text(directoryName(path), color = colors.secondaryInk, fontSize = 11.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    }
                }
            }
        }

        if (connection != null) {
            val isArchived = row.id.archived == true
            DropdownMenu(
                expanded = menuExpanded,
                onDismissRequest = { menuExpanded = false },
                containerColor = colors.sheet,
            ) {
                DropdownMenuItem(
                    text = { Text("重命名对话", color = colors.ink) },
                    onClick = {
                        menuExpanded = false
                        onRename(connection)
                    },
                )
                if (!isArchived) {
                    DropdownMenuItem(
                        text = { Text("分叉对话", color = colors.ink) },
                        onClick = {
                            menuExpanded = false
                            onFork()
                        },
                    )
                }
                DropdownMenuItem(
                    text = { Text(if (isArchived) "取消归档" else "归档", color = colors.ink) },
                    onClick = {
                        menuExpanded = false
                        onToggleArchive(connection)
                    },
                )
                DropdownMenuItem(
                    text = { Text("删除对话", color = colors.danger) },
                    onClick = {
                        menuExpanded = false
                        onDelete(connection)
                    },
                )
            }
        }
    }
}

// ArchivedConversationsSheet 展示已归档对话，支持搜索、打开和取消归档。
@Composable
fun ArchivedConversationsSheet(
    library: ServerLibrary,
    onOpenConversation: (ConversationRoute) -> Unit,
    onDismiss: () -> Unit,
) {
    val colors = LocalAppColors.current
    val scope = rememberCoroutineScope()
    var search by remember { mutableStateOf("") }
    val archiveFilter = remember(search, library.filter.source) {
        ServerListFilter(search = search.trim(), source = library.filter.source, archived = true)
    }

    LaunchedEffect(archiveFilter) {
        if (archiveFilter.search.isNotEmpty()) delay(250)
        library.refresh(refreshProjects = false, listFilter = archiveFilter)
    }

    val rows = library.getConversationRows(archiveFilter)

    AppBottomSheet(onDismissRequest = onDismiss) {
        AppSheetHeader(
            title = "已归档对话",
            trailingText = "完成",
            onTrailing = onDismiss,
        )
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(40.dp)
                    .clip(CircleShape)
                    .background(colors.canvas)
                    .border(0.5.dp, colors.hairline, CircleShape)
                    .padding(horizontal = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                AppIcon(
                    resId = R.drawable.ic_search,
                    contentDescription = null,
                    modifier = Modifier.size(16.dp),
                    tint = colors.secondaryInk,
                )
                Box(modifier = Modifier.weight(1f), contentAlignment = Alignment.CenterStart) {
                    if (search.isEmpty()) {
                        Text("搜索已归档对话", color = colors.secondaryInk, fontSize = 14.sp)
                    }
                    BasicTextField(
                        value = search,
                        onValueChange = { search = it },
                        singleLine = true,
                        textStyle = TextStyle(color = colors.ink, fontSize = 14.sp),
                        cursorBrush = SolidColor(colors.ink),
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
            }

            if (rows.isEmpty()) {
                Text(
                    text = "没有匹配的已归档对话",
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
                    rows.forEachIndexed { index, row ->
                        if (index > 0) {
                            HorizontalDivider(
                                thickness = 0.5.dp,
                                color = colors.hairline,
                                modifier = Modifier.padding(horizontal = 16.dp),
                            )
                        }
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .heightIn(min = 48.dp)
                                .clickable {
                                    onDismiss()
                                    onOpenConversation(row.id)
                                }
                                .padding(horizontal = 16.dp, vertical = 10.dp)
                                .testTag("archived-conversation-${row.id.conversationId}"),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            Column(modifier = Modifier.weight(1f)) {
                                Text(
                                    text = row.title,
                                    color = colors.ink,
                                    fontSize = 15.sp,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                                row.entry.conversation.updatedAt?.let { stamp ->
                                    Text(
                                        text = relativeConversationTime(stamp),
                                        color = colors.secondaryInk,
                                        fontSize = 12.sp,
                                    )
                                }
                            }
                            library.getConnection(row.profileId)?.let { conn ->
                                TextButton(
                                    onClick = {
                                        scope.launch {
                                            runCatching {
                                                conn.call(
                                                    RuntimeMethods.conversationSetArchived,
                                                    SetConversationArchivedParams(
                                                        conversationID = row.id.conversationId,
                                                        archived = false,
                                                    ),
                                                )
                                                library.removeCachedConversation(row.id)
                                                library.refresh()
                                                library.refresh(refreshProjects = false, listFilter = archiveFilter)
                                            }
                                        }
                                    },
                                ) {
                                    Text("恢复", color = colors.ink, fontSize = 13.sp)
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

// ReadingFontSheet 分别选择正文和标题的阅读字体，实时更新对话排版。
@Composable
fun ReadingFontSheet(
    fonts: MarkdownFonts,
    onChange: (MarkdownFonts) -> Unit,
    onDismiss: () -> Unit,
) {
    val colors = LocalAppColors.current
    AppBottomSheet(onDismissRequest = onDismiss) {
        AppSheetHeader(
            title = "阅读设置",
            trailingText = "完成",
            onTrailing = onDismiss,
        )
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            FontChoiceSection(
                title = "正文字体",
                selected = fonts.body,
                tagPrefix = "body-font",
                onSelect = { onChange(fonts.copy(body = it)) },
            )
            FontChoiceSection(
                title = "标题字体",
                selected = fonts.heading,
                tagPrefix = "heading-font",
                onSelect = { onChange(fonts.copy(heading = it)) },
            )
        }
    }
}

@Composable
private fun FontChoiceSection(
    title: String,
    selected: MarkdownFont,
    tagPrefix: String,
    onSelect: (MarkdownFont) -> Unit,
) {
    val colors = LocalAppColors.current
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        Text(
            text = title,
            color = colors.secondaryInk,
            fontSize = 12.sp,
            fontWeight = FontWeight.Medium,
            modifier = Modifier.padding(start = 6.dp),
        )
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(16.dp))
                .background(colors.canvas)
                .border(0.5.dp, colors.hairline, RoundedCornerShape(16.dp)),
        ) {
            MarkdownFont.entries.forEachIndexed { index, option ->
                if (index > 0) {
                    HorizontalDivider(
                        thickness = 0.5.dp,
                        color = colors.hairline,
                        modifier = Modifier.padding(horizontal = 16.dp),
                    )
                }
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 48.dp)
                        .clickable { onSelect(option) }
                        .padding(horizontal = 16.dp, vertical = 12.dp)
                        .testTag("$tagPrefix-${option.storageKey}"),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Text(
                        text = option.title,
                        color = colors.ink,
                        fontSize = 15.sp,
                        fontFamily = option.toFontFamily(),
                    )
                    if (selected == option) {
                        AppIcon(
                            resId = R.drawable.ic_check,
                            contentDescription = "已选中",
                            modifier = Modifier.size(18.dp),
                            tint = colors.ink,
                        )
                    }
                }
            }
        }
    }
}

private sealed interface DrawerRenameTarget {
    val initialValue: String
    data class ConversationTarget(
        val connection: RuntimeConnection,
        val route: ConversationRoute,
        override val initialValue: String,
    ) : DrawerRenameTarget

    data class ProjectTarget(
        val connection: RuntimeConnection,
        val params: ProjectParams,
        override val initialValue: String,
    ) : DrawerRenameTarget
}

private sealed interface DrawerDeleteTarget {
    data class ConversationTarget(val connection: RuntimeConnection, val route: ConversationRoute) : DrawerDeleteTarget
    data class ProjectTarget(val connection: RuntimeConnection, val params: ProjectParams) : DrawerDeleteTarget
}

internal fun relativeConversationTime(timestampMillis: Long, nowMillis: Long = System.currentTimeMillis()): String {
    val elapsedSeconds = maxOf(0L, (nowMillis - timestampMillis) / 1000L)
    if (elapsedSeconds < 60L) return "现在"
    if (elapsedSeconds < 3600L) return "${elapsedSeconds / 60L} 分钟前"
    if (elapsedSeconds < 86_400L) return "${elapsedSeconds / 3600L} 小时前"
    if (elapsedSeconds < 604_800L) {
        return if (elapsedSeconds < 172_800L) "昨天" else "${elapsedSeconds / 86_400L} 天前"
    }
    val nowCal = Calendar.getInstance().apply { timeInMillis = nowMillis }
    val targetCal = Calendar.getInstance().apply { timeInMillis = timestampMillis }
    val pattern = if (nowCal.get(Calendar.YEAR) == targetCal.get(Calendar.YEAR)) "M月d日" else "yyyy年M月d日"
    return SimpleDateFormat(pattern, Locale.SIMPLIFIED_CHINESE).format(Date(timestampMillis))
}
