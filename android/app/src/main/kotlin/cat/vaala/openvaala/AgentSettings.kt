package cat.vaala.openvaala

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
import cat.vaala.openvaala.protocol.*
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

// 按目标连接管理 Agent 名单、详情和写入。
@Composable
internal fun AgentSettings(server: SettingsServer, serverName: String, receipt: SettingsWriteReceipt, onBack: () -> Unit) {
    // 1. 仅在进入页面时读取摘要，编辑前再读定义。
    val scope = rememberCoroutineScope()
    val connection = server.connection
    val epoch = server.epoch
    var agents by remember { mutableStateOf<List<AgentInfo>?>(null) }
    var draft by remember { mutableStateOf<AgentDraft?>(null) }
    var busy by remember { mutableStateOf(false) }
    var feedback by remember { mutableStateOf<String?>(null) }
    var attempt by remember { mutableIntStateOf(0) }
    var delete by remember { mutableStateOf<String?>(null) }
    var discard by remember { mutableStateOf(false) }
    suspend fun readAgents() {
        agents = connection.call(RuntimeMethods.agentList, EmptyParams, epoch).agents.orEmpty()
    }
    LaunchedEffect(attempt) {
        busy = true
        feedback = null
        try {
            readAgents()
            if (attempt > 0) receipt.acknowledge()
        }
        catch (error: CancellationException) { throw error }
        catch (error: Exception) { feedback = settingsError("读取 Agent", error) }
        finally { busy = false }
    }

    // 2. 完成一次写入后回读名单，不自动重发。
    fun write(operation: String, request: suspend () -> SetDefinitionsResult) {
        if (busy || receipt.unconfirmed) return
        busy = true
        feedback = null
        scope.launch {
            try {
                feedback = settingsWriteFeedback(operation, receipt.receive(request))
                draft = null
                try { readAgents() }
                catch (error: CancellationException) { throw error }
                catch (_: Exception) { feedback = "已保存，列表未刷新" }
            } catch (error: CancellationException) { throw error }
            catch (error: Exception) {
                feedback = settingsError(operation, error)
                if (receipt.unconfirmed) draft = null
            }
            finally { busy = false }
        }
    }
    fun back() {
        if (busy) return
        when {
            draft == null -> onBack()
            draft?.dirty == true -> discard = true
            else -> draft = null
        }
    }
    BackHandler { back() }
    val editing = draft
    if (editing != null) {
        AgentEditor(server, serverName, editing, agents.orEmpty().map { it.name }.toSet(), busy, feedback, ::back) {
            write("保存 Agent") { connection.call(RuntimeMethods.agentSet, SetAgentParams(it), epoch) }
        }
    } else {
        SettingsScaffold("Agent", serverName, ::back, action = {
            TextButton(enabled = !busy && agents != null && !receipt.unconfirmed, onClick = { feedback = null; draft = AgentDraft(null) }) { Text("新建") }
        }) {
            if (receipt.unconfirmed) {
            Text(settingsUnconfirmed, color = LocalAppColors.current.danger)
            TextButton(onClick = { attempt++ }, enabled = !busy) { Text("刷新核对") }
        }
        feedback?.takeUnless { it == settingsUnconfirmed }?.let { Text(it) }
            if (busy && agents == null) Text("正在读取 Agent")
            if (!busy && !receipt.unconfirmed && feedback != null) TextButton(onClick = { attempt++ }) { Text("刷新") }
            if (agents?.isEmpty() == true) Text("还没有 Agent")
            if (!busy && !receipt.unconfirmed) agents.orEmpty().forEach { agent ->
                SettingsActionRow(agent.name, agent.type.rawValue) {
                    busy = true
                    feedback = null
                    scope.launch {
                        try { draft = AgentDraft(connection.call(RuntimeMethods.agentGet, AgentNameParams(agent.name), epoch)) }
                        catch (error: CancellationException) { throw error }
                        catch (error: Exception) { feedback = settingsError("读取 Agent", error) }
                        finally { busy = false }
                    }
                }
                agent.description?.takeIf(String::isNotBlank)?.let { Text(it, color = LocalAppColors.current.secondaryInk) }
                if (agent.name != "default") TextButton(onClick = { delete = agent.name }) {
                    Text("删除 ${agent.name}", color = LocalAppColors.current.danger)
                }
            }
        }
    }
    delete?.let { name ->
        SettingsConfirmation("删除 Agent？", "将删除 $name。", "删除", { delete = null }) {
            delete = null
            write("删除 Agent") { connection.call(RuntimeMethods.agentDelete, AgentNameParams(name), epoch) }
        }
    }
    if (discard) SettingsConfirmation("放弃编辑？", "未保存的修改将丢失。", "放弃", { discard = false }) {
        discard = false
        draft = null
    }
}

