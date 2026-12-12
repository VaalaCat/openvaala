import XCTest

final class ConversationPageTests: XCTestCase {
    @MainActor func testExpandedProcessDoesNotOverlapFinalReply() {
        continueAfterFailure = false
        let app = XCUIApplication()
        app.launchEnvironment["OPENVAALA_SERVER_LIST_FIXTURE"] = "test.ui.overlap.\(UUID())"
        app.launch()
        addServer(app, address: "wss://west.example.com", token: "fixture")
        openDrawer(app)
        let row = app.staticTexts["发布检查"]
        XCTAssertTrue(row.waitForExistence(timeout: 10))
        row.tap()
        let reply = app.staticTexts["发布报告"]
        XCTAssertTrue(reply.waitForExistence(timeout: 8))
        app.buttons["process-group"].firstMatch.tap()
        let lastTool = app.buttons["tool-card-read_file"].firstMatch
        XCTAssertTrue(lastTool.waitForExistence(timeout: 6))
        XCTAssertLessThanOrEqual(lastTool.frame.maxY, reply.frame.minY)
    }

    @MainActor func testChildSessionEdgeSwipeReturnsWithoutOpeningDrawer() {
        continueAfterFailure = false
        let app = XCUIApplication()
        app.launchEnvironment["OPENVAALA_SERVER_LIST_FIXTURE"] = "test.ui.session.back.\(UUID())"
        app.launch()
        addServer(app, address: "wss://sessions.example.com", token: "fixture")
        openDrawer(app)
        let row = app.staticTexts["同步笔记"]
        XCTAssertTrue(row.waitForExistence(timeout: 8))
        row.tap()
        let switcher = app.buttons["session-switcher"]
        XCTAssertTrue(switcher.waitForExistence(timeout: 8))
        switcher.tap()
        app.staticTexts["检查分支"].tap()
        XCTAssertTrue(app.staticTexts["这是子会话的回复"].waitForExistence(timeout: 8))
        XCTAssertFalse(app.buttons["conversation-drawer"].isHittable)
        let left = app.coordinate(withNormalizedOffset: CGVector(dx: 0.003, dy: 0.45))
        left.press(forDuration: 0.02, thenDragTo: app.coordinate(withNormalizedOffset: CGVector(dx: 0.78, dy: 0.45)),
                   withVelocity: .fast, thenHoldForDuration: 0)
        XCTAssertTrue(switcher.waitForExistence(timeout: 8))
        XCTAssertFalse(app.textFields["conversation-search"].isHittable)
    }

    @MainActor func testMarkdownReference() throws {
        let app = launchTimelineFixture()
        app.staticTexts["Markdown 样例"].tap()
        XCTAssertTrue(app.staticTexts["Release checks"].waitForExistence(timeout: 8))
        XCTAssertTrue(app.staticTexts["Read the release guide"].exists || app.links["Read the release guide"].exists)
        let code = app.staticTexts["complete-code"]
        let copy = app.buttons["复制代码块"]
        XCTAssertTrue(copy.isHittable)
        XCTAssertLessThanOrEqual(copy.frame.maxY, code.frame.minY)
        XCTAssertGreaterThan(code.frame.minX, 16)
        attach(app, "markdown-ios-new3")
    }

