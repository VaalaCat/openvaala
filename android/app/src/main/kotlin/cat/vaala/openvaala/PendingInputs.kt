package cat.vaala.openvaala

import androidx.annotation.DrawableRes
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.IconButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import cat.vaala.openvaala.protocol.ItemID
import cat.vaala.openvaala.protocol.PendingInput
import cat.vaala.openvaala.protocol.SessionPendingInputs
import cat.vaala.openvaala.protocol.TurnID

// PendingInputActions 对服务端队列里的项发起操作。
data class PendingInputActions(
    val runningTurnId: TurnID?,
    val steer: ((ItemID, TurnID) -> Unit)?,
    val interruptWithInput: (ItemID, TurnID) -> Unit,
    val edit: (ItemID) -> Unit,
    val discard: (ItemID) -> Unit,
)

// PendingInputs 显示待发摘要、逐项操作及撤回确认。
@Composable
fun PendingInputs(inputs: SessionPendingInputs, actions: PendingInputActions) {
    // 1. 显示可收起的队列标题和下一条待发消息。
    val entries = inputs.inputs.orEmpty()
    if (entries.isEmpty()) return
    val colors = LocalAppColors.current
    var expanded by remember { mutableStateOf(false) }
    var confirming by remember { mutableStateOf<ItemID?>(null) }
    val shape = RoundedCornerShape(20.dp)
    Column(Modifier.fillMaxWidth().clip(shape).background(colors.sheet).border(0.5.dp, colors.hairline, shape)) {
        Row(
            Modifier.fillMaxWidth().heightIn(min = 48.dp)
                .clickable(role = Role.Button) { expanded = !expanded }
                .semantics { stateDescription = if (expanded) "已展开" else "已收起" }
                .padding(horizontal = 14.dp, vertical = 8.dp).testTag("pending-inputs-toggle"),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            AppIcon(R.drawable.ic_hourglass_empty, null, Modifier.size(16.dp), colors.secondaryInk)
            Text("${entries.size} 条待发", color = colors.ink, fontSize = 13.sp, fontWeight = FontWeight.SemiBold)
            Box(Modifier.weight(1f)) {
                if (!expanded) {
                    Text(entries.first().preview, color = colors.secondaryInk, fontSize = 12.sp,
                        maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
            AppIcon(R.drawable.ic_chevron_down, null,
                Modifier.size(18.dp).rotate(if (expanded) 180f else 0f), colors.secondaryInk)
        }

        // 2. 展开后按服务端顺序显示可滚动的待发项。
        if (expanded) {
            Column(Modifier.fillMaxWidth().heightIn(max = 220.dp).verticalScroll(rememberScrollState())) {
                entries.forEach { input ->
                    key(input.itemID) {
                        HorizontalDivider(Modifier.padding(horizontal = 14.dp), thickness = 0.5.dp, color = colors.hairline)
                        PendingInputRow(input, inputs.steerTurnID, actions) { confirming = input.itemID }
                    }
                }
            }
        }
    }
    // 3. 只在确认后请求撤回；列表仍等待服务端更新。
    confirming?.let { itemId ->
        AlertDialog(
            onDismissRequest = { confirming = null },
            title = { Text("撤回待发消息？") },
            containerColor = colors.sheet,
            titleContentColor = colors.ink,
            confirmButton = {
                TextButton(onClick = {
                    confirming = null
                    actions.discard(itemId)
                }) { Text("确认撤回", color = colors.danger) }
            },
            dismissButton = { TextButton(onClick = { confirming = null }) { Text("取消", color = colors.secondaryInk) } },
        )
    }
}

// PendingInputRow 显示待发消息、加入当前轮的快捷按钮和完整操作菜单。
@Composable
private fun PendingInputRow(
    input: PendingInput,
    steerTurnId: TurnID?,
    actions: PendingInputActions,
    onConfirmWithdraw: () -> Unit,
) {
    // 1. 根据轮次和能力绑定该消息的菜单与快捷操作。
    val colors = LocalAppColors.current
    var showsMenu by remember { mutableStateOf(false) }
    val steer = actions.steer
    val canSteer = steer != null && steerTurnId != null && !input.isSteer
    val runningTurnId = actions.runningTurnId

    // 2. 正文和图片数量放在左侧，右侧保留完整的 48dp 点击区。
    Row(
        Modifier.fillMaxWidth().clickable(role = Role.Button, onClickLabel = "待发操作") { showsMenu = true }
            .padding(start = 14.dp, end = 4.dp, top = 3.dp, bottom = 3.dp)
            .testTag("pending-input-${input.itemID}"),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Row(
            Modifier.weight(1f).padding(end = 6.dp, top = 4.dp, bottom = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Text(input.preview.ifBlank { if (input.imageCount > 0) "图片" else "附件" },
                modifier = Modifier.weight(1f, fill = false), color = colors.ink, fontSize = 14.sp,
                lineHeight = 18.sp, maxLines = 2, overflow = TextOverflow.Ellipsis)
            if (input.imageCount > 0) {
                Row(
                    Modifier.background(colors.quietFill, CircleShape).padding(horizontal = 6.dp, vertical = 3.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    AppIcon(R.drawable.ic_photo_library, "图片数量", Modifier.size(13.dp), colors.secondaryInk)
                    Text(input.imageCount.toString(), color = colors.secondaryInk, fontSize = 11.sp, maxLines = 1)
                }
            }
        }
        if (canSteer) {
            IconButton(onClick = { steer(input.itemID, steerTurnId) }, modifier = Modifier.size(48.dp)) {
                Box(Modifier.size(32.dp).background(colors.quietFill, CircleShape), contentAlignment = Alignment.Center) {
                    AppIcon(R.drawable.ic_arrow_upward, "加入当前轮", Modifier.size(18.dp), colors.ink)
                }
            }
        }

        // 3. 点击整行或更多按钮打开同一菜单，选择后关闭菜单并执行操作。
        Box {
            IconButton(onClick = { showsMenu = true }, modifier = Modifier.size(48.dp)) {
                AppIcon(R.drawable.ic_more_horiz, "待发操作", Modifier.size(20.dp), colors.secondaryInk)
            }
            DropdownMenu(
                expanded = showsMenu,
                onDismissRequest = { showsMenu = false },
                modifier = Modifier.widthIn(min = 176.dp),
                shape = RoundedCornerShape(16.dp),
                containerColor = colors.sheet,
                tonalElevation = 0.dp,
                border = BorderStroke(0.5.dp, colors.hairline),
            ) {
                if (canSteer) {
                    PendingInputMenuItem("加入当前轮", R.drawable.ic_arrow_upward) {
                        showsMenu = false
                        steer(input.itemID, steerTurnId)
                    }
                }
                if (runningTurnId != null) {
                    PendingInputMenuItem("中断后优先", R.drawable.ic_bolt) {
                        showsMenu = false
                        actions.interruptWithInput(input.itemID, runningTurnId)
                    }
                }
                PendingInputMenuItem("取回编辑", R.drawable.ic_edit) {
                    showsMenu = false
                    actions.edit(input.itemID)
                }
                PendingInputMenuItem("撤回", R.drawable.ic_delete, destructive = true) {
                    showsMenu = false
                    onConfirmWithdraw()
                }
            }
        }
    }
}

// PendingInputMenuItem 显示带图标的操作，撤回项使用危险色。
@Composable
private fun PendingInputMenuItem(label: String, @DrawableRes icon: Int, destructive: Boolean = false, onClick: () -> Unit) {
    // 1. 使用同一排版呈现图标和操作名称。
    val colors = LocalAppColors.current
    DropdownMenuItem(
        text = { Text(label, color = if (destructive) colors.danger else colors.ink, fontSize = 14.sp) },
        leadingIcon = { AppIcon(icon, null, Modifier.size(18.dp), if (destructive) colors.danger else colors.secondaryInk) },
        onClick = onClick,
    )
}
