package cat.vaala.openvaala

import android.os.SystemClock
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import cat.vaala.openvaala.client.RuntimeConnectionException
import cat.vaala.openvaala.protocol.*
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull

private val builtinExecutorIds = setOf("local", "openvaala", "memory")

private data class ExecutorLists(val runtime: List<ExecutorDetails>, val configs: Map<String, ExecutorConfig>) {
    val ids get() = runtime.map { it.id }.toSet() + configs.keys + builtinExecutorIds
}

// 对照运行时和文件配置，管理可编辑的 SSH 执行环境。
@Composable
internal fun ExecutorSettings(server: SettingsServer, serverName: String, receipt: SettingsWriteReceipt, onBack: () -> Unit) {
    // 1. 同一连接代次读取两份名单，再按 ID 对照。
    val connection = server.connection
    val epoch = server.epoch
    val scope = rememberCoroutineScope()
    val colors = LocalAppColors.current
    var lists by remember { mutableStateOf<ExecutorLists?>(null) }
    var draft by remember { mutableStateOf<ExecutorDraft?>(null) }
    var working by remember { mutableStateOf(false) }
    var feedback by remember { mutableStateOf<String?>(null) }
    var attempt by remember { mutableIntStateOf(0) }
    var delete by remember { mutableStateOf<String?>(null) }
    var discard by remember { mutableStateOf(false) }
    suspend fun readExecutors() {
        val runtime = connection.call(RuntimeMethods.executorList, ListExecutorsParams(), epoch).executors.orEmpty()
        val configs = connection.call(RuntimeMethods.executorConfigList, EmptyParams, epoch).executors.orEmpty()
        lists = ExecutorLists(runtime, configs.associateBy { it.id })
    }
    LaunchedEffect(attempt) {
        working = true
        feedback = null
        try {
            readExecutors()
            if (attempt > 0) receipt.acknowledge()
        }
        catch (error: CancellationException) { throw error }
        catch (error: Exception) { feedback = settingsError("读取执行环境", error) }
        finally { working = false }
    }
    // 2. 保存或删除后回读，不重发写入。
    fun write(operation: String, request: suspend () -> SetDefinitionsResult) {
        if (working || receipt.unconfirmed) return
        working = true
        feedback = null
        scope.launch {
            try {
                feedback = settingsWriteFeedback(operation, receipt.receive(request))
                draft = null
                try { readExecutors() }
                catch (error: CancellationException) { throw error }
                catch (_: Exception) { feedback = "已保存，列表未刷新" }
            } catch (error: CancellationException) { throw error }
            catch (error: Exception) {
                feedback = settingsError(operation, error)
                if (receipt.unconfirmed) draft = null
            }
            finally { working = false }
        }
    }
    fun back() {
        if (working) return
        when {
            draft == null -> onBack()
            draft?.dirty == true -> discard = true
            else -> draft = null
        }
    }
    BackHandler { back() }
    val editing = draft
    val loaded = lists
    if (editing != null && loaded != null) {
        ExecutorEditor(server, serverName, editing, loaded.ids, working, feedback, ::back) { config ->
            write("保存执行环境") { connection.call(RuntimeMethods.executorSet, SetExecutorParams(config), epoch) }
        }
    } else SettingsScaffold("执行环境", serverName, ::back, action = {
        TextButton(enabled = !working && loaded != null && !receipt.unconfirmed, onClick = { feedback = null; draft = ExecutorDraft(null) }) { Text("新建 SSH") }
    }) {
        if (receipt.unconfirmed) {
            Text(settingsUnconfirmed, color = LocalAppColors.current.danger)
            TextButton(onClick = { attempt++ }, enabled = !working) { Text("刷新核对") }
        }
        feedback?.takeUnless { it == settingsUnconfirmed }?.let { Text(it) }
        if (working && loaded == null) Text("正在读取执行环境")
        if (!working && !receipt.unconfirmed && feedback != null) TextButton(onClick = { attempt++ }) { Text("刷新") }
        if (loaded != null && !working && !receipt.unconfirmed) {
            val rows = loaded.runtime + loaded.configs.values.filter { c -> loaded.runtime.none { it.id == c.id } }
                .map { ExecutorDetails(it.id, it.kind, it.description, it.workspaceDirectory, pathStyle = PathStyle.Posix) }
            if (rows.isEmpty()) Text("还没有执行环境")
            for (row in rows) {
                val configured = loaded.configs[row.id]?.takeIf { it.kind == ExecutorKind.Ssh && row.id !in builtinExecutorIds }
                if (configured == null) {
                    SettingsSectionTitle(row.id)
                    Text(if (row.id in builtinExecutorIds) "${row.kind.rawValue}（内置只读）" else "${row.kind.rawValue}（只读）", color = colors.secondaryInk)
                } else SettingsActionRow(row.id, "SSH") { feedback = null; draft = ExecutorDraft(configured) }
                row.description?.let { Text(it, color = colors.secondaryInk) }
                row.workspaceDirectory?.let { Text(it, color = colors.secondaryInk) }
                if (configured != null) TextButton(onClick = { delete = row.id }) { Text("删除 ${row.id}", color = colors.danger) }
            }
        }
    }
    delete?.let { id ->
        SettingsConfirmation("删除执行环境？", "将删除 $id。", "删除", { delete = null }) {
            delete = null
            write("删除执行环境") { connection.call(RuntimeMethods.executorDelete, DeleteExecutorParams(id), epoch) }
        }
    }
    if (discard) SettingsConfirmation("放弃编辑？", "未保存的修改将丢失。", "放弃", { discard = false }) {
        discard = false
        draft = null
    }
}

