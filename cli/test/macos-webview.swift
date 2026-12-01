// Stands in for the desktop app in macos-app-data.sh, because the real one writes nothing to localStorage until someone
// signs in: a window with a web view in WebKit's default data store, as wry gives the real app, that stores the token it's
// given in localStorage, as the real app stores its sign-in (apps/mobile/src/lib/secure-storage.web.ts).
import AppKit
import WebKit

let app = NSApplication.shared
let window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 400, height: 300), styleMask: [.titled],
                      backing: .buffered, defer: false)
let web = WKWebView(frame: window.contentView!.bounds, configuration: WKWebViewConfiguration())
window.contentView!.addSubview(web)
window.makeKeyAndOrderFront(nil)
web.loadHTMLString("<script>localStorage.setItem('sb-auth-token', '\(CommandLine.arguments.last!)')</script>",
                   baseURL: URL(string: "https://probe.agent-ping.invalid/"))
app.run()
