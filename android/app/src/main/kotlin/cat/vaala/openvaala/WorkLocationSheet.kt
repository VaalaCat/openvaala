package cat.vaala.openvaala

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.CircularProgressIndicator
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
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cat.vaala.openvaala.client.RuntimeConnection
import cat.vaala.openvaala.protocol.ConversationListEntry
import cat.vaala.openvaala.protocol.ExecutorDetails
import cat.vaala.openvaala.protocol.ExecutorKind
import cat.vaala.openvaala.protocol.ExecutorSettings
import cat.vaala.openvaala.protocol.ListDirectoriesParams
import cat.vaala.openvaala.protocol.Project
import cat.vaala.openvaala.protocol.RuntimeMethods
import cat.vaala.openvaala.protocol.WorkspaceDirectories
import java.util.UUID

// WorkLocation 为每个执行环境独立保存手输目录和服务端确认目录。
data class WorkLocation(
    val executors: List<ExecutorDetails>,
    val preset: ExecutorSettings?,
    val recent: List<ConversationListEntry>,
    val executorId: String,
    val drafts: Map<String, String> = emptyMap(),
    val resolved: Map<String, String> = emptyMap(),
) {
    val baseDirectory: String? get() = preset?.workspaceDirectories?.get(executorId)
    val rootDirectory: String? get() = executors.firstOrNull { it.id == executorId }?.workspaceDirectory
    val directory: String get() = drafts[executorId] ?: baseDirectory ?: ""
    val directoryInput: String get() = directory.trim()

    val confirmedDirectory: String?
        get() {
            val known = resolved[executorId] ?: baseDirectory
            return if (directoryInput.isEmpty() || known != directoryInput) null else known
        }

    val recentDirectories: List<String>
        get() {
            val paths = mutableListOf<String>()
            for (entry in recent) {
                val settings = entry.conversation.executorSettings
                val exec = settings.defaultExecutorID?.ifEmpty { null } ?: "local"
                val path = settings.workspaceDirectories?.get(executorId)
                if (exec == executorId && !path.isNullOrEmpty() && !paths.contains(path)) {
                    paths.add(path)
                    if (paths.size == 5) break
                }
            }
            return paths
        }

    fun withExecutor(newExecutorId: String): WorkLocation = copy(executorId = newExecutorId)

    fun chooseDirectory(path: String): WorkLocation = copy(
        drafts = drafts + (executorId to path),
        resolved = resolved + (executorId to path),
    )

    companion object {
        fun create(
            executors: List<ExecutorDetails>,
            current: ExecutorSettings?,
            recent: List<ConversationListEntry>,
        ): WorkLocation {
            val usable = executors.filter { it.kind != ExecutorKind.Memory }
            val available = usable.map { it.id }.toSet()
            val candidates = listOfNotNull(current, recent.firstOrNull()?.conversation?.executorSettings)
            val chosenPreset = candidates.firstOrNull { settings ->
                available.contains(settings.defaultExecutorID?.ifEmpty { null } ?: "local")
            }
            val initialExecutor = chosenPreset?.let { it.defaultExecutorID?.ifEmpty { null } ?: "local" }
                ?: usable.firstOrNull()?.id.orEmpty()
            return WorkLocation(
                executors = usable,
                preset = chosenPreset,
                recent = recent,
                executorId = initialExecutor,
            )
        }
    }
}

private data class DirectoryBrowseRequest(
    val id: String = UUID.randomUUID().toString(),
    val path: String,
    val chooseOnSuccess: Boolean = false,
)

