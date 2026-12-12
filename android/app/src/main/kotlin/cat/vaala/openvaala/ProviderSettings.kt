package cat.vaala.openvaala

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Checkbox
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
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
import androidx.compose.ui.platform.LocalClipboard
import androidx.compose.ui.platform.Clipboard
import androidx.compose.ui.platform.ClipEntry
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cat.vaala.openvaala.client.RuntimeConnectionException
import cat.vaala.openvaala.protocol.*
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

private data class ProviderSummary(val id: String, val protocol: String, val address: String?, val modelCount: Int)
private data class ProviderList(val rows: List<ProviderSummary>, val defaultModel: String, val defaults: ModelDefaults)

// 显示目标服务器的提供方名单、编辑页和默认模型选择。
@Composable
internal fun ProviderSettings(server: SettingsServer, serverName: String, receipt: SettingsWriteReceipt, onBack: () -> Unit) {
    // 1. 按连接代次读取名单，只留下展示需要的字段。
    val connection = server.connection
    val scope = rememberCoroutineScope()
    val colors = LocalAppColors.current
    var list by remember { mutableStateOf<ProviderList?>(null) }
    var form by remember { mutableStateOf<ProviderForm?>(null) }
    var loading by remember { mutableStateOf(true) }
    var working by remember { mutableStateOf(false) }
    var feedback by remember { mutableStateOf<String?>(null) }
    var listAttempt by remember { mutableIntStateOf(0) }
    var confirmation by remember { mutableStateOf<Pair<String, () -> Unit>?>(null) }
    var showsDefaults by remember { mutableStateOf(false) }
    var manualRefresh by remember { mutableStateOf(false) }
    var discard by remember { mutableStateOf(false) }

    suspend fun readList() {
        val reply = connection.call(RuntimeMethods.providerList, EmptyParams, server.epoch)
        list = ProviderList(reply.providers.orEmpty().map {
            ProviderSummary(it.id, it.protocol ?: "openai_responses", getProviderUrl(it.baseURL)?.host, it.models.orEmpty().size)
        }, reply.defaultModel, reply.defaults)
    }
    LaunchedEffect(listAttempt) {
        loading = true
        try {
            readList()
            if (manualRefresh) { receipt.acknowledge(); manualRefresh = false }
        }
        catch (error: CancellationException) { throw error }
        catch (error: Exception) { feedback = settingsError("读取提供方", error) }
        finally { loading = false }
    }

    // 2. 每次只运行一个写请求；成功后独立读回一次。
    fun write(operation: String, request: suspend () -> SetDefinitionsResult) {
        if (working || receipt.unconfirmed) return
        working = true
        feedback = null
        scope.launch {
            try {
                val reply = receipt.receive(request)
                form = null
                showsDefaults = false
                feedback = settingsWriteFeedback(operation, reply)
                try { readList() }
                catch (error: CancellationException) { throw error }
                catch (_: Exception) { feedback = "已保存，列表未刷新" }
            } catch (error: CancellationException) { throw error }
            catch (error: Exception) {
                feedback = settingsError(operation, error)
                if (receipt.unconfirmed) { form = null; showsDefaults = false }
            }
            finally { working = false }
        }
    }
    fun returnToList() {
        if (working) return
        if (form == null) onBack() else discard = true
    }
    BackHandler { returnToList() }
    val providerForm = form
    val loaded = list
    if (providerForm != null && loaded != null) {
        ProviderEditor(server, serverName, providerForm, loaded, working, feedback, ::returnToList) { provider, defaultRef ->
            write("保存提供方") { connection.call(RuntimeMethods.providerSet, SetProviderParams(provider, defaultRef), server.epoch) }
        }
    } else {
        Column(Modifier.fillMaxSize().safeDrawingPadding().imePadding()) {
            SettingsHeader("模型与提供方", ::returnToList) {
                TextButton(enabled = loaded != null && !working && !receipt.unconfirmed, onClick = {
                    feedback = null
                    form = loaded?.let { ProviderForm(null, it.defaults) }
                }) { Text("新建") }
            }
            Column(Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(20.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(serverName, color = colors.secondaryInk)
                Text("已连接", color = colors.secondaryInk, fontSize = 14.sp)
                feedback?.let { Text(it, color = colors.ink) }
                if (loading) Text("正在读取提供方", color = colors.secondaryInk)
                if (receipt.unconfirmed) {
                    Text(settingsUnconfirmed, color = colors.danger)
                    TextButton(enabled = !working && !loading, onClick = { feedback = null; manualRefresh = true; listAttempt++ }) { Text("刷新核对") }
                }
                if (!loading && (loaded == null || feedback == "已保存，列表未刷新")) {
                    TextButton(onClick = { feedback = null; listAttempt++ }) { Text("重试") }
                }
                if (loaded != null && !working && !receipt.unconfirmed) {
                    SettingsActionRow("默认模型", loaded.defaultModel.ifEmpty { "未设置" }) { showsDefaults = true }
                    if (loaded.rows.isEmpty()) Text("还没有配置提供方", color = colors.secondaryInk)
                    for (row in loaded.rows) {
                        Column(Modifier.padding(vertical = 4.dp)) {
                            SettingsActionRow(row.id, row.address) {
                                working = true
                                feedback = null
                                scope.launch {
                                    try {
                                        val reply = connection.call(RuntimeMethods.providerList, EmptyParams, server.epoch)
                                        val original = reply.providers.orEmpty().firstOrNull { it.id == row.id }
                                        if (original == null) {
                                            feedback = "该提供方已删除"
                                            listAttempt++
                                        } else form = ProviderForm(original, reply.defaults)
                                    } catch (error: CancellationException) { throw error }
                                    catch (error: Exception) { feedback = settingsError("读取提供方", error) }
                                    finally { working = false }
                                }
                            }
                            Text(providerProtocols[row.protocol] ?: "其它协议", color = colors.secondaryInk, fontSize = 14.sp)
                            Text("${row.modelCount} 个模型", color = colors.secondaryInk, fontSize = 14.sp)
                            val removesDefault = loaded.defaultModel.startsWith("${row.id}/")
                            if (removesDefault) Text("包含默认模型", color = colors.secondaryInk, fontSize = 14.sp)
                            TextButton(onClick = {
                                confirmation = (if (removesDefault) "删除 ${row.id} 将影响默认模型 ${loaded.defaultModel}。" else "将删除 ${row.id}。") to {
                                    write("删除提供方") { connection.call(RuntimeMethods.providerDelete, ProviderIDParams(row.id), server.epoch) }
                                }
                            }) { Text("删除 ${row.id}", color = colors.danger) }
                        }
                    }
                }
            }
        }
    }
    if (showsDefaults) ProviderDefaultSheet(server, loaded?.defaultModel.orEmpty(), working, { showsDefaults = false }) { ref ->
        write("设置默认模型") { connection.call(RuntimeMethods.configSetDefaultModel, SetDefaultModelParams(ref), server.epoch) }
    }
    confirmation?.let { (message, action) ->
        SettingsConfirmation("删除提供方？", message, "删除", { confirmation = null }) {
            confirmation = null
            action()
        }
    }
    if (discard) SettingsConfirmation("放弃编辑？", "未保存的修改将丢失。", "放弃", { discard = false }) {
        discard = false
        form = null
        feedback = null
    }
}

@Composable
private fun ProviderDefaultSheet(server: SettingsServer, selected: String, busy: Boolean, close: () -> Unit, setDefault: (String) -> Unit) {
    val colors = LocalAppColors.current
    var models by remember { mutableStateOf<List<ModelDefinition>?>(null) }
    var agentDefault by remember { mutableStateOf<ModelRef?>(null) }
    var error by remember { mutableStateOf<String?>(null) }
    var attempt by remember { mutableIntStateOf(0) }
    LaunchedEffect(attempt) {
        error = null
        try {
            models = server.connection.call(RuntimeMethods.modelList, ListModelsParams(), server.epoch).models.orEmpty().filterNotNull()
            agentDefault = server.connection.call(RuntimeMethods.modelList, ListModelsParams(agentName = "default"), server.epoch).agentDefaultModel
        } catch (failure: CancellationException) { throw failure }
        catch (failure: Exception) { error = settingsError("读取模型", failure) }
    }
    AppBottomSheet(onDismissRequest = { if (!busy) close() }, halfExpanded = true) {
        AppSheetHeader("默认模型", trailingText = "关闭", onTrailing = close, trailingEnabled = !busy)
        Column(Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(horizontal = 20.dp)) {
            agentDefault?.let { if (it.asProviderRef() != selected) Text("default Agent 覆盖：${it.asProviderRef()}", color = colors.secondaryInk) }
            error?.let { Text(it); TextButton(onClick = { attempt++ }) { Text("重试") } }
            if (models == null && error == null) Text("正在读取模型")
            if (models?.isEmpty() == true) Text("没有已配置模型")
            models.orEmpty().forEach { model ->
                val ref = model.ref.asProviderRef()
                ModelPickerRow(model.displayName, selected == ref, !busy) { if (selected != ref) setDefault(ref) }
            }
        }
    }
}

@Composable
private fun ProviderEditor(
    server: SettingsServer, serverName: String, form: ProviderForm, list: ProviderList, saving: Boolean, feedback: String?,
    onBack: () -> Unit, onSave: (ProviderConfig, String?) -> Unit,
) {
    // 1. 编辑页持有目录、拉取任务和凭据确认。
    val scope = rememberCoroutineScope()
    val colors = LocalAppColors.current
    var working by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    var presets by remember { mutableStateOf<List<CatalogProvider>?>(null) }
    var candidateSheet by remember { mutableStateOf<Map<String, ProviderModelConfig?>?>(null) }
    var advanced by remember { mutableStateOf(false) }
    var confirmHost by remember { mutableStateOf<Pair<String, () -> Unit>?>(null) }
    val busy = working || saving
    fun read(operation: String, request: suspend () -> Unit) {
        if (busy) return
        working = true
        error = null
        scope.launch {
            try { request() }
            catch (failure: CancellationException) { throw failure }
            catch (failure: Exception) { error = settingsError(operation, failure) }
            finally { working = false }
        }
    }
    fun submit(savingModels: Boolean) {
        if (busy) return
        val provider = try { form.buildProvider(list.rows.map { it.id }.toSet(), savingModels) }
        catch (failure: ProviderValidationException) { error = failure.message; return }
        error = null
        val previousAlias = list.defaultModel.takeIf { it.startsWith("${form.original?.id}/") }?.substringAfter('/')
        val defaultRef = if (savingModels && previousAlias != null) {
            val alias = form.models.firstOrNull { it.originalAlias == previousAlias }?.alias?.trim()
                ?: form.fallbackDefault?.takeIf { it in form.models }?.alias?.trim()
            if (alias == null) { error = "请选一个替代默认模型，或返回后先切换默认模型"; return }
            "${provider.id}/$alias".takeUnless { it == list.defaultModel }
        } else null
        val send: () -> Unit = {
            if (savingModels) onSave(provider, defaultRef)
            else read("从上游拉取模型") {
                candidateSheet = server.connection.call(RuntimeMethods.providerFetchModels, ProviderParams(provider), server.epoch).models.orEmpty()
            }
        }
        val newHosts = form.getCredentialHostChanges(provider)
        if (newHosts.isEmpty()) send() else confirmHost = newHosts.joinToString("、") to send
    }

    // 2. 显示整页表单，模型和高级字段按需展开。
    Column(Modifier.fillMaxSize().safeDrawingPadding().imePadding()) {
        SettingsHeader(if (form.original == null) "新建提供方" else "编辑提供方", { if (!busy) onBack() }) {
            TextButton(onClick = { submit(true) }, enabled = !busy) { Text("保存") }
        }
        (error ?: feedback)?.let { Text(it, Modifier.padding(horizontal = 20.dp), color = colors.danger) }
        Column(Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(20.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Text(serverName, color = colors.secondaryInk)
            Text("已连接", color = colors.secondaryInk, fontSize = 14.sp)
            if (form.original == null) TextButton(enabled = !busy, onClick = {
                read("读取提供方目录") { presets = server.connection.call(RuntimeMethods.catalogProvidersList, EmptyParams, server.epoch).providers.orEmpty() }
            }) { Text("从目录选择提供方") }
            SettingsField("提供方 ID", form.id, !busy, readOnly = form.original != null) { form.id = it }
            SettingsChoice("协议", providerProtocols.getValue(form.protocol), providerProtocols, !busy) { form.protocol = it }
            SettingsField("基础地址", form.baseURL, !busy) { form.baseURL = it }
            SettingsSecret("API 密钥", form.apiKeyReplacement, !form.original?.apiKey.isNullOrEmpty(), !busy) { form.apiKeyReplacement = it }
            SettingsActionRow(if (advanced) "收起高级设置" else "高级设置") { advanced = !advanced }
            if (advanced) {
                for ((protocol, label) in providerProtocols) {
                    SettingsField("$label 端点", form.endpoints[protocol].orEmpty(), !busy) { form.endpoints[protocol] = it }
                }
                SettingsField("工具套件", form.toolProfile, !busy) { form.toolProfile = it }
                for (header in form.headers) androidx.compose.runtime.key(header) {
                    SettingsField("请求头名称", header.name, !busy) { header.name = it }
                    SettingsSecret("请求头值", header.replacement, header.savedName != null, !busy && !header.clearValue) { header.replacement = it }
                    if (header.savedName != null) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Checkbox(header.clearValue, { header.clearValue = it }, enabled = !busy)
                            Text("清空该值")
                        }
                    }
                    TextButton(onClick = { form.headers.remove(header) }, enabled = !busy) { Text("移除请求头") }
                }
                TextButton(onClick = { form.headers.add(ProviderHeaderDraft()) }, enabled = !busy) { Text("添加请求头") }
            }
            SettingsSectionTitle("模型")
            TextButton(onClick = { form.models.add(ProviderModelDraft(null, "", null)) }, enabled = !busy) { Text("手动添加") }
            TextButton(onClick = {
                val catalogId = form.catalogId ?: form.id.trim()
                if (catalogId.isBlank()) error = "先选择目录提供方或输入提供方 ID"
                else read("读取模型目录") {
                    candidateSheet = server.connection.call(RuntimeMethods.catalogModelsList, ProviderIDParams(catalogId), server.epoch).models.orEmpty()
                }
            }, enabled = !busy) { Text("从目录选择模型") }
            TextButton(onClick = { submit(false) }, enabled = !busy) { Text("从上游拉取") }
            val previous = list.defaultModel.takeIf { it.startsWith("${form.original?.id}/") }?.substringAfter('/')
            for (model in form.models) androidx.compose.runtime.key(model) {
                ProviderModelFields(model, form, !busy)
                if (previous != null && form.models.none { it.originalAlias == previous }) {
                    TextButton(onClick = { form.fallbackDefault = model }, enabled = !busy) {
                        Text(if (form.fallbackDefault === model) "已选为默认模型" else "设为替代默认模型")
                    }
                }
            }
        }
    }
    presets?.let { options ->
        AppBottomSheet({ presets = null }, halfExpanded = true) {
            AppSheetHeader("目录提供方", leadingText = "取消", onLeading = { presets = null })
            Column(Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(horizontal = 20.dp)) {
                if (options.isEmpty()) Text("目录没有提供方")
                options.forEach { item ->
                    SettingsActionRow(item.name, item.id) {
                        form.catalogId = item.id
                        form.id = item.id
                        if (item.protocol in providerProtocols) form.protocol = item.protocol
                        form.baseURL = item.baseURL.takeIf { getProviderUrl(it) != null }.orEmpty()
                        presets = null
                    }
                }
            }
        }
    }
    candidateSheet?.let { candidates ->
        var filter by remember(candidates) { mutableStateOf("") }
        var selected by remember(candidates) { mutableStateOf(form.models.map {
            it.config.upstreamModel ?: it.originalAlias ?: it.alias
        }.filter { it in candidates }.toSet()) }
        AppBottomSheet({ candidateSheet = null }, halfExpanded = true) {
            AppSheetHeader("选择模型", leadingText = "取消", onLeading = { candidateSheet = null }, trailingText = "确认", onTrailing = {
                form.mergeModels(candidates, selected)
                candidateSheet = null
            })
            Column(Modifier.weight(1f).padding(horizontal = 20.dp).verticalScroll(rememberScrollState())) {
                SettingsField("筛选模型", filter, true) { filter = it }
                if (candidates.isEmpty()) Text("没有模型候选")
                candidates.keys.sorted().filter { it.contains(filter, ignoreCase = true) }.forEach { id ->
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Checkbox(id in selected, { enabled -> selected = if (enabled) selected + id else selected - id })
                        Text(id)
                    }
                }
            }
        }
    }
    confirmHost?.let { (hosts, send) ->
        SettingsConfirmation("沿用已有凭据？", "已有凭据将发往 $hosts。", "确认", { confirmHost = null }) {
            confirmHost = null
            send()
        }
    }
}

