import Foundation
import RuntimeProtocol
import Testing
@testable import RuntimeClient

@Suite(.timeLimit(.minutes(1)))
struct ConversationSyncTests {
    // Web: open_existing_loads_history, load_earlier_items_prepends_page, open_and_stream；使用独立的真实 serve。
    @Test(.enabled(if: ProcessInfo.processInfo.environment["OPENVAALA_IOS_SYNC_SMOKE_URL"] != nil))
    func liveSnapshotEarlierPageAndSavedReply() async throws {
        let environment = ProcessInfo.processInfo.environment
        let url = try #require(environment["OPENVAALA_IOS_SYNC_SMOKE_URL"])
        let address = try #require(URL(string: url))
        let token = try #require(environment["OPENVAALA_IOS_SYNC_SMOKE_TOKEN"])
        let id = try #require(environment["OPENVAALA_IOS_SYNC_SMOKE_CONVERSATION"])
        let connection = RuntimeConnection(transport: try DirectTransport(address: address, token: token, allowsLocalPlaintext: true))
        let sync = ConversationSync(conversationID: id, connection: connection)
        var screens = await sync.screens().makeAsyncIterator()
        let tasks = SyncTasks(connection: Task { await connection.run() }, sync: Task { try await sync.run() })
        defer { tasks.cancel() }

        // 1. 已经结束的 26 轮超过 50 条，必须能用向前游标翻页。
        let first = try await nextScreen(from: &screens) { $0.state != .syncing }
        try #require(first.state == .synced)
        let sessionID = try #require(first.rootSessionID)
        try #require(first.earlierCursor != nil)
        #expect(first.items.count == 50)
        try await sync.loadEarlier(in: sessionID)
        let earlier = try await nextScreen(from: &screens) { $0.items.count > first.items.count }
        #expect(earlier.items.first?.ordinal == 1)
        #expect(earlier.items.suffix(first.items.count).map(\.id) == first.items.map(\.id))
        #expect(earlier.lastDeliveredOrdinal == first.lastDeliveredOrdinal)

        // 2. 仅用 RPC 触发假模型，按画面验证实时保存与终态。
        _ = try await connection.call(RuntimeMethods.conversationSubmitInput, SubmitInputParams(
            conversationID: id, mode: .normal, content: [.text(TextContent(text: "iOS conversation sync smoke"))]
        ))
        let final = try await nextScreen(from: &screens) { screen in
            screen.items.contains { item in
                item.ordinal != nil && textOf(item) == "iOS sync smoke reply" && screen.turns[item.turnID]?.status == .completed
            }
        }
        #expect(final.lastDeliveredOrdinal > first.lastDeliveredOrdinal)
        print("ConversationSync: snapshot \(first.items.count), after pagination \(earlier.items.count), after saved \(final.items.count), turn completed")
        await tasks.stop()
    }

    // Web: switching_conversation_drops_old_events, pending_deltas_flush_before_stop。
    @Test func keepsOtherConversationOutAndUnsubscribesOnStop() async throws {
        let h = SyncHarness()
        var requests = h.wire.transport.sent.makeAsyncIterator()
        var screens = await h.sync.screens().makeAsyncIterator()
        let tasks = h.start()
        defer { tasks.cancel() }
        try await h.initial(from: &requests)
        _ = try await nextScreen(from: &screens) { $0.state == .synced }
        var unrelated = saved([logged(19, id: "other-server-view")])
        unrelated.conversationID = "other-conversation"
        try await h.send(.itemsSaved(unrelated))
        unrelated.conversationID = "c"
        unrelated.sessionID = "unfollowed"
        try await h.send(.itemsSaved(unrelated))
        try await h.send(.itemsSaved(saved([logged(1)])))
        let screen = try await nextScreen(from: &screens) { !$0.items.isEmpty }
        #expect(screen.items.map(\.id) == ["item-1"])
        #expect(screen.lastDeliveredOrdinal == 1)

        tasks.sync.cancel()
        let content = try await nextRequest("session/unsubscribe", from: &requests)
        #expect(content.params?["session_id"] == .string("root"))
        try await h.wire.reply(to: content, with: EmptyResult())
        let conversation = try await nextRequest("conversation/unsubscribe", from: &requests)
        #expect(conversation.params?["conversation_id"] == .string("c"))
        try await h.wire.reply(to: conversation, with: EmptyResult())
        try await tasks.sync.value
        #expect(await screens.next() == nil)
        await tasks.stop()
    }

