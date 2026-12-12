import RuntimeClient
import SwiftUI

@main
struct OpenVaalaApp: App {
    @Environment(\.scenePhase) private var scenePhase
    @AppStorage("appearance.mode") private var appearanceMode = AppearanceMode.system
    @State private var library: ServerLibrary
    private let appearanceDefaults: UserDefaults
    private let fixtureColorScheme: ColorScheme?

    init() {
        #if DEBUG
        if let fixture = ProcessInfo.processInfo.environment["OPENVAALA_SERVER_LIST_FIXTURE"],
           let defaults = UserDefaults(suiteName: fixture) {
            _appearanceMode = AppStorage(wrappedValue: .system, "appearance.mode", store: defaults)
            appearanceDefaults = defaults
            fixtureColorScheme = ProcessInfo.processInfo.environment["OPENVAALA_STAGE_TWO_DARK"] == "1" ? .dark : nil
            let keychain = ServerTokenKeychain(service: fixture)
            if let lab = ProcessInfo.processInfo.environment["OPENVAALA_WORKSPACE_VISUAL_LAB"],
               let address = URL(string: "ws://127.0.0.1:18890"),
               let profile = try? ServerProfile(address: address, name: "工作区验收", allowsLocalPlaintext: true),
               let token = try? String(contentsOfFile: lab, encoding: .utf8) {
                let isolated = ServerLibrary(defaults: defaults, keychain: keychain)
                try? isolated.save(profile, token: token)
                library = isolated
            } else {
                library = ServerLibrary(defaults: defaults, keychain: keychain) { profile, token in
                    ServerListFixtureTransport(host: profile.endpointName, token: token)
                }
            }
            return
        }
        #endif
        fixtureColorScheme = nil
        appearanceDefaults = .standard
        library = ServerLibrary()
    }

    var body: some Scene {
        WindowGroup {
            ConversationWorkspace(library: library, workspaceDefaults: appearanceDefaults)
                .tint(.primary)
                .preferredColorScheme(fixtureColorScheme ?? appearanceMode.colorScheme)
                .defaultAppStorage(appearanceDefaults)
                .task { await library.run() }
                .task(id: scenePhase) {
                    if scenePhase == .active {
                        await library.wakeConnections(foreground: true)
                        await library.refresh()
                    }
                }
        }
    }
}