    @MainActor func testReadingFontsAreIndependentAndPersist() {
        continueAfterFailure = false
        let app = launchTimelineFixture()
        let settings = app.buttons["global-settings"]
        XCTAssertTrue(settings.waitForExistence(timeout: 5))
        settings.tap()
        XCTAssertTrue(app.navigationBars["设置"].waitForExistence(timeout: 5))
        let body = app.descendants(matching: .any)["body-font"].firstMatch
        let heading = app.descendants(matching: .any)["heading-font"].firstMatch
        XCTAssertTrue(body.waitForExistence(timeout: 5))
        XCTAssertTrue(body.label.contains("系统") || body.value as? String == "系统")
        XCTAssertTrue(heading.label.contains("系统") || heading.value as? String == "系统")
        body.tap()
        app.buttons.containing(NSPredicate(format: "label CONTAINS %@", "Noto Serif")).firstMatch.tap()
        heading.tap()
        app.buttons.containing(NSPredicate(format: "label CONTAINS %@", "JetBrains Mono")).firstMatch.tap()
        app.buttons["完成"].tap()
        app.staticTexts["Markdown 样例"].tap()
        XCTAssertTrue(app.staticTexts["Release checks"].waitForExistence(timeout: 6))
        attach(app, "markdown-ios-custom-fonts")
        app.terminate()
        app.launch()
        XCTAssertTrue(app.staticTexts["Release checks"].waitForExistence(timeout: 8))
        openDrawer(app)
        app.buttons["global-settings"].tap()
        XCTAssertTrue(body.waitForExistence(timeout: 5))
        XCTAssertTrue(body.label.contains("Noto Serif") || body.value as? String == "Noto Serif")
        XCTAssertTrue(heading.label.contains("JetBrains Mono") || heading.value as? String == "JetBrains Mono")
    }

    @MainActor func testTimelineStreamingProfile() {
        let app = launchTimelineFixture(streamingProfile: true)
        app.staticTexts["2000 条记录"].tap()
        XCTAssertTrue(app.staticTexts["Stream benchmark complete"].waitForExistence(timeout: 16))
    }