    @Test(arguments: [TurnStatus.completed, .failed])
    func subSessionOnlySubscribesToItsContentAndReadsTurnUsage(terminal: TurnStatus) async throws {
        let h = SyncHarness()
        var worker = info()
        worker.session.id = "worker"
        worker.session.parentSessionID = "root"
        let sync = ConversationSync(conversationID: "c", connection: h.wire.connection,
            rootSessionID: "root", title: "Review", session: worker)
        try await sync.follow("worker")
        var requests = h.wire.transport.sent.makeAsyncIterator()
        var screens = await sync.screens(for: "worker").makeAsyncIterator()
        let tasks = SyncTasks(connection: Task { await h.wire.connection.run() }, sync: Task { try await sync.run() })
        defer { tasks.cancel() }
        try await h.handshake(from: &requests)
        let content = try await nextRequest("session/subscribe", from: &requests)
        #expect(content.params?["session_id"] == .string("worker"))
        try await h.wire.reply(to: content, with: snapshot(tail: 1, historySource: "native:worker"))
        let history = try await nextRequest("session/items/list", from: &requests)
        try await h.wire.reply(to: history, with: ListItemsResult(items: [logged(1)]))
        _ = try await nextScreen(from: &screens) { $0.state == .synced }

        try await h.send(.turnFinished(TurnFinishedParams(conversationID: "c", sessionID: "worker",
            subscription: .session, turnID: "t", status: terminal)))
        _ = try await nextScreen(from: &screens) { $0.turns["t"]?.status == terminal }
        let lookup = Task { await sync.loadTurnDetails(in: "worker") }
        defer { lookup.cancel() }
        let turns = try await nextRequest("session/turns/get", from: &requests)
        try await h.wire.reply(to: turns, with: GetTurnsResult(turns: [Turn(id: "t", conversationID: "c",
            sessionID: "worker", status: terminal, usage: TokenUsage(input: 1250, output: 78, cacheRead: 0, cacheWrite: 0, reasoning: 0))]))
        await lookup.value
        let result = try await nextScreen(from: &screens) { $0.turns["t"]?.inputTokens == 1250 }
        #expect(result.turns["t"]?.status == terminal)
        #expect(result.turns["t"]?.outputTokens == 78)
        #expect(result.rootSessionID == "root")

        tasks.sync.cancel()
        let unsubscribe = try await nextRequest("session/unsubscribe", from: &requests)
        #expect(unsubscribe.params?["session_id"] == .string("worker"))
        try await h.wire.reply(to: unsubscribe, with: EmptyResult())
        try await tasks.sync.value
        await tasks.stop()
    }

    // Web: session_terminal_status_reconciles_running_turn_{completed,failed,interrupted}_{during_sync,after_sync}。
    @Test(arguments: [TurnStatus.completed, .failed, .interrupted], [true, false])
    func sessionStatusReconcilesTurn(_ terminal: TurnStatus, duringSnapshot: Bool) async throws {
        let h = SyncHarness()
        var requests = h.wire.transport.sent.makeAsyncIterator()
        var screens = await h.sync.screens().makeAsyncIterator()
        let tasks = h.start()
        defer { tasks.cancel() }
        var running = info()
        running.state = .running
        running.activeTurnID = "t"
        let update = ServerNotification.sessionStatusUpdated(SessionStatusUpdatedParams(
            conversationID: "c", sessionID: "root", subscription: .conversation, info: info(lastTurn: "t", terminal: terminal)
        ))
        try await h.handshake(from: &requests)
        try await h.subscriptions(from: &requests, snapshot: snapshot(tail: 0), info: running)
        let page = try await nextRequest("session/items/list", from: &requests)
        if duringSnapshot { try await h.send(update) }
        try await h.wire.reply(to: page, with: ListItemsResult(items: []))
        if !duringSnapshot {
            let initial = try await nextScreen(from: &screens) { $0.state == .synced }
            #expect(initial.turns["t"]?.status == .running)
            try await h.send(update)
        }
        let result = try await nextScreen(from: &screens) { $0.turns["t"]?.status == terminal }
        #expect(result.sessions["root"]?.state == .idle)
        await tasks.stop()
    }

