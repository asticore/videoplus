// The macOS app: a window on Video Plus and an icon in the menu bar. It runs
// the server that sits next to it in the bundle and stops it on quit, unless it
// is set to use a server on another computer.
import AppKit
import ServiceManagement
import WebKit

final class App: NSObject, NSApplicationDelegate, NSWindowDelegate, WKUIDelegate, WKNavigationDelegate, WKDownloadDelegate {
    let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
    let login = NSMenuItem(title: "Open at login", action: #selector(toggleLogin), keyEquivalent: "")
    var server: Process?
    var quitting = false
    var window: NSWindow?
    var web: WKWebView?

    var remote: String { UserDefaults.standard.string(forKey: "server") ?? "" }
    var address: URL { URL(string: remote) ?? URL(string: "http://localhost:8990")! }

    func applicationDidFinishLaunching(_ note: Notification) {
        item.button?.image = NSImage(systemSymbolName: "play.rectangle.fill", accessibilityDescription: "Video Plus")
        let menu = NSMenu()
        menu.addItem(withTitle: "Open Video Plus", action: #selector(open), keyEquivalent: "o")
        menu.addItem(withTitle: "Open in browser", action: #selector(openBrowser), keyEquivalent: "b")
        menu.addItem(withTitle: "Use another server…", action: #selector(chooseServer), keyEquivalent: "")
        menu.addItem(login)
        menu.addItem(.separator())
        menu.addItem(withTitle: "Quit Video Plus", action: #selector(NSApplication.terminate), keyEquivalent: "q")
        for entry in menu.items where entry.action != #selector(NSApplication.terminate) { entry.target = self }
        item.menu = menu
        login.state = SMAppService.mainApp.status == .enabled ? .on : .off
        addEditMenu()
        if remote.isEmpty { start() }
        DispatchQueue.main.asyncAfter(deadline: .now() + 1.5) { self.open() }
    }

    // Without an Edit menu, copy and paste do nothing in the window.
    func addEditMenu() {
        let edit = NSMenu(title: "Edit")
        edit.addItem(withTitle: "Cut", action: #selector(NSText.cut(_:)), keyEquivalent: "x")
        edit.addItem(withTitle: "Copy", action: #selector(NSText.copy(_:)), keyEquivalent: "c")
        edit.addItem(withTitle: "Paste", action: #selector(NSText.paste(_:)), keyEquivalent: "v")
        edit.addItem(withTitle: "Select All", action: #selector(NSText.selectAll(_:)), keyEquivalent: "a")
        edit.addItem(withTitle: "Close", action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
        let holder = NSMenuItem()
        holder.submenu = edit
        NSApp.mainMenu = NSMenu()
        NSApp.mainMenu?.addItem(holder)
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
        if server?.isRunning == true { return }
        let process = Process()
        process.executableURL = Bundle.main.bundleURL.appendingPathComponent("Contents/MacOS/videoplus")
        process.terminationHandler = { _ in
            DispatchQueue.main.asyncAfter(deadline: .now() + 5) { if !self.quitting && self.remote.isEmpty { self.start() } }
        }
        do { try process.run(); server = process } catch { NSLog("Video Plus could not start its server: \(error)") }
    }

    @objc func open() {
        if window == nil {
            let config = WKWebViewConfiguration()
            config.mediaTypesRequiringUserActionForPlayback = []
            config.preferences.isElementFullscreenEnabled = true
            let view = WKWebView(frame: .zero, configuration: config)
            view.uiDelegate = self
            view.navigationDelegate = self
            let w = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 1200, height: 800),
                             styleMask: [.titled, .closable, .miniaturizable, .resizable], backing: .buffered, defer: false)
            w.title = "Video Plus"
            w.contentView = view
            w.isReleasedWhenClosed = false
            w.delegate = self
            w.collectionBehavior = .fullScreenPrimary
            w.center()
            w.setFrameAutosaveName("main")
            window = w
            web = view
            view.load(URLRequest(url: address))
        }
        NSApp.setActivationPolicy(.regular) // show in the Dock while the window is open
        window?.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    // Closing the window stops playback. The server keeps running.
    func windowWillClose(_ note: Notification) {
        window = nil
        web = nil
        NSApp.setActivationPolicy(.accessory)
    }

    @objc func openBrowser() { NSWorkspace.shared.open(address) }

    @objc func chooseServer() {
        let field = NSTextField(frame: NSRect(x: 0, y: 0, width: 300, height: 24))
        field.stringValue = remote
        field.placeholderString = "192.168.1.20 or https://media.example.com"
        let alert = NSAlert()
        alert.messageText = "Use another server"
        alert.informativeText = "Enter its address, or leave this empty to run Video Plus on this Mac."
        alert.accessoryView = field
        alert.addButton(withTitle: "Save")
        alert.addButton(withTitle: "Cancel")
        alert.window.initialFirstResponder = field
        NSApp.activate(ignoringOtherApps: true)
        if alert.runModal() != .alertFirstButtonReturn { return }
        var text = field.stringValue.trimmingCharacters(in: .whitespaces)
        if !text.isEmpty {
            if !text.contains("://") { text = "http://" + text + (text.contains(":") ? "" : ":8990") }
            guard let url = URL(string: text), ["http", "https"].contains(url.scheme), url.host != nil else { return }
        }
        UserDefaults.standard.set(text, forKey: "server")
        if text.isEmpty { start() } else { server?.terminate() }
        window?.close()
        DispatchQueue.main.asyncAfter(deadline: .now() + 1.5) { self.open() }
    }

    // The server may still be starting, so try again.
    func webView(_ view: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        DispatchQueue.main.asyncAfter(deadline: .now() + 2) {
            if view === self.web { view.load(URLRequest(url: self.address)) }
        }
    }

    // Links that open a new tab go to the browser.
    func webView(_ view: WKWebView, createWebViewWith config: WKWebViewConfiguration, for action: WKNavigationAction, windowFeatures: WKWindowFeatures) -> WKWebView? {
        if let url = action.request.url, ["http", "https"].contains(url.scheme) { NSWorkspace.shared.open(url) }
        return nil
    }

    func webView(_ view: WKWebView, runJavaScriptAlertPanelWithMessage message: String, initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping () -> Void) {
        let alert = NSAlert()
        alert.messageText = message
        alert.runModal()
        completionHandler()
    }

    func webView(_ view: WKWebView, runJavaScriptConfirmPanelWithMessage message: String, initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping (Bool) -> Void) {
        let alert = NSAlert()
        alert.messageText = message
        alert.addButton(withTitle: "OK")
        alert.addButton(withTitle: "Cancel")
        completionHandler(alert.runModal() == .alertFirstButtonReturn)
    }

    func webView(_ view: WKWebView, runOpenPanelWith parameters: WKOpenPanelParameters, initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping ([URL]?) -> Void) {
        let panel = NSOpenPanel()
        panel.allowsMultipleSelection = parameters.allowsMultipleSelection
        panel.canChooseDirectories = parameters.allowsDirectories
        completionHandler(panel.runModal() == .OK ? panel.urls : nil)
    }

    func webView(_ view: WKWebView, decidePolicyFor response: WKNavigationResponse, decisionHandler: @escaping (WKNavigationResponsePolicy) -> Void) {
        let attachment = (response.response as? HTTPURLResponse)?.value(forHTTPHeaderField: "Content-Disposition")?.hasPrefix("attachment") == true
        decisionHandler(attachment || !response.canShowMIMEType ? .download : .allow)
    }

    func webView(_ view: WKWebView, decidePolicyFor action: WKNavigationAction, decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        decisionHandler(action.shouldPerformDownload ? .download : .allow)
    }

    func webView(_ view: WKWebView, navigationAction: WKNavigationAction, didBecome download: WKDownload) { download.delegate = self }
    func webView(_ view: WKWebView, navigationResponse: WKNavigationResponse, didBecome download: WKDownload) { download.delegate = self }

    func download(_ download: WKDownload, decideDestinationUsing response: URLResponse, suggestedFilename: String, completionHandler: @escaping (URL?) -> Void) {
        let panel = NSSavePanel()
        panel.nameFieldStringValue = suggestedFilename
        completionHandler(panel.runModal() == .OK ? panel.url : nil)
    }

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
