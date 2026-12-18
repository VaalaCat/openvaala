package cat.vaala.openvaala

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateListOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import cat.vaala.openvaala.protocol.ModelDefaults
import cat.vaala.openvaala.protocol.ProviderConfig
import cat.vaala.openvaala.protocol.ProviderModelConfig
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull

internal val providerProtocols = linkedMapOf(
    "openai_chat" to "OpenAI Chat", "openai_responses" to "OpenAI Responses", "claude" to "Claude",
)
private val providerIdentifier = Regex("[A-Za-z0-9._-]+")
private val headerName = Regex("[!#$%&'*+.^_`~0-9A-Za-z|-]+")

// 检查 HTTP(S) 目标及端点路径。
internal fun getProviderUrl(text: String, isEndpoint: Boolean = false): HttpUrl? {
    // 1. 只接受无内嵌认证、查询或片段的完整地址。
    val raw = text.trim()
    if (!raw.startsWith("https://", true) && !raw.startsWith("http://", true)) return null
    if (raw.any { it.isWhitespace() || it == '\\' }) return null
    if ('@' in raw.substringAfter("://").substringBefore('/')) return null
    val url = raw.toHttpUrlOrNull() ?: return null
    return url.takeIf { it.query == null && it.fragment == null && (!isEndpoint || it.encodedPath != "/") }
}

internal class ProviderHeaderDraft(val savedName: String? = null) {
    var name by mutableStateOf(savedName.orEmpty())
    var replacement by mutableStateOf("")
    var clearValue by mutableStateOf(false)
}

internal class ProviderModelDraft(val originalAlias: String?, alias: String, config: ProviderModelConfig?) {
    var alias by mutableStateOf(alias)
    var config by mutableStateOf(config ?: ProviderModelConfig())
    var contextWindow by mutableStateOf(config?.contextWindow?.toString().orEmpty())
    var maxOutputTokens by mutableStateOf(config?.maxOutputTokens?.toString().orEmpty())
    var reasoningEfforts by mutableStateOf(config?.reasoningEfforts?.joinToString(", "))
    var mergeRoles by mutableStateOf(config?.mergeMessageRoles?.joinToString(", "))
    var inputCapabilities by mutableStateOf(config?.capabilities?.input?.joinToString(", "))
}

internal class ProviderForm(val original: ProviderConfig?, val defaults: ModelDefaults) {
    var id by mutableStateOf(original?.id.orEmpty())
    var protocol by mutableStateOf(original?.protocol ?: if (original == null) "openai_chat" else "openai_responses")
    var baseURL by mutableStateOf(original?.baseURL?.takeIf { getProviderUrl(it) != null }.orEmpty())
    var apiKeyReplacement by mutableStateOf("")
    var toolProfile by mutableStateOf(original?.harnessToolProfile.orEmpty())
    val endpoints = mutableStateMapOf<String, String>().apply {
        original?.endpoints?.filterValues { getProviderUrl(it, true) != null }?.let(::putAll)
    }
    val headers = mutableStateListOf<ProviderHeaderDraft>().apply {
        original?.headers.orEmpty().keys.forEach { add(ProviderHeaderDraft(it)) }
    }
    val models = mutableStateListOf<ProviderModelDraft>().apply {
        original?.models.orEmpty().toSortedMap().forEach { (key, value) -> add(ProviderModelDraft(key, key, value)) }
    }
    var catalogId by mutableStateOf<String?>(null)
    var fallbackDefault by mutableStateOf<ProviderModelDraft?>(null)