    // Web: streaming_deltas_publish_once_per_interval_for_1_items / _3_items。
    @Test(arguments: [1, 3])
    func deltaClockPublishesOneBatch(itemCount: Int) async throws {
        let h = SyncHarness()
        var requests = h.wire.transport.sent.makeAsyncIterator()
        var screens = await h.sync.screens().makeAsyncIterator()
        var ticks = h.deltaClock.sleeps.makeAsyncIterator()
        let tasks = h.start()
        defer { tasks.cancel() }
        try await h.initial(from: &requests)
        _ = try await nextScreen(from: &screens) { $0.state == .synced }
        for i in 0..<itemCount {
            try await h.send(.itemStarted(itemEvent(turn: "t", index: i, item: textItem("draft-\(i)", turn: "t", text: ""))))
        }
        _ = try await nextScreen(from: &screens) { $0.items.count == itemCount }
        for i in 0..<itemCount { try await h.send(.itemDelta(itemEvent(turn: "t", index: i, delta: "chunk-\(i)"))) }
        let tick = try #require(await ticks.next())
        #expect(tick.delay == .milliseconds(50))
        // 逐次开放虚拟时钟，用最后一项确认整批增量都已发布。
        await h.deltaClock.advance(tick)
        var batch = try #require(await screens.next())
        while textOf(batch.items.last) != "chunk-\(itemCount - 1)" {
            let nextTick = try #require(await ticks.next())
            await h.deltaClock.advance(nextTick)
            batch = try #require(await screens.next())
        }
        #expect(batch.items.map { textOf($0) } == (0..<itemCount).map { "chunk-\($0)" })
        await tasks.stop()
    }

    // Web: open_and_stream, open_existing_loads_history, notifications_during_sync_delivered_in_order,
    // stale_items_saved_dropped, pending_notifications_staged_and_reconnect_replaces_snapshot。
    @Test(arguments: [false, true])
    func stagesFramesUntilBothSnapshotsAndHistoryArrive(savedDuringFetch: Bool) async throws {
        let h = SyncHarness()
        var requests = h.wire.transport.sent.makeAsyncIterator()
        var screens = await h.sync.screens().makeAsyncIterator()
        let tasks = h.start()
        defer { tasks.cancel() }
        try await h.handshake(from: &requests)
        try await h.subscriptions(from: &requests, snapshot: snapshot(tail: 2, pending: "queued"))
        let page = try await nextRequest("session/items/list", from: &requests)
        #expect(page.params?["order"] == .string("desc"))
        #expect(page.params?["limit"] == .integer(50))
        #expect(try await nextScreen(from: &screens) { $0.state == .syncing }.items.isEmpty)
        if savedDuringFetch {
            try await h.send(.itemsSaved(saved([logged(2), logged(3)])))
            try await h.send(.sessionPendingInputsUpdated(pending(nil)))
            try await h.send(.itemStarted(itemEvent(turn: "active", item: textItem("draft", turn: "active", text: ""))))
            try await h.send(.itemDelta(itemEvent(turn: "active", delta: "a")))
            try await h.send(.itemDelta(itemEvent(turn: "active", delta: "b")))
        }
        try await h.wire.reply(to: page, with: ListItemsResult(items: [logged(3), logged(2), logged(1)], nextCursor: 1))
        let screen = try await nextScreen(from: &screens) { screen in
            screen.state == .synced && (!savedDuringFetch || screen.items.last?.id == "draft" && textOf(screen.items.last) == "ab")
        }
        #expect(screen.title == "fixture title")
        #expect(screen.rootSessionID == "root")
        #expect(screen.items.compactMap(\.ordinal) == (savedDuringFetch ? [1, 2, 3] : [1, 2]))
        #expect(screen.earlierCursor == 1)
        #expect(screen.pendingInputs.inputs?.map(\.itemID) == (savedDuringFetch ? [] : ["queued"]))
        await tasks.stop()
    }