@Composable
private fun ProviderModelFields(model: ProviderModelDraft, form: ProviderForm, enabled: Boolean) {
    var expanded by remember { mutableStateOf(model.alias.isBlank()) }
    var advanced by remember { mutableStateOf(false) }
    SettingsActionRow(model.alias.ifBlank { "新模型" }) { expanded = !expanded }
    if (!expanded) return
    val config = model.config
    SettingsField("模型别名", model.alias, enabled) { model.alias = it }
    SettingsField("上游模型 ID", config.upstreamModel.orEmpty(), enabled) { model.config = config.copy(upstreamModel = it.ifEmpty { null }) }
    SettingsField("显示名称", config.displayName.orEmpty(), enabled) { model.config = config.copy(displayName = it.ifEmpty { null }) }
    SettingsField("描述", config.description.orEmpty(), enabled) { model.config = config.copy(description = it.ifEmpty { null }) }
    SettingsActionRow(if (advanced) "收起模型高级字段" else "模型高级字段") { advanced = !advanced }
    if (advanced) {
        val choices = mapOf("" to "继承 ${providerProtocols[form.protocol].orEmpty()}") + providerProtocols
        SettingsChoice("模型协议", choices[config.protocol.orEmpty()] ?: "其它协议", choices, enabled) {
            model.config = config.copy(protocol = it.ifEmpty { null })
        }
        SettingsField("模型工具套件", config.harnessToolProfile.orEmpty(), enabled) { model.config = config.copy(harnessToolProfile = it.ifEmpty { null }) }
        SettingsField("上下文容量（继承 ${form.defaults.contextWindow}）", model.contextWindow, enabled) { model.contextWindow = it }
        SettingsField("输出上限（继承 ${form.defaults.maxOutputTokens}）", model.maxOutputTokens, enabled) { model.maxOutputTokens = it }
        val thinking = mapOf("" to "继承（${if (form.defaults.thinking) "开启" else "关闭"}）", "true" to "开启", "false" to "关闭")
        SettingsChoice("思考", thinking.getValue(config.thinking?.toString().orEmpty()), thinking, enabled) {
            model.config = config.copy(thinking = it.toBooleanStrictOrNull())
        }
        ProviderListField("推理强度", model.reasoningEfforts, form.defaults.reasoningEfforts, enabled) { model.reasoningEfforts = it }
        SettingsField("默认推理强度（继承 ${form.defaults.defaultReasoningEffort}）", config.defaultReasoningEffort.orEmpty(), enabled) {
            model.config = config.copy(defaultReasoningEffort = it.ifEmpty { null })
        }
        ProviderListField("合并消息角色", model.mergeRoles, form.defaults.mergeMessageRoles, enabled) { model.mergeRoles = it }
        if ((config.protocol ?: form.protocol) == "openai_responses") {
            SettingsField("推理上下文", config.reasoningContext.orEmpty(), enabled) { model.config = config.copy(reasoningContext = it.ifEmpty { null }) }
        }
        ProviderListField("输入能力", model.inputCapabilities, form.defaults.capabilities.input, enabled) { model.inputCapabilities = it }
    }
    TextButton(onClick = { form.models.remove(model) }, enabled = enabled) { Text("移除模型") }
}

