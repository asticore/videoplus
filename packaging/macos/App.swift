// The macOS menu bar app. It runs the server that sits next to it in the
// bundle and stops it on quit.
import AppKit
import ServiceManagement

final class App: NSObject, NSApplicationDelegate {
    let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
    let login = NSMenuItem(title: "Open at login", action: #selector(toggleLogin), keyEquivalent: "")
    var server: Process?
    var quitting = false

    func applicationDidFinishLaunching(_ note: Notification) {
        item.button?.image = NSImage(systemSymbolName: "play.rectangle.fill", accessibilityDescription: "Video Plus")
        let menu = NSMenu()
        menu.addItem(withTitle: "Open Video Plus", action: #selector(open), keyEquivalent: "o")
        menu.addItem(login)
        menu.addItem(.separator())
        menu.addItem(withTitle: "Quit and stop the server", action: #selector(NSApplication.terminate), keyEquivalent: "q")
        for entry in menu.items where entry.action != #selector(NSApplication.terminate) { entry.target = self }
        item.menu = menu
        login.state = SMAppService.mainApp.status == .enabled ? .on : .off
        start()
        DispatchQueue.main.asyncAfter(deadline: .now() + 1.5) { self.open() }
    }

    func applicationWillTerminate(_ note: Notification) {
        quitting = true
        server?.terminate()
        server?.waitUntilExit()
    }

    func applicationShouldHandleReopen(_ app: NSApplication, hasVisibleWindows: Bool) -> Bool {
        open()
        return false
    }

    func start() {
        let process = Process()
        process.executableURL = Bundle.main.bundleURL.appendingPathComponent("Contents/MacOS/videoplus")
        process.terminationHandler = { _ in
            DispatchQueue.main.asyncAfter(deadline: .now() + 5) { if !self.quitting { self.start() } }
        }
        do { try process.run(); server = process } catch { NSLog("Video Plus could not start its server: \(error)") }
    }

    @objc func open() { NSWorkspace.shared.open(URL(string: "http://localhost:8990")!) }

    @objc func toggleLogin() {
        do {
            if login.state == .on { try SMAppService.mainApp.unregister() } else { try SMAppService.mainApp.register() }
        } catch { NSLog("Video Plus could not change the login setting: \(error)") }
        login.state = SMAppService.mainApp.status == .enabled ? .on : .off
    }
}

let app = NSApplication.shared
let delegate = App()
app.delegate = delegate
app.setActivationPolicy(.accessory)
app.run()