    @MainActor func testTimelineStress() throws {
        guard ProcessInfo.processInfo.environment["OPENVAALA_TIMELINE_BENCHMARK"] == "1" else { throw XCTSkip("手动运行长历史测量") }
        let app = launchTimelineFixture()
        let options = XCTMeasureOptions(); options.iterationCount = 1
        measure(metrics: [XCTMemoryMetric(application: app), XCTOSSignpostMetric.scrollDecelerationMetric], options: options) {
            let started = Date.now
            app.staticTexts["2000 条记录"].tap()
            XCTAssertTrue(app.staticTexts["Release record 2000"].waitForExistence(timeout: 15))
            print("TIMELINE_OPEN_MS=\(Int(Date.now.timeIntervalSince(started) * 1_000))")
            let timeline = app.descendants(matching: .any).matching(identifier: "conversation-timeline").firstMatch
            let origin = timeline.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.22))
            let end = timeline.coordinate(withNormalizedOffset: CGVector(dx: 0.5, dy: 0.84))
            for _ in 0..<18 { origin.press(forDuration: 0.02, thenDragTo: end, withVelocity: .fast, thenHoldForDuration: 0) }
            XCTAssertTrue(app.buttons["跳到最新消息"].exists)
            attach(app, "timeline-stress")
            openDrawer(app)
        }
    }

    @MainActor private func launchTimelineFixture(streamingProfile: Bool = false) -> XCUIApplication {
        let app = XCUIApplication()
        if streamingProfile { app.launchEnvironment["OPENVAALA_STREAM_PROFILE"] = "1" }
        app.launchEnvironment["OPENVAALA_SERVER_LIST_FIXTURE"] = "test.ui.timeline.\(UUID())"
        app.launch()
        addServer(app, address: "wss://timeline.example.com", token: "fixture")
        openDrawer(app)
        XCTAssertTrue(app.staticTexts["2000 条记录"].waitForExistence(timeout: 8))
        return app
    }

    @MainActor func testRootSessionShowsMarkdownAndKeepsReadingPositionDuringStreaming() throws {
        let app = XCUIApplication()
        app.launchEnvironment["OPENVAALA_SERVER_LIST_FIXTURE"] = "test.ui.conversation.\(UUID())"
        app.launch()
        addServer(app, address: "wss://west.example.com", token: "fixture")
        openDrawer(app)
        let row = app.staticTexts["发布检查"]
        XCTAssertTrue(row.waitForExistence(timeout: 10))
        row.tap()

        let heading = app.staticTexts["发布报告"]
        XCTAssertTrue(heading.waitForExistence(timeout: 8))
        XCTAssertTrue(app.staticTexts["配置检查通过"].exists)
        XCTAssertTrue(app.staticTexts["smoke"].exists)
        XCTAssertTrue(app.buttons["process-group"].firstMatch.exists)
        XCTAssertFalse(app.staticTexts["检查条目、结果和验证脚本。"].exists)
        attach(app, "01-history")

        let openCode = app.staticTexts["streaming-code"]
        XCTAssertTrue(openCode.waitForExistence(timeout: 10))
        XCTAssertTrue(openCode.label.contains("let result"))
        XCTAssertFalse(app.staticTexts["complete-code"].exists)
        attach(app, "02-streaming")

        let timeline = app.descendants(matching: .any).matching(identifier: "conversation-timeline").firstMatch
        timeline.swipeDown()
        let latest = app.buttons["跳到最新消息"]
        XCTAssertTrue(latest.waitForExistence(timeout: 5))
        XCTAssertFalse(openCode.isHittable)
        XCTAssertFalse(latest.waitForNonExistence(timeout: 13))
        latest.tap()
        let completeCode = app.staticTexts.containing(NSPredicate(format: "label CONTAINS %@", "print(result)")).firstMatch
        XCTAssertTrue(completeCode.waitForExistence(timeout: 6))
        XCTAssertTrue(completeCode.label.contains("print(result)"))
        XCTAssertTrue(app.buttons["复制代码块"].exists)
        XCTAssertTrue(app.staticTexts["流式回复完整。"].exists)
        XCTAssertTrue(app.descendants(matching: .any).matching(identifier: "turn-footer").firstMatch.exists)
        attach(app, "03-highlighted")
        app.staticTexts["流式回复完整。"].press(forDuration: 0.8)
        XCTAssertTrue(app.buttons["复制代码"].waitForExistence(timeout: 4))
        app.buttons["复制原文"].tap()

        let older = app.staticTexts.containing(NSPredicate(format: "label BEGINSWITH %@", "早期记录 ")).firstMatch
        for _ in 0..<16 where !older.isHittable { timeline.swipeDown(velocity: .fast) }
        XCTAssertTrue(older.isHittable)
        attach(app, "04-earlier-page")
    }

    @MainActor func testConnectToSeededServe() throws {
        let environment = ProcessInfo.processInfo.environment
        let file = FileManager.default.temporaryDirectory.appending(path: "openvaala-ios-smoke.json")
        let config = (try? Data(contentsOf: file)).flatMap { try? JSONDecoder().decode(SmokeConfig.self, from: $0) }
        guard let address = environment["OPENVAALA_SMOKE_ADDRESS"] ?? config?.address,
              let token = environment["OPENVAALA_SMOKE_TOKEN"] ?? config?.token else {
            throw XCTSkip("需要临时 serve 的地址与令牌")
        }
        let app = XCUIApplication()
        app.launch()
        addServer(app, address: address, token: token, local: true)
        openDrawer(app)
        let row = app.staticTexts["iOS 原生对话冒烟"]
        XCTAssertTrue(row.waitForExistence(timeout: 15))
        row.tap()
        XCTAssertTrue(app.staticTexts["真实服务已回复"].waitForExistence(timeout: 15))
        attach(app, "05-real-serve")

        openDrawer(app)
        app.buttons["server-management"].tap()
        app.buttons["编辑127.0.0.1"].tap()
        app.buttons["删除服务器"].tap()
        app.buttons["确认删除"].tap()
        app.buttons["完成"].tap()
        XCTAssertTrue(app.staticTexts["还没有服务器"].waitForExistence(timeout: 5))
    }

    @MainActor private func attach(_ app: XCUIApplication, _ name: String) {
        let screenshot = XCTAttachment(screenshot: app.screenshot())
        screenshot.name = name
        screenshot.lifetime = .keepAlways
        add(screenshot)
    }

    private struct SmokeConfig: Decodable { let address: String; let token: String }
}

