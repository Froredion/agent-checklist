import ExpoModulesCore
import UserNotifications

// When the user is back at a session, the Worker sends a silent push ({ kind: "clear", event_ids }) (docs/PLAN.md
// §3). This removes those alerts' notifications natively, so it works even when the app's JS can't load in the
// background (a dev build away from Metro) or loads too slowly. Expo puts a push's data under "body" in the APNs
// payload, as an object or a JSON string. expo-notifications still gets the push too; Expo's AppDelegate merges our
// completion result with its own.
public class ClearNotificationsAppDelegateSubscriber: ExpoAppDelegateSubscriber {
  @objc
  public func application(
    _ application: UIApplication,
    didReceiveRemoteNotification userInfo: [AnyHashable: Any],
    fetchCompletionHandler completionHandler: @escaping (UIBackgroundFetchResult) -> Void
  ) {
    let data = pushData(userInfo)
    guard data["kind"] as? String == "clear", let ids = data["event_ids"] as? [String], !ids.isEmpty else {
      completionHandler(.noData)
      return
    }
    let handled = Set(ids)
    let center = UNUserNotificationCenter.current()
    center.getDeliveredNotifications { shown in
      let gone = shown
        .filter { n in (pushData(n.request.content.userInfo)["event_id"] as? String).map(handled.contains) ?? false }
        .map { $0.request.identifier }
      if !gone.isEmpty {
        center.removeDeliveredNotifications(withIdentifiers: gone)
      }
      completionHandler(gone.isEmpty ? .noData : .newData)
    }
  }
}

/// The data the Worker sent with a push.
private func pushData(_ userInfo: [AnyHashable: Any]) -> [String: Any] {
  if let body = userInfo["body"] as? [String: Any] {
    return body
  }
  if let text = userInfo["body"] as? String, let json = text.data(using: .utf8),
     let body = (try? JSONSerialization.jsonObject(with: json)) as? [String: Any] {
    return body
  }
  return [:]
}