private class AgentDraft(val original: AgentConfig?) {
    var definition by mutableStateOf(original ?: AgentConfig("", AgentType.Native))
    var maxSteps by mutableStateOf(original?.maxSteps?.toString().orEmpty())
    var argsReplacement by mutableStateOf("")
    var replaceArgs by mutableStateOf(false)
    val env = mutableStateListOf<AgentEnvDraft>().apply {
        original?.acp?.env.orEmpty().keys.forEach { add(AgentEnvDraft(it)) }
    }
    val dirty get() = definition != (original ?: AgentConfig("", AgentType.Native)) ||
        maxSteps != original?.maxSteps?.toString().orEmpty() || replaceArgs ||
        env.map { it.name } != original?.acp?.env.orEmpty().keys.toList() || env.any { it.replacement.isNotEmpty() }

    // 检查草稿并按选定 Agent 类型生成定义。
    fun build(names: Set<String>): AgentConfig {
        // 1. 校验名称，并保留公共字段。
        val name = definition.name.trim()
        require(name.isSettingsIdentifier()) { "请输入合法的 Agent 名称" }
        require(original != null || (name != "default" && name !in names)) { "该 Agent 名称已存在" }
        val common = AgentConfig(name, definition.type ?: AgentType.Native, definition.description,
            tools = definition.tools, skills = definition.skills, mcpServers = definition.mcpServers,
            codeMode = original?.codeMode)
        // 2. 只写入所选类型的字段。
        if (common.type == AgentType.Native) {
            val instructions = definition.instructions?.takeUnless(String::isBlank)
            require(name == "default" || instructions != null) { "请输入 Native 指令" }
            val steps = maxSteps.trim().takeIf(String::isNotEmpty)?.let {
                requireNotNull(it.toLongOrNull()?.takeIf { value -> value >= 0 }) { "最大步数必须为非负整数" }
            }
            return common.copy(instructions = instructions, rootInstructions = definition.rootInstructions,
                model = definition.model, compactModel = definition.compactModel, maxSteps = steps)
        }
        val acp = definition.acp ?: ACPCommand("")
        require(acp.command.isNotBlank()) { "请输入 ACP 命令" }
        val envNames = env.map { it.name.trim() }
        require(envNames.all { it.isNotEmpty() && '=' !in it && '\u0000' !in it } && envNames.distinct().size == envNames.size) {
            "环境变量名称不能为空、重复或包含等号"
        }
        val values = env.zip(envNames).associate { (row, key) ->
            key to row.replacement.ifEmpty { acp.env?.get(row.savedName).orEmpty() }
        }
        return common.copy(acp = acp.copy(command = acp.command.trim(),
            args = if (replaceArgs) argsReplacement.takeIf(String::isNotEmpty)?.lines().orEmpty() else acp.args,
            env = values.takeUnless { it.isEmpty() && acp.env == null }))
    }
}

private class AgentEnvDraft(val savedName: String? = null) {
    var name by mutableStateOf(savedName.orEmpty())
    var replacement by mutableStateOf("")
}

