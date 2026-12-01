// Agent Ping's notifier for macOS: shows agentping's alerts in Notification Center as "Agent Ping", with the icon of
// the app the session runs in, and brings that session back when one is clicked (docs/PLAN.md §4.4).
//
//   AgentPingNotify post '<json>'   show a notification (replacing the session's last one)
//   AgentPingNotify remove <id>     take a session's notification away
//   AgentPingNotify authorize       ask for permission; prints granted or denied
//   AgentPingNotify status          prints authorized, denied, provisional or notDetermined
//   AgentPingNotify front <file>    writes iTerm's current session or Terminal's selected tab, as JSON, to <file>
//   AgentPingNotify access          prints {"accessibility":…,"screen_recording":…} for whoever started it
//   AgentPingNotify request-access  has macOS ask for what's missing of those two, then prints the same
//
// macOS grants Accessibility and Screen Recording to the app responsible for a process, and a program started
// directly, even this one, answers for its parent's: run by agentping watch (cli/remote_access.go), these are
// agentping's, which is what sessions started from the phone get.
//
// macOS starts it with no arguments when a notification is clicked. agentping (desktop_darwin.go) unpacks it to
// ~/Library/Application Support/Agent Ping/Agent Ping.app; cli/macnotify/build.sh builds it.

import AppKit
import ApplicationServices
import CoreGraphics
import UserNotifications

// What agentping sends; also kept in the notification so a click knows where to go.
struct Alert: Codable {
  var id: String
  var title: String
  var subtitle: String?
  var body: String?
  var bundle: String?  // the app the session runs in
  var link: String?  // claude://… or https://… for the session
  var iterm: String?  // iTerm's session unique id
  var tty: String?  // /dev/ttysNNN, for Terminal
  var tmux: String?  // tmux pane id, e.g. %3
  var clicked: String?  // a file to create when it's clicked: the user looked at the session (cli/looked.go)
}

let center = UNUserNotificationCenter.current()

func printAccess() {
  print("{\"accessibility\":\(AXIsProcessTrusted()),\"screen_recording\":\(CGPreflightScreenCaptureAccess())}")
}
let args = Array(CommandLine.arguments.dropFirst())

func finish(_ code: Int32 = 0) {
  DispatchQueue.main.async { exit(code) }
}

final class Delegate: NSObject, NSApplicationDelegate, UNUserNotificationCenterDelegate {
  func applicationDidFinishLaunching(_ note: Notification) {
    // Nothing here should take long; a permission prompt nobody answers mustn't keep it running.
    DispatchQueue.main.asyncAfter(deadline: .now() + 120) { finish() }
    switch args.first {
    case "post": post(args.count > 1 ? args[1] : "")
    case "remove":
      center.removeDeliveredNotifications(withIdentifiers: Array(args.dropFirst()))
      // The removal is asynchronous and has no completion handler.
      DispatchQueue.main.asyncAfter(deadline: .now() + 0.5) { finish() }
    case "authorize":
      center.requestAuthorization(options: [.alert, .sound]) { granted, _ in
        print(granted ? "granted" : "denied")
        finish(granted ? 0 : 1)
      }
    case "front":
      writeFront(args.count > 1 ? args[1] : "")
      finish()
    case "access":
      printAccess()
      finish()
    case "request-access":
      if !AXIsProcessTrusted() {
        let prompt = kAXTrustedCheckOptionPrompt.takeUnretainedValue() as String
        _ = AXIsProcessTrustedWithOptions([prompt: true] as CFDictionary)
      }
      if !CGPreflightScreenCaptureAccess() {
        _ = CGRequestScreenCaptureAccess()
      }
      printAccess()
      finish()
    case "status":
      center.getNotificationSettings { s in
        switch s.authorizationStatus {
        case .authorized, .ephemeral: print("authorized")
        case .denied: print("denied")
        case .provisional: print("provisional")
        default: print("notDetermined")
        }
        finish()
      }
    default:
      // Started by a click: the response arrives right after launch. Don't linger if it doesn't.
      DispatchQueue.main.asyncAfter(deadline: .now() + 10) { finish() }
    }
  }

