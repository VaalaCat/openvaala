import RuntimeClient
import RuntimeProtocol
import SwiftUI

struct PendingInputsView: View {
    let sync: ConversationSync
    let pending: SessionPendingInputs
    let activeTurn: TurnID?
    let supportsSteer: Bool
    let ready: Bool
    let onRetrieve: ([Content]) -> Void
    let onError: (String) -> Void

    @State private var isExpanded = false
    @State private var isChanging = false
    @State private var withdrawTarget: ItemID?

    var body: some View {
        let inputs = pending.inputs ?? []
        VStack(alignment: .leading, spacing: 2) {
            Button { isExpanded.toggle() } label: {
                HStack(spacing: 8) {
                    Label("待处理（\(inputs.count)）", systemImage: "tray.full")
                    if !isExpanded, let first = inputs.first, !first.preview.isEmpty {
                        Text(first.preview).fontWeight(.regular).lineLimit(1)
                    }
                    Spacer(minLength: 0)
                    Image(systemName: isExpanded ? "chevron.down" : "chevron.right")
                        .font(.system(size: 10, weight: .semibold)).accessibilityHidden(true)
                }.font(.footnote.weight(.semibold)).foregroundStyle(.secondary).lineLimit(1).frame(minHeight: 44)
                    .contentShape(Rectangle())
            }.buttonStyle(.plain).accessibilityValue(isExpanded ? "已展开" : "已收起")
            if isExpanded {
                ScrollView {
                    VStack(spacing: 2) {
                        ForEach(inputs, id: \.itemID) { entry in
                            HStack(spacing: 8) {
                                Image(systemName: entry.isSteer ? "arrow.turn.down.right" : "clock").foregroundStyle(.secondary)
                                if entry.isSteer { Text("补充").foregroundStyle(.secondary) }
                                if !entry.preview.isEmpty || entry.imageCount == 0 {
                                    Text(entry.preview.isEmpty ? "待处理消息" : entry.preview).lineLimit(1)
                                }
                                if entry.imageCount > 0 {
                                    Label("\(entry.imageCount) 张图片", systemImage: "photo").foregroundStyle(.secondary)
                                }
                                Spacer(minLength: 0)
                                Menu {
                                    if supportsSteer, let turn = pending.steerTurnID, !entry.isSteer {
                                        Button("加入当前轮", systemImage: "arrow.turn.down.right") {
                                            change { try await sync.steerInput(entry.itemID, turnID: turn) }
                                        }
                                    }
                                    if let turn = activeTurn {
                                        Button("中断后优先处理", systemImage: "arrow.up.to.line") {
                                            change { try await sync.interruptTurnWithInput(turn, itemID: entry.itemID) }
                                        }
                                    }
                                    Button("取回编辑", systemImage: "arrow.uturn.backward") {
                                        change { onRetrieve(try await sync.withdrawInput(entry.itemID, returnContent: true)) }
                                    }
                                    Button("撤回", systemImage: "trash", role: .destructive) { withdrawTarget = entry.itemID }
                                } label: {
                                    Image(systemName: "ellipsis").font(.system(size: 12, weight: .semibold)).foregroundStyle(.primary).frame(width: 30, height: 30)
                                }
                                .accessibilityLabel("待处理项操作")
                                .disabled(!ready || isChanging)
                            }
                            .font(.footnote)
                        }
                    }
                }
                .frame(height: min(108, CGFloat(inputs.count * 31)))
            }
        }
        .padding(.horizontal, 12)
        .background(AppTheme.selection, in: .rect(cornerRadius: 16))
        .tint(.secondary)
        .accessibilityIdentifier("pending-inputs")
        .confirmationDialog("撤回这条待处理消息？", isPresented: Binding(
            get: { withdrawTarget != nil }, set: { if !$0 { withdrawTarget = nil } }), titleVisibility: .visible) {
            if let target = withdrawTarget {
                Button("确认撤回", role: .destructive) {
                    change { _ = try await sync.withdrawInput(target, returnContent: false) }
                }
            }
        }
    }

    private func change(_ action: @escaping @MainActor () async throws -> Void) {
        guard !isChanging else { return }
        isChanging = true
        Task {
            defer { isChanging = false }
            do { try await action() } catch { onError(error.localizedDescription) }
        }
    }
}