// 编辑公共字段和当前类型专用字段；已有 ACP 参数与环境值保持遮蔽。
@Composable
private fun AgentEditor(
    server: SettingsServer, serverName: String, draft: AgentDraft, names: Set<String>, saving: Boolean,
    feedback: String?, onBack: () -> Unit, onSave: (AgentConfig) -> Unit,
) {
    // 1. 按需读取目录或模型，保留表单内的替换值。
    val scope = rememberCoroutineScope()
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    var presets by remember { mutableStateOf<List<AgentPreset>?>(null) }
    var models by remember { mutableStateOf<Pair<Boolean, List<ModelDefinition>>?>(null) }
    var showsLists by remember { mutableStateOf(false) }
    var tools by remember { mutableStateOf(draft.definition.tools.orEmpty().joinToString("\n")) }
    var skills by remember { mutableStateOf(draft.definition.skills.orEmpty().joinToString("\n")) }
    var mcp by remember { mutableStateOf(draft.definition.mcpServers.orEmpty().joinToString("\n")) }
    var mcpMode by remember { mutableStateOf(when {
        draft.definition.mcpServers == null -> "inherit"
        draft.definition.mcpServers.orEmpty().isEmpty() -> "none"
        else -> "list"
    }) }
    val enabled = !busy && !saving
    val definition = draft.definition
    val type = definition.type ?: AgentType.Native
    val acp = definition.acp ?: ACPCommand("")
    fun read(operation: String, request: suspend () -> Unit) {
        if (!enabled) return
        busy = true
        error = null
        scope.launch {
            try { request() }
            catch (failure: CancellationException) { throw failure }
            catch (failure: Exception) { error = settingsError(operation, failure) }
            finally { busy = false }
        }
    }
    fun chooseModel(compact: Boolean) = read("读取已配置模型") {
        models = compact to server.connection.call(RuntimeMethods.modelList, ListModelsParams(), server.epoch).models.orEmpty().filterNotNull()
    }
    fun changeModel(compact: Boolean, model: AgentModelConfig?) {
        draft.definition = if (compact) draft.definition.copy(compactModel = model) else draft.definition.copy(model = model)
        models = null
    }
    // 2. 布局公共、Native 和 ACP 编辑区。
    SettingsScaffold(if (draft.original == null) "新建 Agent" else "编辑 Agent", serverName, onBack, action = {
        TextButton(enabled = enabled, onClick = {
            val config = try { draft.build(names) }
            catch (failure: IllegalArgumentException) { error = failure.message; return@TextButton }
            error = null
            onSave(config)
        }) { Text("保存") }
    }) {
        (error ?: feedback)?.let { Text(it, color = LocalAppColors.current.danger) }
        if (draft.original == null) TextButton(enabled = enabled, onClick = {
            read("读取 Agent 目录") {
                presets = server.connection.call(RuntimeMethods.catalogAgentsList, EmptyParams, server.epoch).presets.orEmpty()
            }
        }) { Text("从目录选择 Agent") }
        SettingsField("Agent 名称", definition.name, enabled, readOnly = draft.original != null) { draft.definition = definition.copy(name = it) }
        if (draft.original == null) SettingsChoice("类型", type.rawValue, mapOf("native" to "Native", "acp" to "ACP"), enabled) {
            draft.definition = definition.copy(type = AgentType(it))
        } else Text(if (type == AgentType.Acp) "ACP" else "Native")
        SettingsField("描述", definition.description.orEmpty(), enabled) { draft.definition = definition.copy(description = it.ifEmpty { null }) }
        if (type == AgentType.Native) {
            SettingsSectionTitle("Native 配置")
            SettingsField("指令", definition.instructions.orEmpty(), enabled, multiline = true) { draft.definition = definition.copy(instructions = it) }
            for ((isCompact, model) in listOf(false to definition.model, true to definition.compactModel)) {
                val label = if (isCompact) "压缩模型" else "模型"
                SettingsActionRow(label, model?.let { "${it.provider}/${it.model ?: "default"}" } ?: "继承") { chooseModel(isCompact) }
            }
            SettingsField("最大步数（0 不限）", draft.maxSteps, enabled) { draft.maxSteps = it }
        } else if (type == AgentType.Acp) {
            SettingsSectionTitle("ACP 配置")
            SettingsField("命令", acp.command, enabled) { draft.definition = definition.copy(acp = acp.copy(command = it)) }
            if (acp.args.isNullOrEmpty() || draft.replaceArgs) {
                SettingsSecret("命令参数（每行一项）", draft.argsReplacement, false, enabled, multiline = true) {
                    draft.replaceArgs = true
                    draft.argsReplacement = it
                }
            }
            if (!acp.args.isNullOrEmpty()) TextButton(enabled = enabled, onClick = {
                draft.replaceArgs = !draft.replaceArgs
                draft.argsReplacement = ""
            }) { Text(if (draft.replaceArgs) "保留已有参数" else "替换已有参数") }
            SettingsSectionTitle("环境变量")
            draft.env.forEach { row -> key(row) {
                SettingsField("变量名称", row.name, enabled) { row.name = it }
                SettingsSecret("变量值", row.replacement, row.savedName != null, enabled) { row.replacement = it }
                TextButton(enabled = enabled, onClick = { draft.env.remove(row) }) { Text("移除变量") }
            } }
            TextButton(enabled = enabled, onClick = { draft.env.add(AgentEnvDraft()) }) { Text("添加变量") }
        }
        SettingsActionRow(if (showsLists) "收起工具、技能和 MCP" else "工具、技能和 MCP") { showsLists = !showsLists }
        if (showsLists) {
            SettingsField("工具（每行一项）", tools, enabled, multiline = true) {
                tools = it; draft.definition = definition.copy(tools = it.agentNames())
            }
            SettingsField("技能（每行一项）", skills, enabled, multiline = true) {
                skills = it; draft.definition = definition.copy(skills = it.agentNames())
            }
            val choices = mapOf("inherit" to "继承", "none" to "不用", "list" to "指定")
            SettingsChoice("MCP", choices.getValue(mcpMode), choices, enabled) {
                mcpMode = it
                draft.definition = definition.copy(mcpServers = when (it) { "inherit" -> null; "none" -> emptyList(); else -> mcp.agentNames() })
            }
            if (mcpMode == "list") SettingsField("MCP 名称（每行一项）", mcp, enabled, multiline = true) {
                mcp = it; draft.definition = definition.copy(mcpServers = it.agentNames())
            }
        }
    }
    // 3. 在选择半屏里应用目录或模型选项。
    presets?.let { entries ->
        AppBottomSheet({ presets = null }, halfExpanded = true) {
            AppSheetHeader("目录 Agent", leadingText = "取消", onLeading = { presets = null })
            Column(Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(horizontal = 20.dp)) {
                if (entries.isEmpty()) Text("目录没有 Agent")
                entries.forEach { preset ->
                    SettingsActionRow(preset.displayName, preset.description) {
                        val base = preset.name.takeIf(String::isSettingsIdentifier) ?: "acp"
                        val name = sequenceOf(base).plus(generateSequence(2) { it + 1 }.map { "$base-$it" })
                            .first { it != "default" && it !in names }
                        draft.definition = draft.definition.copy(name = name, type = AgentType.Acp, description = preset.description,
                            acp = ACPCommand(preset.command, preset.args, preset.env, ephemeralParamOverwrite = preset.ephemeralParamOverwrite))
                        draft.env.clear()
                        preset.env.orEmpty().keys.forEach { draft.env.add(AgentEnvDraft(it)) }
                        draft.replaceArgs = false
                        draft.argsReplacement = ""
                        presets = null
                    }
                }
            }
        }
    }
    models?.let { (compact, entries) ->
        AppBottomSheet({ models = null }, halfExpanded = true) {
            AppSheetHeader(if (compact) "选择压缩模型" else "选择模型", leadingText = "取消", onLeading = { models = null })
            Column(Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(horizontal = 20.dp)) {
                SettingsActionRow("清除覆盖") { changeModel(compact, null) }
                if (entries.isEmpty()) Text("没有已配置模型")
                entries.groupBy { it.ref.providerID }.forEach { (provider, options) ->
                    SettingsActionRow("$provider 的默认模型") { changeModel(compact, AgentModelConfig(provider)) }
                    options.forEach { model ->
                        SettingsActionRow(model.displayName, "$provider/${model.ref.modelID}") {
                            changeModel(compact, AgentModelConfig(provider, model.ref.modelID))
                        }
                    }
                }
            }
        }
    }
}

private fun String.agentNames() = lineSequence().map(String::trim).filter(String::isNotEmpty).toList()
