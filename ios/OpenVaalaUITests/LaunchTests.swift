import XCTest

final class LaunchTests: XCTestCase {
    @MainActor
    func testLaunchShowsEmptyServerList() {
        // 1. 启动 App，等待服务器列表空白页显示。
        let app = XCUIApplication()
        app.launchEnvironment["OPENVAALA_SERVER_LIST_FIXTURE"] = "test.ui.launch.\(UUID())"
        app.launch()

        XCTAssertTrue(app.staticTexts["还没有服务器"].waitForExistence(timeout: 10))
        XCTAssertTrue(app.buttons["添加服务器"].isHittable)

        // 2. 将初始页面附到测试结果。
        let screenshot = XCTAttachment(screenshot: app.screenshot())
        screenshot.name = "Empty Server List"
        screenshot.lifetime = .keepAlways
        add(screenshot)
    }
}