    // Web: saved_item_replaces_streaming_in_place, compaction_placeholder_is_removed_on_unsaved_interrupt_and_saved_summary_survives_later_failure,
    // pending_deltas_flush_before_item/completed, pending_deltas_flush_before_items/saved, turn_finished_keeps_final_model_call。
    @Test(arguments: [TurnStatus.completed, .failed, .interrupted])
    func mergesDraftsByTurnAndIndexThenCommitsByID(terminal: TurnStatus) async throws {
        let h = SyncHarness()
        var requests = h.wire.transport.sent.makeAsyncIterator()
        var screens = await h.sync.screens().makeAsyncIterator()
        let tasks = h.start()
        defer { tasks.cancel() }
        try await h.initial(from: &requests)
        _ = try await nextScreen(from: &screens) { $0.state == .synced }
        for (turn, item) in [("a", "first"), ("b", "second")] {
            try await h.send(.itemStarted(itemEvent(turn: turn, item: textItem(item, turn: turn, text: ""))))
        }
        try await h.send(.itemDelta(itemEvent(turn: "a", delta: "only A")))
        try await h.send(.itemCompleted(itemEvent(turn: "b", item: textItem("second", turn: "b", text: "B final"))))
        let completed = try await nextScreen(from: &screens) { $0.items.count == 2 && $0.items[1].isStreaming == false }
        #expect(completed.items.map { textOf($0) } == ["only A", "B final"])
        #expect(completed.items[1].ordinal == nil)
        try await h.send(.itemsSaved(saved([LoggedItem(ordinal: 1, item: textItem("second", turn: "b", text: "B saved"))])))
        try await h.send(.itemInterrupted(itemEvent(turn: "a")))
        try await h.send(.itemStarted(itemEvent(turn: "b", item: textItem("second", turn: "b", text: "late"))))
        try await h.send(.itemDelta(itemEvent(turn: "b", delta: "late")))
        try await h.send(.itemInterrupted(itemEvent(turn: "b")))
        try await h.send(.turnFinished(TurnFinishedParams(
            conversationID: "c", sessionID: "root", subscription: .session, turnID: "b", status: terminal, finalModelCallID: "call"
        )))
        let finished = try await nextScreen(from: &screens) { $0.turns["b"]?.status == terminal }
        #expect(finished.items.map(\.id) == ["second"])
        #expect(finished.items.map(\.ordinal) == [1])
        #expect(textOf(finished.items.first) == "B saved")
        #expect(finished.turns["b"]?.finalModelCallID == "call")
        await tasks.stop()
    }

    // Web: load_earlier_items_prepends_page, pending_deltas_find_their_item_after_history_is_prepended,
    // streaming_deltas_publish_once_per_interval_for_1_items / _3_items。
    @Test(arguments: [1, 3])
    func earlierPageDoesNotMoveDeltaTarget(itemCount: Int) async throws {
        let h = SyncHarness()
        var requests = h.wire.transport.sent.makeAsyncIterator()
        var screens = await h.sync.screens().makeAsyncIterator()
        var deltaTicks = h.deltaClock.sleeps.makeAsyncIterator()
        let tasks = h.start()
        defer { tasks.cancel() }
        try await h.initial(from: &requests, snapshot: snapshot(tail: 2), page: ListItemsResult(items: [logged(2)], nextCursor: 2))
        _ = try await nextScreen(from: &screens) { $0.state == .synced }
        for i in 0..<itemCount {
            try await h.send(.itemStarted(itemEvent(turn: "active", index: i, item: textItem("draft-\(i)", turn: "active", text: ""))))
        }
        try await h.send(.itemDelta(itemEvent(turn: "active", delta: "a")))
        let tick = try #require(await deltaTicks.next())
        let page = Task { try await h.sync.loadEarlier(in: "root") }
        let request = try await nextRequest("session/items/list", from: &requests)
        #expect(request.params?["cursor"] == .integer(2))
        try await h.wire.reply(to: request, with: ListItemsResult(items: [logged(1)]))
        try await page.value
        try await h.send(.itemDelta(itemEvent(turn: "active", delta: "b")))
        // 非增量通知作为同一流中的处理标记，确保末段没有被翻页覆盖。
        try await h.send(.turnStarted(TurnStartedParams(conversationID: "c", sessionID: "root", subscription: .session, turnID: "active")))
        let screen = try await nextScreen(from: &screens) { $0.turns["active"]?.status == .running }
        #expect(screen.items.map(\.id) == ["item-1", "item-2"] + (0..<itemCount).map { "draft-\($0)" })
        #expect(textOf(screen.items[2]) == "ab")
        #expect(screen.lastDeliveredOrdinal == 2)
        #expect(screen.earlierCursor == nil)
        await h.deltaClock.advance(tick)
        await tasks.stop()
    }