@Composable
private fun ProviderListField(label: String, value: String?, defaults: List<String>?, enabled: Boolean, change: (String?) -> Unit) {
    Row(verticalAlignment = Alignment.CenterVertically) {
        Checkbox(value == null, { inherit -> change(if (inherit) null else "") }, enabled = enabled)
        Text("$label 继承：${defaults.orEmpty().joinToString("、").ifEmpty { "无" }}")
    }
    if (value != null) SettingsField(label, value, enabled, change = change)
}

// 显示设置输入框；已有标识不可修改，仍显示正常文字颜色。
@Composable
internal fun SettingsField(
    label: String, value: String, enabled: Boolean, multiline: Boolean = false, readOnly: Boolean = false,
    change: (String) -> Unit,
) {
    // 1. 为只读字段保留正文和标签颜色。
    val colors = LocalAppColors.current
    OutlinedTextField(
        value, change, Modifier.fillMaxWidth(), enabled = enabled && !readOnly, singleLine = !multiline,
        label = { Text(label) },
        colors = if (readOnly) OutlinedTextFieldDefaults.colors(
            disabledTextColor = colors.ink,
            disabledLabelColor = colors.secondaryInk,
            disabledBorderColor = colors.hairline,
        ) else OutlinedTextFieldDefaults.colors(),
    )
}