private class ExecutorDraft(val original: ExecutorConfig?) {
    var id by mutableStateOf(original?.id.orEmpty())
    var description by mutableStateOf(original?.description.orEmpty())
    var address by mutableStateOf(original?.ssh?.address.orEmpty())
    var identityFile by mutableStateOf(original?.ssh?.identityFile.orEmpty())
    var directory by mutableStateOf(original?.workspaceDirectory.orEmpty())
    val dirty get() = id != original?.id.orEmpty() || description != original?.description.orEmpty() ||
        address != original?.ssh?.address.orEmpty() || identityFile != original?.ssh?.identityFile.orEmpty() ||
        directory != original?.workspaceDirectory.orEmpty()

    fun sshParams(): TestSSHExecutorParams {
        val target = address.trim()
        require(target.isNotEmpty()) { "请输入 SSH 地址" }
        require(target.none(Char::isWhitespace) && !target.contains("://") && target.count { it == '@' } <= 1 &&
            target.substringBefore('@', "").none { it == ':' || it == '/' }) { "请输入不含密码的 SSH 地址" }
        require(directory.trim().startsWith('/')) { "请输入远端绝对工作目录" }
        return TestSSHExecutorParams(SSHExecutorConfig(target, identityFile.trim().ifEmpty { null }), directory.trim())
    }

    fun build(ids: Set<String>): ExecutorConfig {
        val name = id.trim()
        require(name.isSettingsIdentifier()) { "请输入合法的执行环境 ID" }
        require(original != null || name !in ids) { "该执行环境 ID 已占用" }
        require(description.isNotBlank()) { "请输入描述" }
        val params = sshParams()
        return ExecutorConfig(name, ExecutorKind.Ssh, description.trim(), params.workspaceDirectory, params.ssh)
    }
}