// WorkLocationSheet 浏览远端或本地执行环境的目录；手输路径与「选用」校验同一份输入，失败保留输入。
@Composable
fun WorkLocationSheet(
    connection: RuntimeConnection,
    executorId: String,
    baseDirectory: String?,
    initialPath: String,
    recentProjects: List<Project>,
    recentDirectories: List<String>,
    onChoose: (String) -> Unit,
    onDismiss: () -> Unit,
) {
    val colors = LocalAppColors.current
    var typedPath by remember(initialPath) { mutableStateOf(initialPath) }
    var request by remember(initialPath) { mutableStateOf(DirectoryBrowseRequest(path = initialPath)) }
    var isLoading by remember { mutableStateOf(true) }
    var page by remember { mutableStateOf<WorkspaceDirectories?>(null) }
    var errorMessage by remember { mutableStateOf<String?>(null) }

    val trimmedInput = typedPath.trim()

    fun browse(path: String, chooseOnSuccess: Boolean = false) {
        typedPath = path
        page = null
        errorMessage = null
        isLoading = true
        request = DirectoryBrowseRequest(path = path, chooseOnSuccess = chooseOnSuccess)
    }

    LaunchedEffect(request) {
        val current = request
        try {
            val loaded = connection.call(
                RuntimeMethods.executorListDirectories,
                ListDirectoriesParams(
                    executorID = executorId,
                    directory = current.path,
                    baseDirectory = baseDirectory,
                ),
            )
            if (request.id != current.id) return@LaunchedEffect
            page = loaded
            isLoading = false
            if (typedPath.trim() == current.path) {
                typedPath = loaded.directory
                if (current.chooseOnSuccess) {
                    onChoose(loaded.directory)
                    onDismiss()
                }
            }
        } catch (error: Throwable) {
            if (request.id != current.id) return@LaunchedEffect
            isLoading = false
            if (typedPath.trim() == current.path) {
                errorMessage = error.message ?: "无法读取目录"
            }
        }
    }

    val dedupRecentDirs = remember(recentProjects, recentDirectories) {
        val projectPaths = recentProjects.map { it.directory }.toSet()
        recentDirectories.filterNot { projectPaths.contains(it) }.take(5)
    }

    AppBottomSheet(onDismissRequest = onDismiss) {
        AppSheetHeader(
            title = "选择工作目录",
            leadingText = "取消",
            onLeading = onDismiss,
            trailingText = "选用",
            trailingEnabled = !isLoading,
            onTrailing = {
                val currentPage = page
                if (currentPage != null && currentPage.directory == trimmedInput) {
                    onChoose(currentPage.directory)
                    onDismiss()
                } else {
                    browse(trimmedInput, chooseOnSuccess = true)
                }
            },
        )

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            OutlinedTextField(
                value = typedPath,
                onValueChange = { typedPath = it },
                label = { Text("工作目录路径") },
                placeholder = { Text("默认工作目录", color = colors.disabledInk) },
                singleLine = true,
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Go),
                keyboardActions = KeyboardActions(onGo = { browse(trimmedInput) }),
                colors = OutlinedTextFieldDefaults.colors(
                    focusedTextColor = colors.ink,
                    unfocusedTextColor = colors.ink,
                    cursorColor = colors.ink,
                    focusedBorderColor = colors.ink,
                    unfocusedBorderColor = colors.hairline,
                    focusedLabelColor = colors.secondaryInk,
                    unfocusedLabelColor = colors.secondaryInk,
                    focusedContainerColor = colors.canvas,
                    unfocusedContainerColor = colors.canvas,
                ),
                shape = RoundedCornerShape(12.dp),
                modifier = Modifier.fillMaxWidth().testTag("work-location-path-input"),
            )

            if (isLoading) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                    modifier = Modifier.padding(vertical = 8.dp),
                ) {
                    CircularProgressIndicator(modifier = Modifier.size(16.dp), strokeWidth = 1.5.dp, color = colors.ink)
                    Text("正在读取目录", color = colors.secondaryInk, fontSize = 14.sp)
                }
            } else if (errorMessage != null) {
                Column(
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                    modifier = Modifier.testTag("work-location-error"),
                ) {
                    Text(errorMessage.orEmpty(), color = colors.danger, fontSize = 13.sp)
                    if (trimmedInput.isNotEmpty()) {
                        TextButton(onClick = { browse("") }) {
                            Text("浏览默认目录", color = colors.ink)
                        }
                    }
                }
            } else if (page != null) {
                val loaded = page!!
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text("下级目录", color = colors.secondaryInk, fontSize = 12.sp, fontWeight = FontWeight.Medium)
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(16.dp))
                            .background(colors.canvas)
                            .border(0.5.dp, colors.hairline, RoundedCornerShape(16.dp)),
                    ) {
                        var hasRows = false
                        parentDirectoryOf(loaded.directory)?.let { parent ->
                            hasRows = true
                            DirectoryRow(
                                iconRes = R.drawable.ic_arrow_upward_left,
                                title = "上一级",
                                onClick = { browse(parent) },
                            )
                        }
                        val children = loaded.directories.orEmpty()
                        children.forEach { childName ->
                            if (hasRows) {
                                HorizontalDivider(thickness = 0.5.dp, color = colors.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                            }
                            hasRows = true
                            val sep = if (loaded.directory.contains('\\')) "\\" else "/"
                            val nextPath = loaded.directory.trimEnd('/', '\\') + sep + childName
                            DirectoryRow(
                                iconRes = R.drawable.ic_folder,
                                title = childName,
                                onClick = { browse(nextPath) },
                            )
                        }
                        if (!hasRows) {
                            Text(
                                text = "当前目录下没有子目录",
                                color = colors.secondaryInk,
                                fontSize = 13.sp,
                                modifier = Modifier.padding(14.dp),
                            )
                        }
                    }
                }

                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(12.dp))
                        .background(colors.quietFill)
                        .padding(12.dp),
                    verticalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    Text("当前浏览目录", color = colors.secondaryInk, fontSize = 11.5.sp)
                    Text(
                        text = loaded.directory,
                        color = colors.ink,
                        fontSize = 13.sp,
                        fontFamily = JetBrainsMonoFamily,
                        modifier = Modifier.testTag("work-location-current"),
                    )
                }
            }

            if (recentProjects.isNotEmpty() || dedupRecentDirs.isNotEmpty()) {
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text("常用目录", color = colors.secondaryInk, fontSize = 12.sp, fontWeight = FontWeight.Medium)
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(16.dp))
                            .background(colors.canvas)
                            .border(0.5.dp, colors.hairline, RoundedCornerShape(16.dp)),
                    ) {
                        var shown = 0
                        recentProjects.take(5).forEach { project ->
                            if (shown > 0) {
                                HorizontalDivider(thickness = 0.5.dp, color = colors.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                            }
                            shown += 1
                            DirectoryRow(
                                iconRes = R.drawable.ic_folder,
                                title = project.name.ifEmpty { directoryName(project.directory) },
                                subtitle = project.directory,
                                onClick = { browse(project.directory) },
                            )
                        }
                        dedupRecentDirs.take((5 - shown).coerceAtLeast(0)).forEach { dir ->
                            if (shown > 0) {
                                HorizontalDivider(thickness = 0.5.dp, color = colors.hairline, modifier = Modifier.padding(horizontal = 14.dp))
                            }
                            shown += 1
                            DirectoryRow(
                                iconRes = R.drawable.ic_folder,
                                title = directoryName(dir),
                                subtitle = dir,
                                onClick = { browse(dir) },
                            )
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun DirectoryRow(
    iconRes: Int,
    title: String,
    subtitle: String? = null,
    onClick: () -> Unit,
) {
    val colors = LocalAppColors.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = 48.dp)
            .clickable(onClick = onClick)
            .padding(horizontal = 14.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        AppIcon(resId = iconRes, contentDescription = null, modifier = Modifier.size(18.dp), tint = colors.secondaryInk)
        Column(modifier = Modifier.weight(1f)) {
            Text(text = title, color = colors.ink, fontSize = 14.5.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
            if (!subtitle.isNullOrEmpty()) {
                Text(text = subtitle, color = colors.secondaryInk, fontSize = 11.5.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
    }
}

internal fun parentDirectoryOf(path: String): String? {
    val trimmed = path.trimEnd('/', '\\')
    if (trimmed.isEmpty()) return null
    val idx = maxOf(trimmed.lastIndexOf('/'), trimmed.lastIndexOf('\\'))
    if (idx < 0) return null
    val prefix = trimmed.substring(0, idx)
    return if (prefix.isEmpty() || prefix.endsWith(":")) trimmed.substring(0, idx + 1) else prefix
}