@Composable
internal fun SettingsSecret(label: String, value: String, configured: Boolean, enabled: Boolean, multiline: Boolean = false, change: (String) -> Unit) {
    // 1. 密码字段不回显旧值，也不向系统剪贴板写入替换值。
    val clipboard = LocalClipboard.current
    val privateClipboard = remember(clipboard) { object : Clipboard by clipboard {
        override suspend fun setClipEntry(clipEntry: ClipEntry?) {}
    } }
    CompositionLocalProvider(LocalClipboard provides privateClipboard) {
        OutlinedTextField(value, change, Modifier.fillMaxWidth(), enabled = enabled, singleLine = !multiline,
            label = { Text(label) }, supportingText = if (configured) ({ Text("已配置，留空保留") }) else null,
            visualTransformation = if (multiline) androidx.compose.ui.text.input.VisualTransformation { text ->
                 androidx.compose.ui.text.input.TransformedText(androidx.compose.ui.text.AnnotatedString(
                     text.text.map { if (it == '\n') it else '\u2022' }.joinToString("")),
                     androidx.compose.ui.text.input.OffsetMapping.Identity)
             } else PasswordVisualTransformation(),
            keyboardOptions = KeyboardOptions(autoCorrectEnabled = false, keyboardType = KeyboardType.Password))
    }
}