// 编辑 SSH 配置并单独测试未保存的连接参数。
@Composable
private fun ExecutorEditor(
    server: SettingsServer, serverName: String, draft: ExecutorDraft, ids: Set<String>, saving: Boolean,
    feedback: String?, onBack: () -> Unit, onSave: (ExecutorConfig) -> Unit,
) {
    // 1. 区分保存、读取主机和一次测试的结果。
    val scope = rememberCoroutineScope()
    val colors = LocalAppColors.current
    var hosts by remember { mutableStateOf<List<SSHConfigHost>?>(null) }
    var readingHosts by remember { mutableStateOf(false) }
    var testing by remember { mutableStateOf(false) }
    var testResult by remember { mutableStateOf<Pair<String, Long>?>(null) }
    var testError by remember { mutableStateOf<String?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    val enabled = !saving && !testing && !readingHosts
    fun clearTest() { testResult = null; testError = null }
    fun test() {
        clearTest()
        error = null
        val params = try { draft.sshParams() }
        catch (failure: IllegalArgumentException) { testError = failure.message; return }
        testing = true
        scope.launch {
            try {
                val start = SystemClock.elapsedRealtime()
                val result = withTimeoutOrNull(13_000) { server.connection.call(RuntimeMethods.executorTest, params, server.epoch) }
                if (result == null) testError = "SSH 连接超时"
                else testResult = result.resolvedDirectory to (SystemClock.elapsedRealtime() - start)
            } catch (failure: CancellationException) { throw failure }
            catch (failure: Exception) { testError = sshTestError(failure) }
            finally { testing = false }
        }
    }
    // 2. 渲染表单；连接字段发生修改时清除测试结果。
    SettingsScaffold(if (draft.original == null) "新建 SSH" else "编辑 SSH", serverName, onBack, action = {
        TextButton(enabled = enabled, onClick = {
            val config = try { draft.build(ids) }
            catch (failure: IllegalArgumentException) { error = failure.message; return@TextButton }
            error = null
            onSave(config)
        }) { Text("保存") }
    }) {
        (error ?: feedback)?.let { Text(it, color = colors.danger) }
        SettingsField("执行环境 ID", draft.id, enabled, readOnly = draft.original != null) { draft.id = it }
        SettingsField("描述", draft.description, enabled) { draft.description = it }
        TextButton(enabled = enabled, onClick = {
            readingHosts = true
            error = null
            scope.launch {
                try { hosts = server.connection.call(RuntimeMethods.executorSshConfigHosts, EmptyParams, server.epoch).hosts.orEmpty() }
                catch (failure: CancellationException) { throw failure }
                catch (failure: Exception) { error = settingsError("读取 SSH 主机", failure) }
                finally { readingHosts = false }
            }
        }) { Text("从 SSH 配置选择主机") }
        SettingsField("SSH 地址", draft.address, enabled) { draft.address = it; clearTest() }
        SettingsField("私钥路径（可选）", draft.identityFile, enabled) { draft.identityFile = it; clearTest() }
        Text("这是 serve 机器上的路径，不读取手机上的文件。", color = colors.secondaryInk)
        SettingsField("远端工作目录", draft.directory, enabled) { draft.directory = it; clearTest() }
        TextButton(onClick = ::test, enabled = enabled) { Text(if (testing) "正在测试连接" else "测试连接") }
        testResult?.let { (directory, time) ->
            Text("连接成功", color = colors.ink)
            Text(directory, color = colors.secondaryInk)
            Text("测试用时 $time ms", color = colors.secondaryInk)
        }
        testError?.let { Text(it, color = colors.danger) }
    }
    // 3. 从 serve 的 SSH 配置导入可选主机。
    hosts?.let { entries ->
        AppBottomSheet({ hosts = null }, halfExpanded = true) {
            AppSheetHeader("SSH 主机", leadingText = "取消", onLeading = { hosts = null })
            Column(Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(horizontal = 20.dp)) {
                if (entries.isEmpty()) Text("没有可导入的 SSH 主机，可以手填地址。")
                entries.forEach { host ->
                    SettingsActionRow(host.alias) {
                        if (draft.id.isBlank() && host.alias.isSettingsIdentifier() && host.alias !in ids) draft.id = host.alias
                        draft.address = host.address
                        draft.identityFile = host.identityFile.orEmpty()
                        clearTest()
                        hosts = null
                    }
                }
            }
        }
    }
}

// 仅显示已识别的 SSH 失败原因或安全 RPC 错误码。
private fun sshTestError(error: Exception): String {
    // 1. 解析服务端错误类别，不显示原文。
    if (error is RuntimeConnectionException.Rpc) {
        val message = error.rpcMessage.lowercase()
        return when {
            "unable to authenticate" in message || "permission denied (publickey" in message ||
                "authentication failed" in message || error.code == 401 -> "SSH 认证失败"
            "connection refused" in message -> "SSH 连接被拒绝"
            "deadline exceeded" in message || "timed out" in message || "i/o timeout" in message -> "SSH 连接超时"
            "identity_file" in message && "existing file" in message -> "serve 上找不到指定的私钥文件"
            "not a directory" in message || "no such file or directory" in message -> "远端工作目录不存在"
            else -> "测试连接失败（${error.code}）"
        }
    }
    return if (error is RuntimeConnectionException.NotConnected || error is RuntimeConnectionException.Unconfirmed)
        "服务器已断开，请重新连接后测试" else "测试连接失败，请重试"
}
