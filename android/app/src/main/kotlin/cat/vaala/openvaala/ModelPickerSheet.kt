package cat.vaala.openvaala

import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.CircularProgressIndicator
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
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cat.vaala.openvaala.client.RuntimeConnection
import cat.vaala.openvaala.protocol.ExternalOptionChoice
import cat.vaala.openvaala.protocol.ExternalOptionSelection
import cat.vaala.openvaala.protocol.ExternalOptions
import cat.vaala.openvaala.protocol.ListModelsParams
import cat.vaala.openvaala.protocol.ModelList
import cat.vaala.openvaala.protocol.ModelSelection
import cat.vaala.openvaala.protocol.RuntimeMethods
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

// ModelPickerSheet 展示会话的模型、推理强度与外部 Agent 选项，保存后保留半屏。
@Composable
fun ModelPickerSheet(
    connection: RuntimeConnection,
    agentId: String,
    selection: ModelSelection?,
    externalOptions: ExternalOptions?,
    onSelectModel: suspend (ModelSelection) -> Unit,
    onSetExternalOption: (suspend (ExternalOptionSelection) -> Unit)?,
    onDismiss: () -> Unit,
    catalogParams: ListModelsParams = ListModelsParams(agentName = agentId),
    modelCatalog: ModelList? = null,
) {
    val colors = LocalAppColors.current
    val scope = rememberCoroutineScope()
    var loadedModels by remember(connection, catalogParams) { mutableStateOf<ModelList?>(null) }
    var catalogError by remember(connection, catalogParams) { mutableStateOf<String?>(null) }
    var catalogAttempt by remember { mutableIntStateOf(0) }
    var saving by remember { mutableStateOf(false) }
    var saveError by remember { mutableStateOf<String?>(null) }

    // 1. 新对话可直接使用已有目录；其余会话按所属 Agent 或 Session 查询。
    LaunchedEffect(connection, catalogParams, modelCatalog, externalOptions != null, catalogAttempt) {
        if (modelCatalog != null || externalOptions != null) return@LaunchedEffect
        catalogError = null
        try {
            loadedModels = connection.call(RuntimeMethods.modelList, catalogParams)
        } catch (error: CancellationException) {
            throw error
        } catch (error: Exception) {
            catalogError = error.message ?: "无法加载模型"
        }
    }
    val catalog = modelCatalog ?: loadedModels
    val selectedRef = selection?.ref ?: catalog?.agentDefaultModel
    val definition = catalog?.models?.firstOrNull { it?.ref == selectedRef }

    // 2. 逐次保存，选中项由调用方确认后更新。
    fun saveOption(save: suspend () -> Unit) {
        if (saving) return
        saving = true
        saveError = null
        scope.launch {
            try {
                save()
            } catch (error: CancellationException) {
                throw error
            } catch (error: Exception) {
                saveError = error.message ?: "无法保存选项"
            } finally {
                saving = false
            }
        }
    }

    // 3. 在同一张半屏显示选项及保存结果。
    AppBottomSheet(onDismissRequest = { if (!saving) onDismiss() }) {
        AppSheetHeader("模型与选项", trailingText = "完成", onTrailing = onDismiss, trailingEnabled = !saving)
        Column(
            Modifier.fillMaxWidth().testTag("model-sheet").verticalScroll(rememberScrollState())
                .padding(start = 20.dp, end = 20.dp, top = 12.dp, bottom = 20.dp),
        ) {
            saveError?.let { Text(it, color = colors.danger, fontSize = 13.sp) }
            if (externalOptions != null) {
                val groups = listOfNotNull(externalOptions.model, externalOptions.thought, externalOptions.mode) +
                    externalOptions.others.orEmpty()
                Column(Modifier.testTag("model-sheet-acp")) {
                    if (groups.isEmpty()) Text("此 Agent 没有可调整的选项", color = colors.secondaryInk)
                    for (group in groups) {
                        val choices = group.options.orEmpty()
                        val enabled = !saving && onSetExternalOption != null
                        ModelPickerSectionLabel(group.label)
                        val onChoose: (String) -> Unit = { value ->
                            if (onSetExternalOption != null && value != group.currentValue) {
                                saveOption { onSetExternalOption(ExternalOptionSelection(group.kind, group.id, value)) }
                            }
                        }
                        if (choices.isEmpty()) {
                            Text(group.currentValue, color = colors.secondaryInk, fontSize = 14.sp)
                        } else if (group == externalOptions.thought) {
                            ReasoningChoices(choices, group.currentValue, enabled, onChoose)
                        } else {
                            Column(Modifier.selectableGroup()) {
                                for (choice in choices) {
                                    ModelPickerRow(choice.label, choice.value == group.currentValue, enabled) { onChoose(choice.value) }
                                }
                            }
                        }
                    }
                }
            } else if (catalog != null) {
                ModelPickerSectionLabel("模型")
                val models = catalog.models.orEmpty().filterNotNull()
                if (models.isEmpty()) Text("没有可用模型", color = colors.secondaryInk)
                Column(Modifier.selectableGroup()) {
                    for (model in models) {
                        ModelPickerRow(model.displayName, model.ref == selectedRef, !saving) {
                            if (model.ref != selectedRef) saveOption { onSelectModel(ModelSelection(model.ref)) }
                        }
                    }
                }
                val efforts = definition?.reasoningEfforts.orEmpty()
                if (selectedRef != null && efforts.isNotEmpty()) {
                    val selectedEffort = selection?.reasoningEffort ?: definition?.defaultReasoningEffort
                    ModelPickerSectionLabel("推理强度")
                    ReasoningChoices(efforts.map { ExternalOptionChoice(it, it) }, selectedEffort, !saving) { effort ->
                        if (selectedEffort != effort) saveOption { onSelectModel(ModelSelection(selectedRef, effort)) }
                    }
                }
            } else if (catalogError != null) {
                Text(catalogError.orEmpty(), color = colors.danger, fontSize = 13.sp)
                TextButton(onClick = { catalogAttempt++ }) { Text("重新加载") }
            } else {
                CircularProgressIndicator(Modifier.padding(vertical = 12.dp).size(24.dp), color = colors.ink)
            }
        }
    }
}