  func userNotificationCenter(
    _ c: UNUserNotificationCenter, didReceive r: UNNotificationResponse,
    withCompletionHandler done: @escaping () -> Void
  ) {
    if r.actionIdentifier == UNNotificationDefaultActionIdentifier,
      let s = r.notification.request.content.userInfo["alert"] as? String,
      let a = try? JSONDecoder().decode(Alert.self, from: Data(s.utf8))
    {
      if let path = a.clicked, path.hasSuffix(".clicked") {
        FileManager.default.createFile(atPath: path, contents: nil)
      }
      focus(a)
    }
    done()
    DispatchQueue.main.asyncAfter(deadline: .now() + 1) { finish() }
  }

  // Show alerts even while the notifier itself is running.
  func userNotificationCenter(
    _ c: UNUserNotificationCenter, willPresent n: UNNotification,
    withCompletionHandler done: @escaping (UNNotificationPresentationOptions) -> Void
  ) {
    done([.banner, .list, .sound])
  }
}

func post(_ json: String) {
  guard let a = try? JSONDecoder().decode(Alert.self, from: Data(json.utf8)) else {
    FileHandle.standardError.write("AgentPingNotify: bad alert JSON\n".data(using: .utf8)!)
    return finish(2)
  }
  center.requestAuthorization(options: [.alert, .sound]) { granted, _ in
    guard granted else { return finish(1) }
    let c = UNMutableNotificationContent()
    c.title = a.title
    c.subtitle = a.subtitle ?? ""
    c.body = a.body ?? ""
    c.sound = .default
    c.threadIdentifier = a.id
    c.userInfo = ["alert": json]
    if let b = a.bundle, let icon = appIcon(b) {
      c.attachments = [icon]
    }
    // One notification per session: a new alert replaces the last.
    center.add(UNNotificationRequest(identifier: a.id, content: c, trigger: nil)) { _ in
      // Stay a moment, so a click right away still finds this process.
      DispatchQueue.main.asyncAfter(deadline: .now() + 2) { finish() }
    }
  }
}

// appIcon is the session's app icon as an attachment, so the alert shows which app it came from.
func appIcon(_ bundle: String) -> UNNotificationAttachment? {
  guard let url = NSWorkspace.shared.urlForApplication(withBundleIdentifier: bundle) else { return nil }
  let icon = NSWorkspace.shared.icon(forFile: url.path)
  guard
    let rep = NSBitmapImageRep(
      bitmapDataPlanes: nil, pixelsWide: 256, pixelsHigh: 256, bitsPerSample: 8, samplesPerPixel: 4,
      hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB, bytesPerRow: 0, bitsPerPixel: 0)
  else { return nil }
  NSGraphicsContext.saveGraphicsState()
  NSGraphicsContext.current = NSGraphicsContext(bitmapImageRep: rep)
  icon.draw(in: NSRect(x: 0, y: 0, width: 256, height: 256))
  NSGraphicsContext.restoreGraphicsState()
  guard let png = rep.representation(using: .png, properties: [:]) else { return nil }
  // The attachment moves the file into Notification Center's store.
  let file = FileManager.default.temporaryDirectory.appendingPathComponent("agentping-\(UUID().uuidString).png")
  guard (try? png.write(to: file)) != nil else { return nil }
  return try? UNNotificationAttachment(identifier: "app", url: file, options: nil)
}

// ---- what's in front, for agentping watch ----

