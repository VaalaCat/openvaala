import XCTest

final class ServerListTests: XCTestCase {
    @MainActor func testAddServersAndViewBothGroupings() {
        let app = XCUIApplication()
        app.launchEnvironment["OPENVAALA_SERVER_LIST_FIXTURE"] = "test.ui.server.library.\(UUID())"
        app.launch()
        XCTAssertTrue(app.staticTexts["还没有服务器"].waitForExistence(timeout: 10))
        attach(app, "01-empty")
        app.buttons["添加服务器"].tap()
        XCTAssertTrue(app.navigationBars["添加服务器"].waitForExistence(timeout: 5))
        attach(app, "02-add-server")
        addServer(app, name: "西区", host: "west.example.com")
        openDrawer(app)
        XCTAssertTrue(app.staticTexts["发布检查"].waitForExistence(timeout: 10))
        app.buttons["server-management"].tap()
        let addMore = app.buttons["add-server-toolbar"]
        let hittable = XCTNSPredicateExpectation(predicate: NSPredicate(format: "hittable == true"), object: addMore)
        XCTAssertEqual(XCTWaiter.wait(for: [hittable], timeout: 5), .completed)
        addMore.tap()
        addServer(app, name: "东区", host: "east.example.com")
        app.buttons["完成"].tap()
        XCTAssertTrue(app.staticTexts["同步笔记"].waitForExistence(timeout: 10))
        XCTAssertTrue(app.staticTexts["发布检查"].exists)
        XCTAssertTrue(app.buttons.containing(NSPredicate(format: "label CONTAINS %@", "运行中")).firstMatch.waitForExistence(timeout: 5))
        assertConversationRowsAreUniform(app)
        attach(app, "03-project-grouping")
        app.buttons["按时间"].tap()
        XCTAssertTrue(app.staticTexts["今天"].waitForExistence(timeout: 5))
        assertConversationRowsAreUniform(app)
        app.buttons["drawer-filter"].tap()
        let servers = app.buttons["显示服务器"]
        XCTAssertTrue(servers.waitForExistence(timeout: 5))
        servers.tap()
        XCTAssertTrue(app.buttons["东区"].waitForExistence(timeout: 5))
        let west = app.buttons["西区"]
        XCTAssertEqual(west.frame.height, app.buttons["东区"].frame.height, accuracy: 0.5)
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.94, dy: 0.87)).tap()
        attach(app, "04-time-grouping")

        app.buttons["server-management"].tap()
        let edit = app.buttons["编辑东区"]
        XCTAssertTrue(edit.waitForExistence(timeout: 5))
        edit.tap()
        let token = app.secureTextFields.firstMatch
        XCTAssertTrue(token.waitForExistence(timeout: 5))
        token.tap()
        token.typeText("offline")
        app.buttons["保存"].tap()
        XCTAssertTrue(app.staticTexts["正在重连"].waitForExistence(timeout: 5))
        let retry = app.buttons.matching(NSPredicate(format: "identifier BEGINSWITH %@", "reconnect-server-")).firstMatch
        XCTAssertTrue(retry.waitForExistence(timeout: 5))
        XCTAssertTrue(retry.isHittable)
        retry.tap()
        app.buttons["完成"].tap()
        XCTAssertTrue(app.staticTexts["同步笔记"].exists)
        XCTAssertTrue(app.buttons.containing(NSPredicate(format: "label CONTAINS %@", "运行中")).firstMatch.exists)
        XCTAssertFalse(app.buttons["edit-server-credentials"].exists)
        XCTAssertTrue(app.buttons["立即重连"].firstMatch.waitForExistence(timeout: 5))
        attach(app, "05-server-offline")
        app.staticTexts["发布检查"].tap()
        XCTAssertTrue(app.buttons["conversation-details"].waitForExistence(timeout: 5))
        XCTAssertTrue(app.staticTexts["发布报告"].waitForExistence(timeout: 5))
    }

    @MainActor func testScannerFallbackKeepsImportActionsAvailable() {
        let app = XCUIApplication()
        app.launchEnvironment["OPENVAALA_SERVER_LIST_FIXTURE"] = "test.ui.relay.scanner.\(UUID())"
        app.launch()
        app.buttons["添加服务器"].tap()
        XCTAssertTrue(app.buttons["world-scan"].waitForExistence(timeout: 5))
        app.buttons["world-scan"].tap()
        XCTAssertTrue(app.staticTexts["world-scanner-unavailable"].waitForExistence(timeout: 5))
        XCTAssertTrue(app.buttons["world-scanner-photo"].isHittable)
        XCTAssertTrue(app.buttons["world-scanner-paste"].isHittable)
        XCTAssertTrue(app.buttons["前往设置"].isHittable)
        app.navigationBars["扫描二维码"].buttons["取消"].tap()
        XCTAssertTrue(app.textFields["server-address"].isHittable)
    }

    @MainActor func testImportsWorldQRCodeFromPhoto() throws {
        guard ProcessInfo.processInfo.environment["OPENVAALA_RELAY_UI_PHOTO"] == "1" else { throw XCTSkip("需要预置无凭据二维码照片") }
        let app = XCUIApplication()
        app.launchEnvironment["OPENVAALA_SERVER_LIST_FIXTURE"] = "test.ui.relay.photo.\(UUID())"
        app.launch()
        app.buttons["添加服务器"].tap()
        XCTAssertTrue(app.buttons["world-photo"].waitForExistence(timeout: 5))
        app.buttons["world-photo"].tap()
        let photo = app.images.matching(identifier: "PXGGridLayout-Info").firstMatch
        XCTAssertTrue(photo.waitForExistence(timeout: 6))
        photo.tap()
        XCTAssertTrue(app.staticTexts["目标指纹"].waitForExistence(timeout: 8))
        XCTAssertTrue(app.secureTextFields["访问令牌"].exists)
        XCTAssertFalse(app.textFields["server-address"].exists)
    }

    @MainActor func testRealRelayImportAndCapture() throws {
        let environment = ProcessInfo.processInfo.environment
        guard let style = environment["OPENVAALA_RELAY_UI_STYLE"] else { throw XCTSkip("需要启用独立双中继验收模拟器") }
        continueAfterFailure = false
        let app = XCUIApplication()
        app.launch()
        if app.buttons["添加服务器"].firstMatch.isHittable {
            app.buttons["添加服务器"].firstMatch.tap()
        } else {
            openDrawer(app)
            app.buttons["server-management"].tap()
            app.buttons["add-server-toolbar"].tap()
        }
        XCTAssertTrue(app.navigationBars["添加服务器"].waitForExistence(timeout: 5))
        let scan = app.buttons["world-scan"]
        XCTAssertTrue(scan.waitForExistence(timeout: 5))
        attach(app, "01-add-server-\(style)")
        scan.tap()
        XCTAssertTrue(app.staticTexts["world-scanner-unavailable"].waitForExistence(timeout: 5))
        attach(app, "02-scanner-fallback-\(style)")
        app.navigationBars["扫描二维码"].buttons["取消"].tap()
        let paste = app.buttons["world-paste"]
        XCTAssertTrue(paste.waitForExistence(timeout: 5))
        XCTAssertTrue(paste.isEnabled)
        paste.tap()
        XCTAssertTrue(app.staticTexts["目标指纹"].waitForExistence(timeout: 6))
        XCTAssertFalse(app.textFields["server-address"].exists)
        let lan = app.switches["server-allow-lan"].firstMatch
        if lan.value as? String == "0" { lan.coordinate(withNormalizedOffset: CGVector(dx: 0.93, dy: 0.5)).tap() }
        attach(app, "03-world-confirm-\(style)")
        app.buttons["测试连接"].tap()
        XCTAssertTrue(app.staticTexts["连接成功"].waitForExistence(timeout: 10))
        app.buttons["保存"].tap()
        if app.navigationBars["服务器"].firstMatch.isHittable {
            app.buttons["完成"].tap()
        } else { openDrawer(app) }
        app.buttons["server-management"].tap()
        let route = app.staticTexts["world-active-route"].firstMatch
        XCTAssertTrue(route.waitForExistence(timeout: 10))
        let startingRoute = route.label
        attach(app, "04-world-connected-\(style)")
        app.buttons["完成"].tap()
        if app.buttons["close-conversation-drawer"].isHittable { app.buttons["close-conversation-drawer"].tap() }
        if app.buttons["conversation-details"].firstMatch.exists {
            let newConversation = app.buttons["new-conversation-toolbar"]
            XCTAssertTrue(newConversation.waitForExistence(timeout: 5))
            newConversation.tap()
        }
        XCTAssertTrue(app.buttons["new-directory"].waitForExistence(timeout: 5))
        let marker = style == "light" ? "检查加密中继切换" : "检查加密中继对话"
        sendMessage(marker, app: app)
        if environment["OPENVAALA_RELAY_UI_SWITCH"] == "1" {
            let timeline = app.descendants(matching: .any)["conversation-timeline"].firstMatch
            XCTAssertTrue(timeline.waitForExistence(timeout: 8))
            openDrawer(app)
            app.buttons["server-management"].tap()
            XCTAssertEqual(route.label, startingRoute)
            let coordination = FileManager.default.temporaryDirectory.appendingPathComponent("relay-ui-switch")
            try startingRoute.write(to: coordination, atomically: true, encoding: .utf8)
            let reconnecting = app.staticTexts["正在重连"].waitForExistence(timeout: 5)
            let other = startingRoute.hasSuffix("18891") ? "127.0.0.1:18892" : "127.0.0.1:18891"
            let switched = XCTNSPredicateExpectation(predicate: NSPredicate(format: "label == %@", other), object: route)
            XCTAssertEqual(XCTWaiter.wait(for: [switched], timeout: 20), .completed)
            XCTAssertTrue(reconnecting)
            print("RELAY UI transition: \(startingRoute) -> reconnecting -> \(other)")
            app.buttons["完成"].tap()
            if app.buttons["close-conversation-drawer"].isHittable { app.buttons["close-conversation-drawer"].tap() }
        }
        let reply = app.staticTexts.containing(NSPredicate(format: "label CONTAINS %@", "验收回复：\(marker)")).firstMatch
        XCTAssertTrue(reply.waitForExistence(timeout: 30))
        let timeline = app.descendants(matching: .any)["conversation-timeline"].firstMatch
        XCTAssertEqual(timeline.staticTexts.matching(NSPredicate(format: "label == %@", marker)).count, 1)
        attach(app, "05-world-conversation-\(style)")
        if environment["OPENVAALA_RELAY_UI_SWITCH"] == "1" {
            sendMessage("重连后第二条消息", app: app)
            XCTAssertTrue(app.staticTexts.containing(NSPredicate(format: "label CONTAINS %@", "验收回复：重连后第二条消息")).firstMatch.waitForExistence(timeout: 12))
        }
    }

    @MainActor private func sendMessage(_ text: String, app: XCUIApplication) {
        let composer = app.descendants(matching: .any)["composer-text"].firstMatch
        XCTAssertTrue(composer.waitForExistence(timeout: 10))
        composer.tap()
        composer.typeText(text)
        let send = app.buttons["发送"]
        let enabled = XCTNSPredicateExpectation(predicate: NSPredicate(format: "enabled == true"), object: send)
        XCTAssertEqual(XCTWaiter.wait(for: [enabled], timeout: 10), .completed)
        send.tap()
    }

    @MainActor private func assertConversationRowsAreUniform(_ app: XCUIApplication) {
        let rows = app.buttons.matching(NSPredicate(format: "identifier BEGINSWITH %@", "drawer-conversation-"))
        let visible = rows.allElementsBoundByIndex.filter(\.isHittable)
        XCTAssertGreaterThan(visible.count, 1)
        for row in visible { XCTAssertEqual(row.frame.height, 44, accuracy: 0.5) }
    }

    @MainActor func testDevelopmentRuntimeMenuHeight() throws {
        guard let capture = ProcessInfo.processInfo.environment["OPENVAALA_MENU_HEIGHT_CAPTURE"] else {
            throw XCTSkip("需要已连接开发 Runtime 的审核模拟器")
        }
        continueAfterFailure = false
        let app = XCUIApplication()
        app.launch()
        openDrawer(app)
        let rows = app.buttons.matching(NSPredicate(format: "identifier BEGINSWITH %@", "drawer-conversation-"))
        XCTAssertTrue(rows.firstMatch.waitForExistence(timeout: 15))

        for (mode, key) in [("按项目", "projects"), ("按时间", "time")] {
            app.buttons[mode].tap()
            let visible = rows.allElementsBoundByIndex.filter { $0.isHittable && !$0.frame.isEmpty }
            XCTAssertGreaterThan(visible.count, 1)
            print("MENU_HEIGHT \(capture) \(key): \(visible.map { $0.frame.height })")
            for row in visible { XCTAssertEqual(row.frame.height, 44, accuracy: 0.5) }
            attach(app, "\(capture)-\(key)")
        }
        let filter = app.buttons["drawer-filter"]
        filter.tap()
        XCTAssertTrue(app.buttons["已归档"].waitForExistence(timeout: 5))
        let options = ["本地", "World", "全部", "已归档"].map { app.buttons[$0].firstMatch.frame }
        print("MENU_HEIGHT \(capture) filter: \(options.map(\.height)), center y: \(options.map(\.midY))")
        for (previous, next) in zip(options, options.dropFirst()) {
            XCTAssertEqual(previous.height, next.height, accuracy: 0.5)
            XCTAssertEqual(next.midY - previous.midY, previous.height, accuracy: 0.5)
        }
        attach(app, "\(capture)-filter")
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.94, dy: 0.87)).tap()
        rows.firstMatch.press(forDuration: 0.7)
        XCTAssertTrue(app.buttons["重命名对话"].waitForExistence(timeout: 5))
        print("MENU_HEIGHT \(capture) conversation: \(["重命名对话", "分叉对话", "归档", "删除对话"].map { app.buttons[$0].firstMatch.frame.height })")
        attach(app, "\(capture)-conversation")
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.94, dy: 0.87)).tap()

        let readingSettings = app.buttons["global-settings"]
        XCTAssertTrue(readingSettings.isHittable)
        readingSettings.tap()
        let bodyFont = app.descendants(matching: .any)["body-font"].firstMatch
        let headingFont = app.descendants(matching: .any)["heading-font"].firstMatch
        XCTAssertTrue(headingFont.waitForExistence(timeout: 5))
        print("MENU_HEIGHT \(capture) reading: \([bodyFont.frame.height, headingFont.frame.height])")
        attach(app, "\(capture)-reading")
        bodyFont.tap()
        let notoSerif = app.buttons.containing(NSPredicate(format: "label CONTAINS %@", "Noto Serif")).firstMatch
        XCTAssertTrue(notoSerif.waitForExistence(timeout: 5))
        print("MENU_HEIGHT \(capture) font-menu: \(["系统", "Noto Serif", "JetBrains Mono"].map { app.buttons.containing(NSPredicate(format: "label CONTAINS %@", $0)).firstMatch.frame.height })")
        attach(app, "\(capture)-font-menu")
        let done = app.buttons["完成"]
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.93, dy: 0.87)).tap()
        done.tap()
        app.buttons["按项目"].tap()
        let project = app.buttons.matching(NSPredicate(format: "identifier BEGINSWITH %@", "drawer-project-")).firstMatch
        XCTAssertTrue(project.waitForExistence(timeout: 5))
        project.press(forDuration: 0.7)
        XCTAssertTrue(app.buttons["重命名项目"].waitForExistence(timeout: 5))
        attach(app, "\(capture)-project-menu")
        app.coordinate(withNormalizedOffset: CGVector(dx: 0.94, dy: 0.87)).tap()
        app.buttons["关闭对话列表"].tap()

        let attachment = app.buttons["添加附件"]
        XCTAssertTrue(attachment.waitForExistence(timeout: 8))
        attachment.tap()
        XCTAssertTrue(app.buttons["照片"].waitForExistence(timeout: 5))
        XCTAssertEqual(app.buttons["照片"].frame.height, app.buttons["文件"].frame.height, accuracy: 0.5)
        attach(app, "\(capture)-attachments")
    }

    @MainActor private func addServer(_ app: XCUIApplication, name: String, host: String) {
        XCTAssertTrue(app.navigationBars["添加服务器"].waitForExistence(timeout: 5))
        let nameField = app.textFields["显示名称（可选）"]
        XCTAssertTrue(nameField.waitForExistence(timeout: 5))
        nameField.coordinate(withNormalizedOffset: CGVector(dx: 0.12, dy: 0.5)).tap()
        nameField.typeText(name)
        let address = app.textFields["server-address"]
        address.tap()
        address.typeText("wss://\(host)")
        let token = app.secureTextFields.firstMatch
        token.tap()
        token.typeText("fixture")
        app.buttons["保存"].tap()
    }

    @MainActor private func attach(_ app: XCUIApplication, _ name: String) {
        let screenshot = XCTAttachment(screenshot: app.screenshot())
        screenshot.name = name
        screenshot.lifetime = .keepAlways
        add(screenshot)
    }
}