@Composable
internal fun SettingsChoice(label: String, selected: String, choices: Map<String, String>, enabled: Boolean, change: (String) -> Unit) {
    var expanded by remember { mutableStateOf(false) }
    androidx.compose.foundation.layout.Box {
        TextButton(onClick = { expanded = true }, enabled = enabled) { Text("$label：$selected") }
        DropdownMenu(expanded, { expanded = false }) {
            choices.forEach { (id, title) -> DropdownMenuItem({ Text(title) }, { change(id); expanded = false }) }
        }
    }
}

@Composable
internal fun SettingsConfirmation(title: String, text: String, action: String, close: () -> Unit, confirm: () -> Unit) {
    AlertDialog(onDismissRequest = close, title = { Text(title) }, text = { Text(text) },
        dismissButton = { TextButton(onClick = close) { Text("取消") } },
        confirmButton = { TextButton(onClick = confirm) { Text(action) } })
}

// 将 RPC 失败转换为不含服务端原文的界面提示。
internal fun settingsError(operation: String, error: Exception): String = when (error) {
    is RuntimeConnectionException.Unconfirmed, is RuntimeConnectionException.InvalidResponse -> "结果未确认，重新连接后核对"
    is RuntimeConnectionException.NotConnected -> "服务器未连接，请重新连接后核对"
    is RuntimeConnectionException.Rpc -> if (error.code == 401 || error.dataCode == "unauthorized") "$operation：认证失败"
        else "$operation 失败（${error.code}）"
    else -> "$operation 失败，请重试"
}
private fun ModelRef.asProviderRef() = "$providerID/$modelID"