@MainActor func addServer(_ app: XCUIApplication, address: String, token: String, local: Bool = false) {
    let add = app.buttons["添加服务器"]
    XCTAssertTrue(add.waitForExistence(timeout: 10))
    add.tap()
    if local {
        let toggle = app.switches["允许局域网明文连接"].firstMatch
        XCTAssertTrue(toggle.waitForExistence(timeout: 5))
        toggle.coordinate(withNormalizedOffset: CGVector(dx: 0.94, dy: 0.5)).tap()
        XCTAssertEqual(toggle.value as? String, "1")
    }
    let url = app.textFields["server-address"]
    url.tap()
    url.typeText(address)
    let credential = app.secureTextFields.firstMatch
    credential.tap()
    credential.typeText(token)
    app.buttons["保存"].tap()
}

// 巡览只在给出两台临时 serve 的连接信息时运行。
final class AcceptanceTourTests: XCTestCase {
    @MainActor func testAcceptanceTour() throws {
        let env = ProcessInfo.processInfo.environment
        continueAfterFailure = false
        if env["OPENVAALA_TOUR_SUPPLEMENT"] == "1" {
            captureFixtureDetails()
            return
        }
        guard let west = env["OPENVAALA_TOUR_WEST"], let westToken = env["OPENVAALA_TOUR_WEST_TOKEN"],
              let east = env["OPENVAALA_TOUR_EAST"], let eastToken = env["OPENVAALA_TOUR_EAST_TOKEN"] else {
            throw XCTSkip("需要两台临时 serve")
        }
        let app = XCUIApplication()
        // 浅色和深色截图都使用系统字体，不沿用模拟器上保存的阅读设置。
        app.launchArguments += ["-appearance.bodyFont", "system", "-appearance.headingFont", "system"]
        app.launch()
        let isDark = env["OPENVAALA_TOUR_DARK"] == "1"
        if !isDark, app.staticTexts["还没有服务器"].waitForExistence(timeout: 3) {
            shot(app, "tour-01-empty")
            app.buttons["添加服务器"].tap()
            XCTAssertTrue(app.textFields["server-address"].waitForExistence(timeout: 6))
            shot(app, "tour-02-add-server")
            connect(app, address: west, token: westToken, title: "西区")
            openDrawer(app)
            XCTAssertTrue(app.staticTexts["发布检查报告"].waitForExistence(timeout: 12))
            app.buttons["server-management"].tap()
            app.buttons["add-server-toolbar"].tap()
            connect(app, address: east, token: eastToken, title: "东区")
            app.buttons["完成"].tap()
        }
        openDrawer(app)
        XCTAssertTrue(app.staticTexts["发布检查报告"].waitForExistence(timeout: 12))
        XCTAssertTrue(app.staticTexts["运行中监控"].waitForExistence(timeout: 10))
        shot(app, isDark ? "tour-22-dark-list" : "tour-03-projects")
        if !isDark {
            app.buttons["按时间"].tap()
            XCTAssertTrue(app.staticTexts["今天"].waitForExistence(timeout: 5))
            shot(app, "tour-04-time")
            let search = app.textFields["conversation-search"]
            if !search.isHittable { app.swipeDown() }
            XCTAssertTrue(search.waitForExistence(timeout: 5))
            search.tap(); search.typeText("同步")
            XCTAssertTrue(app.staticTexts["同步笔记"].waitForExistence(timeout: 8))
            XCTAssertTrue(app.staticTexts["发布检查报告"].waitForNonExistence(timeout: 5))
            shot(app, "tour-06-search")
            app.buttons["清空搜索"].tap()
            XCTAssertTrue(app.staticTexts["发布检查报告"].waitForExistence(timeout: 8))
        }
        app.staticTexts["发布检查报告"].tap()
        let report = app.staticTexts["配置检查通过"].firstMatch
        XCTAssertTrue(report.waitForExistence(timeout: 10))
        shot(app, isDark ? "tour-23-dark-conversation" : "tour-07-history")
        if !isDark {
            report.press(forDuration: 0.8)
            XCTAssertTrue(app.buttons["复制原文"].waitForExistence(timeout: 6))
            shot(app, "tour-12-copy")
            app.buttons["复制原文"].tap()
            app.terminate()
            app.launch()
        }
        if !isDark {
            openDrawer(app)
            app.buttons["global-settings"].tap()
            app.buttons["body-font"].tap()
            XCTAssertTrue(app.buttons.containing(NSPredicate(format: "label CONTAINS %@", "Noto Serif")).firstMatch.waitForExistence(timeout: 5))
            shot(app, "tour-21-reading")
            XCTAssertTrue(app.buttons["系统"].isHittable)
            app.buttons["系统"].tap()
            app.buttons["完成"].tap()
            app.buttons["关闭对话列表"].tap()
        }
        app.buttons["new-conversation-toolbar"].tap()
        XCTAssertTrue(app.buttons["new-agent"].waitForExistence(timeout: 10))
        shot(app, isDark ? "tour-24-dark-new" : "tour-17-new")
        if isDark { return }
        app.buttons["new-directory"].tap()
        XCTAssertTrue(app.buttons["directory-confirm"].waitForExistence(timeout: 7))
        shot(app, "tour-18-directories")
        if app.buttons["取消"].exists { app.buttons["取消"].tap() }
        else { app.buttons["Cancel"].tap() }
        let serverPicker = app.buttons["new-server"]
        serverPicker.tap(); app.buttons["西区"].tap()
        XCTAssertTrue(app.buttons["new-agent"].waitForExistence(timeout: 8))
        app.buttons["new-agent"].tap(); app.buttons["ios-fixture-acp"].tap()
        app.buttons["first-model-controls"].tap()
        XCTAssertTrue(app.buttons["new-option-workflow"].waitForExistence(timeout: 10))
        shot(app, "tour-19-acp")
        app.buttons["完成"].tap()
        let input = app.textFields["composer-text"]
        input.tap(); input.typeText("Summarize the release checks.")
        app.buttons["发送"].tap()
        XCTAssertTrue(app.staticTexts["OK"].waitForExistence(timeout: 15))
        shot(app, "tour-20-created")
    }