    // Web: reconnect_resumes_without_gap, resync_drops_unsaved_items_missing_from_snapshot,
    // resync_clears_finished_running_turns, pending_notifications_staged_and_reconnect_replaces_snapshot。
    @Test(arguments: [TurnStatus.completed, .interrupted])
    func reconnectCatchesUpWithoutLosingTerminalFrame(terminal: TurnStatus) async throws {
        let h = SyncHarness()
        var requests = h.wire.transport.sent.makeAsyncIterator()
        var screens = await h.sync.screens().makeAsyncIterator()
        let tasks = h.start()
        defer { tasks.cancel() }
        try await h.initial(from: &requests, snapshot: snapshot(tail: 3, pending: "old"), page: ListItemsResult(items: [logged(3)], nextCursor: 3))
        _ = try await nextScreen(from: &screens) { $0.state == .synced }
        try await h.send(.itemStarted(itemEvent(turn: "active", item: textItem("abandoned", turn: "active", text: "draft"))))
        _ = try await nextScreen(from: &screens) { $0.items.last?.id == "abandoned" }
        try await h.reconnect(from: &requests)
        try await h.subscriptions(from: &requests, snapshot: snapshot(tail: 6, pending: "new"), info: info(lastTurn: "active", terminal: terminal))
        let first = try await nextRequest("session/items/list", from: &requests)
        #expect(first.params?["order"] == .string("asc"))
        #expect(first.params?["cursor"] == .integer(3))
        try await h.wire.reply(to: first, with: ListItemsResult(items: [logged(4), logged(5)]))
        let second = try await nextRequest("session/items/list", from: &requests)
        #expect(second.params?["cursor"] == .integer(5))
        try await h.send(.itemsSaved(saved([logged(6), logged(7)])))
        try await h.wire.reply(to: second, with: ListItemsResult(items: [logged(6), logged(7)]))
        let screen = try await nextScreen(from: &screens) { $0.state == .synced && $0.lastDeliveredOrdinal == 7 }
        #expect(screen.items.compactMap(\.ordinal) == [3, 4, 5, 6, 7])
        #expect(screen.earlierCursor == 3)
        #expect(screen.turns["active"]?.status == terminal)
        #expect(screen.pendingInputs.inputs?.map(\.itemID) == ["new"])
        await tasks.stop()
    }