@Composable
private fun ModelPickerSectionLabel(label: String) {
    Text(label, Modifier.padding(top = 12.dp, bottom = 4.dp), color = LocalAppColors.current.secondaryInk, fontSize = 13.sp)
}

@Composable
internal fun ModelPickerRow(label: String, selected: Boolean, enabled: Boolean, onClick: () -> Unit) {
    val colors = LocalAppColors.current
    Row(
        Modifier.fillMaxWidth().heightIn(min = 44.dp)
            .selectable(selected, enabled = enabled, role = Role.RadioButton, onClick = onClick)
            .padding(vertical = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(label, Modifier.weight(1f), color = colors.ink, fontSize = 15.sp,
            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal)
        if (selected) AppIcon(R.drawable.ic_check, null, Modifier.size(18.dp), tint = colors.ink)
    }
}

@Composable
private fun ReasoningChoices(
    choices: List<ExternalOptionChoice>,
    selectedValue: String?,
    enabled: Boolean,
    onChoose: (String) -> Unit,
) {
    val colors = LocalAppColors.current
    Row(
        Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).selectableGroup().padding(vertical = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        for (choice in choices) {
            val selected = choice.value == selectedValue
            Text(
                text = choice.label,
                modifier = Modifier.clip(CircleShape).background(if (selected) colors.actionFill else colors.quietFill)
                    .selectable(selected, enabled = enabled, role = Role.RadioButton, onClick = { onChoose(choice.value) })
                    .padding(horizontal = 14.dp, vertical = 12.dp),
                color = if (selected) colors.actionInk else colors.ink,
                fontSize = 14.sp,
                fontWeight = FontWeight.Medium,
            )
        }
    }
}