    @MainActor private func captureFixtureDetails() {
        let app = XCUIApplication()
        app.launchEnvironment["OPENVAALA_SERVER_LIST_FIXTURE"] = "test.ui.tour.\(UUID())"
        app.launch()
        addServer(app, address: "wss://composer-\(UUID().uuidString.lowercased()).example.com", token: "fixture")
        openDrawer(app)
        let conversation = app.staticTexts["输入测试"]
        XCTAssertTrue(conversation.waitForExistence(timeout: 8))
        conversation.tap()
        XCTAssertTrue(app.buttons["中断本轮"].waitForExistence(timeout: 6))
        let editor = app.textFields["composer-text"]
        editor.tap(); editor.typeText("Recheck staging before release")
        app.buttons["发送选项"].tap(); app.buttons["排队等待"].tap()
        let action = app.buttons["待处理项操作"]
        expandPendingInputs(app)
        XCTAssertTrue(action.waitForExistence(timeout: 6))
        action.tap(); app.buttons["撤回"].tap()
        XCTAssertTrue(app.buttons["确认撤回"].waitForExistence(timeout: 6))
        shot(app, "tour-16-withdraw")
        app.buttons["确认撤回"].tap()
        app.terminate()

        app.launchEnvironment["OPENVAALA_SERVER_LIST_FIXTURE"] = "test.ui.tour.tools.\(UUID())"
        app.launch()
        addServer(app, address: "wss://tools.example.com", token: "fixture")
        openDrawer(app)
        let files = app.staticTexts["文件与补丁"].firstMatch
        XCTAssertTrue(files.waitForExistence(timeout: 8))
        files.tap()
        let timeline = app.descendants(matching: .any).matching(identifier: "conversation-timeline").firstMatch
        let process = app.buttons["process-group"].firstMatch
        XCTAssertTrue(process.waitForExistence(timeout: 6))
        process.tap()
        for (name, capture) in [("read_file", "tour-09b-read-file"), ("grep", "tour-09d-search-tool")] {
            let card = app.buttons["tool-card-\(name)"].firstMatch
            for _ in 0..<4 where !card.isHittable {
                if card.exists, card.frame.midY > timeline.frame.midY { timeline.swipeUp() }
                else { timeline.swipeDown() }
            }
            XCTAssertTrue(card.isHittable)
            card.tap()
            shot(app, capture)
            if card.isHittable { card.tap() }
        }
    }