    // Web: switch_A_B_A_ignores_late_pagination_reply_and_keeps_only_target_notifications,
    // session_only_sync_leaves_the_conversation_subscription_to_the_root_sync。
    @Test func changingFollowDiscardsOldPageWithoutResubscribingConversation() async throws {
        let h = SyncHarness()
        var requests = h.wire.transport.sent.makeAsyncIterator()
        var screens = await h.sync.screens(for: "root").makeAsyncIterator()
        var child = await h.sync.screens(for: "child").makeAsyncIterator()
        let tasks = h.start()
        defer { tasks.cancel() }
        try await h.initial(from: &requests, snapshot: snapshot(tail: 3), page: ListItemsResult(items: [logged(3)], nextCursor: 3))
        _ = try await nextScreen(from: &screens) { $0.state == .synced }
        let pagination = Task { try await h.sync.loadEarlier(in: "root") }
        let oldPage = try await nextRequest("session/items/list", from: &requests)
        let follow = Task { try await h.sync.follow("child") }
        let unsub = try await nextRequest("session/unsubscribe", from: &requests)
        #expect(unsub.params?["session_id"] == .string("root"))
        try await h.wire.reply(to: unsub, with: EmptyResult())
        let sub = try await nextRequest("session/subscribe", from: &requests)
        #expect(sub.params?["session_id"] == .string("child"))
        try await h.wire.reply(to: sub, with: snapshot(tail: 1, historySource: "native:child"))
        let newPage = try await nextRequest("session/items/list", from: &requests)
        try await h.wire.reply(to: newPage, with: ListItemsResult(items: [logged(1, id: "child-item")]))
        try await follow.value
        try await h.wire.reply(to: oldPage, with: ListItemsResult(items: [logged(2, id: "stale-page")]))
        try await pagination.value
        let current = await h.sync.screens(for: "root").makeAsyncIterator()
        var root = current
        let existing = try #require(await root.next())
        #expect(existing.items.map(\.id) == ["item-3"])
        #expect(existing.earlierCursor == 3)
        let followed = try await nextScreen(from: &child) { $0.state == .synced && !$0.items.isEmpty }
        #expect(followed.items.map(\.id) == ["child-item"])
        await tasks.stop()
    }

    // Web: external_history_replaced_at_equal_tail_restoring_true / _false。
    @Test(arguments: [false, true])
    func replacesExternalHistoryAtSameOrdinal(restoring: Bool) async throws {
        let h = SyncHarness()
        var requests = h.wire.transport.sent.makeAsyncIterator()
        var screens = await h.sync.screens().makeAsyncIterator()
        let tasks = h.start()
        defer { tasks.cancel() }
        let external = info(external: true)
        let historySource = "external:default::"
        try await h.initial(from: &requests, snapshot: snapshot(tail: 2, historySource: historySource), page: ListItemsResult(items: [logged(2, id: "old")]), info: external)
        _ = try await nextScreen(from: &screens) { $0.state == .synced }
        try await h.reconnect(from: &requests)
        if restoring {
            try await h.subscriptions(from: &requests, snapshot: snapshot(tail: 0, restoring: true, historySource: historySource), info: external)
            let waiting = try await nextScreen(from: &screens) { $0.isRestoring }
            #expect(waiting.items.isEmpty)
            try await h.send(.subscriptionClosed(closed("external history ready")))
            try await h.wire.reply(to: try await nextRequest("session/subscribe", from: &requests), with: snapshot(tail: 2, historySource: historySource))
        } else {
            try await h.subscriptions(from: &requests, snapshot: snapshot(tail: 2, historySource: historySource), info: external)
        }
        let page = try await nextRequest("session/items/list", from: &requests)
        #expect(page.params?["order"] == .string("desc"))
        try await h.wire.reply(to: page, with: ListItemsResult(items: [logged(2, id: "new")] ))
        let screen = try await nextScreen(from: &screens) { $0.state == .synced && $0.items.last?.id == "new" }
        #expect(screen.items.map(\.id) == ["new"])
        #expect(screen.lastDeliveredOrdinal == 2)
        await tasks.stop()
    }

    // Web: tool_progress_delivered_for_history_tool_call。
    @Test func savedToolResultReplacesProgressByCallID() async throws {
        let h = SyncHarness()
        var requests = h.wire.transport.sent.makeAsyncIterator()
        var screens = await h.sync.screens().makeAsyncIterator()
        let tasks = h.start()
        defer { tasks.cancel() }
        let call = Item.toolCall(.init(id: "tool", turnID: "a"), ToolCall(callID: "call", name: "demo", arguments: "{}"))
        try await h.initial(from: &requests, snapshot: snapshot(tail: 1), page: ListItemsResult(items: [LoggedItem(ordinal: 1, item: call)]))
        for chunk in ["one", "two"] {
            var event = itemEvent(turn: "a", index: 42)
            event.toolProgress = AgentToolProgress(callID: "call", stream: .terminal, content: .string(chunk))
            try await h.send(.itemToolProgress(event))
        }
        let progress = try await nextScreen(from: &screens) { $0.toolProgress["call"]?.content == .string("onetwo") }
        #expect(progress.items.first?.id == "tool")
        let result = Item.toolResult(.init(id: "result", turnID: "a"), ToolResult(callID: "call", content: .string("done")))
        try await h.send(.itemsSaved(saved([LoggedItem(ordinal: 2, item: result)])))
        let completed = try await nextScreen(from: &screens) { $0.lastDeliveredOrdinal == 2 }
        #expect(completed.toolProgress.isEmpty)
        #expect(getToolResultsByCallID(completed.items)["call"]?.id == "result")
        await tasks.stop()
    }