    // 校验草稿并组装此次请求。
    fun buildProvider(existingIds: Set<String>, includeModels: Boolean): ProviderConfig {
        // 1. 校验连接字段，合并留空的凭据。
        val providerId = id.trim()
        requireSetting(providerId.isProviderIdentifier(), "请输入合法的提供方 ID")
        requireSetting(original != null || providerId !in existingIds, "提供方 ID 已存在")
        requireSetting(getProviderUrl(baseURL) != null, "请输入不含认证信息、查询或片段的 HTTP(S) 基础地址")
        val endpointValues = endpoints.mapValues { it.value.trim() }.filterValues { it.isNotEmpty() }
        requireSetting(endpointValues.values.all { getProviderUrl(it, true) != null }, "协议端点必须是带路径的 HTTP(S) 地址")
        val headerValues = linkedMapOf<String, String>()
        for (header in headers) {
            val name = header.name.trim()
            requireSetting(headerName.matches(name), "请输入合法的请求头名称")
            requireSetting(headerValues.keys.none { it.equals(name, true) }, "请求头名称不能重复")
            headerValues[name] = when {
                header.clearValue -> ""
                header.replacement.isNotEmpty() -> header.replacement
                else -> original?.headers?.get(header.savedName).orEmpty()
            }
        }

        // 2. 保存时校验并转换模型；拉取只带连接字段。
        val modelValues = if (includeModels) {
            requireSetting(models.isNotEmpty(), "至少添加一个模型")
            val result = linkedMapOf<String, ProviderModelConfig?>()
            for (model in models) {
                val alias = model.alias.trim()
                requireSetting(alias.isProviderIdentifier(), "请输入合法的模型别名")
                requireSetting(alias !in result, "模型别名不能重复")
                val config = model.config
                val efforts = model.reasoningEfforts?.let { parseProviderList(it, "推理强度") }
                val defaultEffort = config.defaultReasoningEffort?.trim()?.ifEmpty { null }
                requireSetting(defaultEffort == null || defaultEffort in (efforts ?: defaults.reasoningEfforts.orEmpty()),
                    "默认推理强度须在有效列表中")
                result[alias] = config.copy(
                    contextWindow = parseProviderCapacity(model.contextWindow, "上下文容量"),
                    maxOutputTokens = parseProviderCapacity(model.maxOutputTokens, "输出上限"),
                    reasoningEfforts = efforts,
                    defaultReasoningEffort = defaultEffort,
                    mergeMessageRoles = model.mergeRoles?.let { parseProviderList(it, "合并消息角色") },
                    reasoningContext = config.reasoningContext.takeIf { (config.protocol ?: protocol) == "openai_responses" },
                    capabilities = if (model.inputCapabilities == null) config.capabilities?.copy(input = null)
                        else cat.vaala.openvaala.protocol.ProviderModelCapabilities(parseProviderList(model.inputCapabilities.orEmpty(), "输入能力")),
                ).takeUnless { it == ProviderModelConfig() }
            }
            result
        } else null
        return ProviderConfig(providerId, protocol.takeUnless { it == "openai_responses" && original != null && original.protocol == null },
            toolProfile.trim().ifEmpty { null }, baseURL.trim(), endpointValues.ifEmpty { null },
            apiKeyReplacement.ifEmpty { original?.apiKey.orEmpty() }, headerValues.ifEmpty { null }, modelValues,
            clearReasoningOnErrors = original?.clearReasoningOnErrors)
    }

    // 找出沿用凭据时需确认的新目标。
    fun getCredentialHostChanges(provider: ProviderConfig): List<String> {
        // 1. 同时核对基础地址和各协议端点。
        val previous = original ?: return emptyList()
        val keepsKey = apiKeyReplacement.isEmpty() && previous.apiKey.isNotEmpty()
        val keepsHeader = headers.any { !it.clearValue && it.replacement.isEmpty() && !previous.headers?.get(it.savedName).isNullOrEmpty() }
        if (!keepsKey && !keepsHeader) return emptyList()
        val hosts = (listOf(previous.baseURL) + previous.endpoints.orEmpty().values).mapNotNull { getProviderUrl(it)?.host }.toSet()
        return (listOf(provider.baseURL) + provider.endpoints.orEmpty().values).mapNotNull { getProviderUrl(it)?.host }
            .distinct().filterNot { it in hosts }
    }

    // 将选择的候选合并到模型草稿。
    fun mergeModels(candidates: Map<String, ProviderModelConfig?>, selected: Set<String>) {
        // 1. 删除取消选择的候选，保留其它模型与已有编辑。
        fun ProviderModelDraft.upstreamId() = config.upstreamModel?.takeIf { it.isNotBlank() } ?: originalAlias ?: alias
        models.removeAll { it.upstreamId() in candidates && it.upstreamId() !in selected }
        for (upstreamId in selected) {
            if (models.any { it.upstreamId() == upstreamId }) continue
            val preferred = upstreamId.replace(Regex("[^A-Za-z0-9._-]+"), "-").takeIf { it.isProviderIdentifier() } ?: "model"
            var alias = preferred
            var suffix = 2
            while (models.any { it.alias.trim() == alias }) alias = "$preferred-${suffix++}"
            val model = candidates[upstreamId] ?: ProviderModelConfig()
            models.add(ProviderModelDraft(null, alias, model.copy(upstreamModel = model.upstreamModel ?: upstreamId)))
        }
    }
}

private fun String.isProviderIdentifier() = providerIdentifier.matches(this) && this != "." && this != ".."
internal class ProviderValidationException(message: String) : Exception(message)
private fun requireSetting(valid: Boolean, reason: String) { if (!valid) throw ProviderValidationException(reason) }

private fun parseProviderCapacity(typed: String, field: String): Long? {
    val raw = typed.trim().uppercase()
    if (raw.isEmpty()) return null
    val numeric = raw.trimEnd('K', 'M')
    val multiplier = when (raw.last()) { 'K' -> 1_000; 'M' -> 1_000_000; else -> 1 }
    val value = if (raw.matches(Regex("[0-9]+(?:\\.[0-9]+)?[KM]|[0-9]+"))) {
        try { numeric.toBigDecimal().multiply(multiplier.toBigDecimal()).longValueExact() }
        catch (_: ArithmeticException) { null }
    } else null
    if (value == null) throw ProviderValidationException("$field 须为非负整数或可换算为整数的 K/M 数值")
    return value.takeUnless { it == 0L }
}

private fun parseProviderList(typed: String, field: String): List<String> {
    if (typed.isBlank()) return emptyList()
    val values = typed.split(',').map(String::trim)
    requireSetting(values.none(String::isEmpty) && values.toSet().size == values.size, "$field 不能包含空项或重复项")
    return values
}