    @MainActor private func connect(_ app: XCUIApplication, address: String, token: String, title: String) {
        let name = app.textFields["显示名称（可选）"]
        XCTAssertTrue(name.waitForExistence(timeout: 5))
        name.tap(); name.typeText(title)
        let toggle = app.switches["允许局域网明文连接"].firstMatch
        toggle.coordinate(withNormalizedOffset: CGVector(dx: 0.94, dy: 0.5)).tap()
        let url = app.textFields["server-address"]
        url.tap(); url.typeText(address)
        let credential = app.secureTextFields.firstMatch
        credential.tap(); credential.typeText(token)
        app.buttons["保存"].tap()
    }

    @MainActor private func shot(_ app: XCUIApplication, _ name: String) {
        let screenshot = XCTAttachment(screenshot: app.screenshot())
        screenshot.name = name; screenshot.lifetime = .keepAlways; add(screenshot)
    }
}

@MainActor func openDrawer(_ app: XCUIApplication) {
    let search = app.textFields["conversation-search"]
    if search.isHittable { return }
    let button = app.buttons["conversation-drawer"]
    XCTAssertTrue(button.waitForExistence(timeout: 8))
    button.tap()
    XCTAssertTrue(search.waitForExistence(timeout: 5))
}

final class StageTwoConversationTests: XCTestCase {
    @MainActor func testConversationSettingsContextTableCommandsAndRewind() {
        let app = launchParity()
        let title = app.staticTexts["发布前检查"]
        XCTAssertTrue(title.waitForExistence(timeout: 8))
        capture(app, "02-drawer-projects-filter-light")
        title.tap()
        let user = app.staticTexts["请核对这次的发布清单。"]
        XCTAssertTrue(user.waitForExistence(timeout: 8))
        XCTAssertTrue(app.buttons["load-earlier"].isHittable)
        capture(app, "01-conversation-top-light")
        XCTAssertTrue(app.buttons["附带材料"].exists || app.staticTexts["附带材料"].exists)
        XCTAssertTrue(app.staticTexts["docs/release-checks.md"].exists)
        XCTAssertTrue(app.buttons["核对测试结果"].exists)
        capture(app, "11-agent-message-and-ref-light")

        let table = app.buttons["markdown-table-expand"].firstMatch
        XCTAssertTrue(table.waitForExistence(timeout: 6))
        XCTAssertTrue(app.buttons["markdown-table-actions"].firstMatch.isHittable)
        table.tap()
        XCTAssertTrue(app.navigationBars["表格"].waitForExistence(timeout: 8))
        capture(app, "09-table-fullscreen-light")
        app.buttons["完成"].tap()
        XCTAssertTrue(app.navigationBars["表格"].waitForNonExistence(timeout: 6))

        app.buttons["conversation-details"].tap()
        XCTAssertTrue(app.navigationBars["对话设置"].waitForExistence(timeout: 6))
        let settings = app.buttons["settings-directory"]
        XCTAssertTrue(settings.waitForExistence(timeout: 6))
        capture(app, "06-conversation-settings-sheet-light")
        let executor = app.buttons["settings-executor"]
        executor.tap()
        app.buttons["staging"].tap()
        XCTAssertTrue(app.staticTexts["/srv/staging"].waitForExistence(timeout: 8))
        executor.tap()
        app.buttons["local"].tap()
        XCTAssertTrue(app.buttons["settings-directory"].label.contains("/workspace/release"))
        app.buttons["MCP"].tap()
        XCTAssertTrue(app.staticTexts["服务器未响应"].waitForExistence(timeout: 8))
        app.buttons["技能"].tap()
        XCTAssertTrue(app.staticTexts["review-release"].waitForExistence(timeout: 8))
        app.buttons["完成"].tap()

        app.buttons["session-context"].tap()
        XCTAssertTrue(app.staticTexts["最近一次请求"].waitForExistence(timeout: 8))
        capture(app, "08-context-compact-light")
        let compact = app.buttons["compact-context"]
        XCTAssertTrue(compact.isEnabled)
        compact.tap()
        XCTAssertTrue(app.buttons.containing(NSPredicate(format: "label CONTAINS %@", "已请求压缩")).firstMatch.waitForExistence(timeout: 5))
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.93, dy: 0.15)).tap()
        XCTAssertTrue(compact.waitForNonExistence(timeout: 6))

        let composer = app.textFields["composer-text"]
        composer.tap()
        let keyboardTour = app.buttons["Continue"]
        if keyboardTour.waitForExistence(timeout: 1) { keyboardTour.tap() }
        composer.typeText("/")
        let command = app.buttons.containing(.staticText, identifier: "/review-release").firstMatch
        XCTAssertTrue(command.waitForExistence(timeout: 8))
        capture(app, "10-slash-commands-light")
        command.tap()
        XCTAssertEqual(composer.value as? String, "/review-release ")
        app.buttons["session-switcher"].tap()
        XCTAssertTrue(app.navigationBars["工作区"].waitForExistence(timeout: 6))
        let child = app.buttons["session-tree-parity-worker"]
        XCTAssertTrue(child.waitForExistence(timeout: 6))
        child.tap()
        XCTAssertTrue(app.staticTexts["已核对所有测试结果。"].waitForExistence(timeout: 8))
        XCTAssertTrue(app.buttons["session-model-controls"].isHittable)
        XCTAssertFalse(composer.isHittable)
        XCTAssertFalse(app.buttons["发送"].isHittable)
        capture(app, "07-subsession-controls-light")
        app.navigationBars.buttons.firstMatch.tap()
        XCTAssertTrue(user.waitForExistence(timeout: 8))
        user.press(forDuration: 0.8)
        app.buttons["从这里重来"].tap()
        XCTAssertTrue(app.staticTexts["从这里重来"].waitForExistence(timeout: 6))
        XCTAssertEqual(composer.value as? String, "请核对这次的发布清单。")
        capture(app, "04-fork-draft-light")
        app.buttons["发送"].tap()
        XCTAssertTrue(app.staticTexts["已收到分叉后的首条消息。"].waitForExistence(timeout: 8))
        XCTAssertTrue(app.buttons["fork-origin-link"].firstMatch.isHittable)
    }

    @MainActor func testArchiveRenameDeleteAndExternalImport() {
        let app = launchParity()
        let notes = app.staticTexts["部署记录"]
        XCTAssertTrue(notes.waitForExistence(timeout: 6))
        notes.press(forDuration: 0.8)
        app.buttons["重命名对话"].tap()
        let title = app.alerts.firstMatch.textFields.firstMatch
        XCTAssertTrue(title.waitForExistence(timeout: 6))
        title.tap()
        title.typeText(String(repeating: XCUIKeyboardKey.delete.rawValue, count: 4) + "Deploy Notes")
        app.alerts.firstMatch.buttons["确认"].tap()
        let renamed = app.staticTexts["Deploy Notes"]
        XCTAssertTrue(renamed.waitForExistence(timeout: 6))
        renamed.press(forDuration: 0.8)
        app.buttons["归档"].tap()
        XCTAssertTrue(renamed.waitForNonExistence(timeout: 6))
        app.buttons["drawer-filter"].tap()
        app.buttons["已归档"].tap()
        XCTAssertTrue(app.staticTexts["上周发布归档"].waitForExistence(timeout: 6))
        XCTAssertTrue(renamed.exists)
        capture(app, "03-archived-sheet-light")
        let archived = app.buttons["archived-conversation-notes"]
        archived.press(forDuration: 0.8)
        app.buttons["取消归档"].tap()
        XCTAssertTrue(archived.waitForNonExistence(timeout: 6))
        app.buttons["完成"].tap()
        XCTAssertTrue(renamed.waitForExistence(timeout: 6))
        renamed.tap()
        XCTAssertTrue(app.staticTexts["已加载会话历史。"].waitForExistence(timeout: 8))
        openDrawer(app)
        let drawerRow = app.buttons["drawer-conversation-notes"]
        drawerRow.press(forDuration: 0.8)
        app.buttons["删除对话"].tap()
        app.alerts.firstMatch.buttons["取消"].tap()
        XCTAssertTrue(drawerRow.exists)
        drawerRow.press(forDuration: 0.8)
        app.buttons["删除对话"].tap()
        app.alerts.firstMatch.buttons["确认删除"].tap()
        XCTAssertTrue(app.staticTexts["OpenVaala"].waitForExistence(timeout: 8))
        app.buttons["new-agent"].tap()
        app.buttons["studio"].tap()
        app.buttons["import-external-session"].tap()
        let external = app.staticTexts["构建结果复核"]
        XCTAssertTrue(external.waitForExistence(timeout: 8))
        external.tap()
        XCTAssertTrue(app.staticTexts["复核这次构建的验收结果。"].waitForExistence(timeout: 6))
        capture(app, "05-import-session-sheet-light")
        app.buttons["导入"].tap()
        XCTAssertTrue(app.staticTexts["已加载会话历史。"].waitForExistence(timeout: 8))
    }

    @MainActor func testToolDetailsShowExecutorPatchAndAgentUsage() {
        let app = launchParity()
        let tools = app.staticTexts["发布工具详情"]
        XCTAssertTrue(tools.waitForExistence(timeout: 6))
        tools.tap()
        let process = app.buttons["process-group"].firstMatch
        XCTAssertTrue(process.waitForExistence(timeout: 6))
        process.tap()
        let edit = app.buttons["tool-card-edit_file"]
        XCTAssertTrue(edit.label.contains("@staging"))
        edit.tap()
        XCTAssertTrue(app.staticTexts["+Ready"].exists)
        XCTAssertTrue(app.buttons["tool-card-apply_patch"].label.contains("checks.txt +1 −0"))
        app.buttons["tool-card-list_agents"].tap()
        XCTAssertTrue(app.staticTexts["窗口 128K"].waitForExistence(timeout: 6))
        capture(app, "12-tool-details-v2-light")
        let workerLink = app.buttons.matching(NSPredicate(format: "label CONTAINS %@", "核对测试结果")).firstMatch
        XCTAssertTrue(workerLink.isHittable)
        workerLink.tap()
        XCTAssertTrue(app.staticTexts["已核对所有测试结果。"].waitForExistence(timeout: 8))
    }

    @MainActor private func launchParity() -> XCUIApplication {
        continueAfterFailure = false
        let app = XCUIApplication()
        app.launchEnvironment["OPENVAALA_SERVER_LIST_FIXTURE"] = "test.ui.stage2.\(UUID())"
        if ProcessInfo.processInfo.environment["OPENVAALA_STAGE_TWO_DARK"] == "1" {
            app.launchEnvironment["OPENVAALA_STAGE_TWO_DARK"] = "1"
        }
        app.launch()
        app.buttons["添加服务器"].tap()
        let name = app.textFields["显示名称（可选）"]
        XCTAssertTrue(name.waitForExistence(timeout: 8))
        name.coordinate(withNormalizedOffset: CGVector(dx: 0.12, dy: 0.5)).tap()
        name.typeText("开发 Runtime")
        let address = app.textFields["server-address"]
        address.tap(); address.typeText("wss://parity-\(UUID().uuidString.prefix(8).lowercased()).example.com")
        let token = app.secureTextFields.firstMatch
        token.tap(); token.typeText("fixture")
        app.buttons["保存"].tap()
        openDrawer(app)
        return app
    }

    @MainActor private func capture(_ app: XCUIApplication, _ name: String) {
        let shot = XCTAttachment(screenshot: app.screenshot())
        shot.name = name
        shot.lifetime = .keepAlways
        add(shot)
    }
}