    // Web: server_closed_subscription_resyncs, configuration_applied_after_turn_resyncs_without_duplicate_history。
    @Test(arguments: [SubscriptionKind.session, .conversation])
    func recoversOnlyClosedSubscription(kind: SubscriptionKind) async throws {
        let h = SyncHarness()
        var requests = h.wire.transport.sent.makeAsyncIterator()
        var screens = await h.sync.screens().makeAsyncIterator()
        let tasks = h.start()
        defer { tasks.cancel() }
        try await h.initial(from: &requests, snapshot: snapshot(tail: 1), page: ListItemsResult(items: [logged(1)]))
        _ = try await nextScreen(from: &screens) { $0.state == .synced }
        try await h.send(.subscriptionClosed(closed("conversation reconfigured", kind: kind)))
        if kind == .conversation {
            try await h.open(from: &requests)
            let request = try await nextRequest("conversation/subscribe", from: &requests)
            try await h.wire.reply(to: request, with: SubscribeConversationResult(title: "recovered", sessions: [info()]))
        } else {
            let request = try await nextRequest("session/subscribe", from: &requests)
            try await h.wire.reply(to: request, with: snapshot(tail: 1, pending: "recovered"))
        }
        let recovered = try await nextScreen(from: &screens) {
            $0.state == .synced && ($0.title == "recovered" || $0.pendingInputs.inputs?.first?.itemID == "recovered")
        }
        #expect(recovered.items.map(\.ordinal) == [1])
        await tasks.stop()
    }
}

struct SyncHarness {
    let wire = ConnectionHarness()
    let deltaClock = ManualConnectionClock()
    let sync: ConversationSync

    init() {
        let clock = deltaClock
        sync = ConversationSync(conversationID: "c", connection: wire.connection, waitForDeltaBatch: { try await clock.sleep(.milliseconds(50)) })
    }

    func start() -> SyncTasks {
        SyncTasks(connection: Task { await wire.connection.run() }, sync: Task { try await sync.run() })
    }

    func send(_ notification: ServerNotification) async throws { try await wire.transport.receive(notification) }

    func handshake(from requests: inout AsyncStream<WireFrame>.Iterator) async throws {
        try await wire.reply(to: try await nextRequest("initialize", from: &requests), with: wire.identity)
    }

    func open(from requests: inout AsyncStream<WireFrame>.Iterator) async throws {
        let opened = try await nextRequest("conversation/open", from: &requests)
        try await wire.reply(to: opened, with: ConversationResult(conversation: Conversation(
            id: "c", executorSettings: ExecutorSettings(), rootSessionID: "root"
        )))
    }

    func subscriptions(from requests: inout AsyncStream<WireFrame>.Iterator, snapshot: SubscribeSessionResult, info: SessionRuntimeInfo = info()) async throws {
        try await open(from: &requests)
        let first = try #require(await requests.next())
        let second = try #require(await requests.next())
        #expect(first["method"] != second["method"])
        // 两种订阅均已发出，先回 Session 快照。
        let status = first["method"] == .string("conversation/subscribe") ? first : second
        let content = first["method"] == .string("session/subscribe") ? first : second
        #expect(status["method"] == .string("conversation/subscribe"))
        #expect(content["method"] == .string("session/subscribe"))
        try await wire.reply(to: content, with: snapshot)
        try await wire.reply(to: status, with: SubscribeConversationResult(title: "fixture title", sessions: [info]))
    }