// writeFront answers agentping watch's question (cli/desktop_darwin.go): which iTerm session or Terminal tab is in
// front, and whether the screen is locked. It runs through `open`, so the Automation permission is Agent Ping's.
func writeFront(_ path: String) {
  guard path.hasSuffix("front.out") else { return }
  var out: [String: Any] = [:]
  if let s = CGSessionCopyCurrentDictionary() as? [String: Any], s["CGSSessionScreenIsLocked"] as? Bool == true {
    out["locked"] = true
  }
  switch NSWorkspace.shared.frontmostApplication?.bundleIdentifier {
  case "com.googlecode.iterm2":
    out["iterm"] = scriptString(
      "tell application \"iTerm2\" to get unique id of current session of current window")
  case "com.apple.Terminal":
    out["tty"] = scriptString("tell application \"Terminal\" to get tty of selected tab of front window")
  default: break
  }
  if let data = try? JSONSerialization.data(withJSONObject: out) {
    FileManager.default.createFile(atPath: path, contents: data)
  }
}

func scriptString(_ src: String) -> String? {
  var err: NSDictionary?
  let out = NSAppleScript(source: src)?.executeAndReturnError(&err)
  return err == nil ? out?.stringValue : nil
}

// ---- bringing the session back ----

let desktopBundle = "com.anthropic.claudefordesktop"

func focus(_ a: Alert) {
  if let pane = a.tmux { selectTmuxPane(pane) }
  if a.bundle == "com.googlecode.iterm2", let id = a.iterm, selectITermSession(id) { return }
  if a.bundle == "com.apple.Terminal", let tty = a.tty, selectTerminalTab(tty) { return }
  // The Claude desktop app's own link selects the session in it.
  if let l = a.link, let u = URL(string: l), a.bundle == desktopBundle || a.bundle == nil || !l.hasPrefix("http") {
    NSWorkspace.shared.open(u)
    return
  }
  if let b = a.bundle, let app = NSWorkspace.shared.urlForApplication(withBundleIdentifier: b) {
    let cfg = NSWorkspace.OpenConfiguration()
    cfg.activates = true
    NSWorkspace.shared.openApplication(at: app, configuration: cfg)
    return
  }
  if let l = a.link, let u = URL(string: l) { NSWorkspace.shared.open(u) }
}

func runScript(_ src: String) -> Bool {
  var err: NSDictionary?
  let out = NSAppleScript(source: src)?.executeAndReturnError(&err)
  return err == nil && out?.booleanValue == true
}

func selectITermSession(_ id: String) -> Bool {
  guard id.range(of: "^[A-Fa-f0-9-]{1,64}$", options: .regularExpression) != nil else { return false }
  return runScript(
    """
    tell application "iTerm2"
      repeat with w in windows
        repeat with t in tabs of w
          repeat with s in sessions of t
            if unique id of s is "\(id)" then
              select w
              tell t to select
              tell s to select
              activate
              return true
            end if
          end repeat
        end repeat
      end repeat
    end tell
    return false
    """)
}

func selectTerminalTab(_ tty: String) -> Bool {
  guard tty.range(of: "^/dev/ttys[0-9]{1,4}$", options: .regularExpression) != nil else { return false }
  return runScript(
    """
    tell application "Terminal"
      repeat with w in windows
        repeat with t in tabs of w
          if tty of t is "\(tty)" then
            set selected of t to true
            set index of w to 1
            activate
            return true
          end if
        end repeat
      end repeat
    end tell
    return false
    """)
}

// selectTmuxPane switches tmux to the session's pane; the terminal around it is brought forward after.
func selectTmuxPane(_ pane: String) {
  guard pane.range(of: "^%[0-9]{1,6}$", options: .regularExpression) != nil else { return }
  for path in ["/opt/homebrew/bin/tmux", "/usr/local/bin/tmux", "/usr/bin/tmux"]
  where FileManager.default.isExecutableFile(atPath: path) {
    let p = Process()
    p.executableURL = URL(fileURLWithPath: path)
    p.arguments = ["select-window", "-t", pane, ";", "select-pane", "-t", pane]
    try? p.run()
    p.waitUntilExit()
    return
  }
}

let app = NSApplication.shared
let delegate = Delegate()
// Before the app finishes launching, so the click that started it is delivered.
center.delegate = delegate
app.delegate = delegate
app.setActivationPolicy(.accessory)
app.run()