    func initial(from requests: inout AsyncStream<WireFrame>.Iterator, snapshot: SubscribeSessionResult = snapshot(tail: 0),
                 page: ListItemsResult = ListItemsResult(items: []), info: SessionRuntimeInfo = info()) async throws {
        try await handshake(from: &requests)
        try await subscriptions(from: &requests, snapshot: snapshot, info: info)
        try await wire.reply(to: try await nextRequest("session/items/list", from: &requests), with: page)
    }

    func reconnect(from requests: inout AsyncStream<WireFrame>.Iterator) async throws {
        var sleeps = wire.clock.sleeps.makeAsyncIterator()
        await wire.transport.drop()
        let retry = try await nextSleep(handshake: false, from: &sleeps)
        await wire.clock.advance(retry)
        try await handshake(from: &requests)
    }
}

struct SyncTasks {
    let connection: Task<Void, Never>
    let sync: Task<Void, any Error>
    func cancel() { connection.cancel(); sync.cancel() }
    func stop() async { cancel(); await connection.value; _ = await sync.result }
}

func nextRequest(_ method: String, from requests: inout AsyncStream<WireFrame>.Iterator) async throws -> WireFrame {
    let request = try #require(await requests.next())
    try #require(request["method"] == .string(method))
    return request
}

func nextScreen(from screens: inout AsyncStream<ConversationScreen>.Iterator, matching: (ConversationScreen) -> Bool) async throws -> ConversationScreen {
    while let screen = await screens.next() { if matching(screen) { return screen } }
    throw CancellationError()
}

func snapshot(tail: Ordinal, pending itemID: ItemID? = nil, restoring: Bool = false, historySource: String = "native:root") -> SubscribeSessionResult {
    SubscribeSessionResult(restoring: restoring, historySource: historySource, lastSavedOrdinal: tail, streamingItems: [], pendingInputs: pending(itemID).pendingInputs)
}

private func info(external: Bool = false, lastTurn: TurnID? = nil, terminal: TurnStatus? = nil) -> SessionRuntimeInfo {
    SessionRuntimeInfo(session: Session(id: "root", conversationID: "c", agentName: "default", external: external ? ExternalSession(agentType: .acp) : nil),
                       state: .idle, lastTurnID: lastTurn, lastTurnStatus: terminal,
                       context: ContextUsage(window: 0, tokens: 0, source: .unknown),
                       usage: TokenUsage(input: 0, output: 0, cacheRead: 0, cacheWrite: 0, reasoning: 0))
}

func pending(_ itemID: ItemID?) -> SessionPendingInputsUpdatedParams {
    let inputs = itemID.map { [PendingInput(itemID: $0, preview: "preview", imageCount: 0, isSteer: false)] } ?? []
    return SessionPendingInputsUpdatedParams(conversationID: "c", sessionID: "root", subscription: .session, pendingInputs: SessionPendingInputs(inputs: inputs))
}

private func closed(_ reason: String, kind: SubscriptionKind = .session) -> SubscriptionClosedParams {
    SubscriptionClosedParams(conversationID: "c", sessionID: kind == .session ? "root" : "", subscription: kind, reason: reason)
}

private func saved(_ entries: [LoggedItem]) -> ItemsSavedParams {
    ItemsSavedParams(conversationID: "c", sessionID: "root", subscription: .session, turnID: "t", items: entries)
}

private func itemEvent(turn: TurnID, index: Int = 0, item: Item? = nil, delta: String? = nil) -> ItemEventParams {
    ItemEventParams(conversationID: "c", sessionID: "root", subscription: .session, turnID: turn, itemIndex: index,
                    item: item, delta: delta.map { AgentItemDelta(text: $0) })
}

func textItem(_ id: ItemID, turn: TurnID, text: String, updatedAt: Int64? = nil) -> Item {
    .message(.init(id: id, updatedAt: updatedAt, turnID: turn), Message(content: [.text(TextContent(text: text))]))
}

func textOf(_ view: ViewItem?) -> String? {
    guard case .message(_, let message) = view?.item, case .text(let content) = message?.content?.first ?? nil else { return nil }
    return content?.text
}

private func logged(_ ordinal: Ordinal, id: ItemID? = nil) -> LoggedItem {
    LoggedItem(ordinal: ordinal, item: textItem(id ?? "item-\(ordinal)", turn: "t", text: "\(ordinal)"))
}
