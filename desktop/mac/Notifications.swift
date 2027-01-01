import AppKit
import UserNotifications

private struct Notice: Decodable {
    let Title, Body, Copy, Target: String
    let OfferUntil: Int64
}

private final class Agent: NSObject, UNUserNotificationCenterDelegate {
    private let center = UNUserNotificationCenter.current()
    private let actions = DispatchQueue(label: "com.flitkin.notifications.actions")
    private let desktop = Bundle.main.bundleURL.deletingLastPathComponent()
        .deletingLastPathComponent().deletingLastPathComponent()

    func start() {
        center.delegate = self
        guard CommandLine.arguments.contains("--listen") else {
            DispatchQueue.main.asyncAfter(deadline: .now() + 30) { NSApp.terminate(nil) }
            return
        }
        DispatchQueue.global(qos: .utility).async {
            while let line = readLine() {
                guard let notice = try? JSONDecoder().decode(Notice.self, from: Data(line.utf8)) else { continue }
                DispatchQueue.main.async { self.post(notice) }
            }
            DispatchQueue.main.async { NSApp.terminate(nil) }
        }
    }

    private func post(_ notice: Notice) {
        if notice.OfferUntil == 0 && NSWorkspace.shared.frontmostApplication?.bundleIdentifier == "com.flitkin.desktop" { return }
        center.getNotificationSettings { settings in
            guard settings.authorizationStatus == .authorized || settings.authorizationStatus == .provisional else { return }
            let content = UNMutableNotificationContent()
            content.title = notice.Title
            content.body = notice.Body
            if !notice.Target.isEmpty {
                content.userInfo = ["target": notice.Target]
                if !notice.Copy.isEmpty {
                    let copy = UNNotificationAction(identifier: "copy", title: notice.Copy, options: [.authenticationRequired])
                    let category = UNNotificationCategory(identifier: "file", actions: [copy], intentIdentifiers: [])
                    self.center.setNotificationCategories([category])
                    content.categoryIdentifier = category.identifier
                }
            }
            let expiry = Date(timeIntervalSince1970: TimeInterval(notice.OfferUntil))
            guard notice.OfferUntil == 0 || expiry > Date() else { return }
            let id = UUID().uuidString
            self.center.add(UNNotificationRequest(identifier: id, content: content, trigger: nil)) { error in
                guard error == nil, notice.OfferUntil != 0 else { return }
                DispatchQueue.main.asyncAfter(deadline: .now() + max(0, expiry.timeIntervalSinceNow)) {
                    self.center.removeDeliveredNotifications(withIdentifiers: [id])
                }
            }
        }
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, willPresent notification: UNNotification,
                                withCompletionHandler finish: @escaping (UNNotificationPresentationOptions) -> Void) {
        finish([.banner, .list])
    }

    func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse,
                                withCompletionHandler finish: @escaping () -> Void) {
        let content = response.notification.request.content
        let action = response.actionIdentifier
        guard action == UNNotificationDefaultActionIdentifier || action == "copy" else { finish(); return }
        guard let target = content.userInfo["target"] as? String else {
            if action == UNNotificationDefaultActionIdentifier {
                NSWorkspace.shared.openApplication(at: desktop, configuration: .init())
            }
            finish()
            return
        }
        actions.async {
            defer { finish() }
            let worker = Process()
            worker.executableURL = self.desktop.appendingPathComponent("Contents/MacOS/flitkind")
            worker.arguments = ["--notification-action", (action == "copy" ? "copy:" : "open:") + target]
            let output = Pipe()
            worker.standardOutput = output
            do {
                try worker.run()
                let data = output.fileHandleForReading.readDataToEndOfFile()
                worker.waitUntilExit()
                if worker.terminationStatus != 0, let message = String(data: data, encoding: .utf8), !message.isEmpty {
                    let failure = UNMutableNotificationContent()
                    failure.title = "FlitKin"
                    failure.body = message
                    center.add(UNNotificationRequest(identifier: UUID().uuidString, content: failure, trigger: nil))
                }
            } catch {
                NSWorkspace.shared.openApplication(at: self.desktop, configuration: .init())
            }
        }
    }
}

if CommandLine.arguments.count == 3 && CommandLine.arguments[1] == "--test" {
    let center = UNUserNotificationCenter.current()
    center.getNotificationSettings { settings in
        guard settings.authorizationStatus == .authorized || settings.authorizationStatus == .provisional else { exit(1) }
        let content = UNMutableNotificationContent()
        content.title = "FlitKin"
        content.body = CommandLine.arguments[2]
        center.add(UNNotificationRequest(identifier: "test", content: content, trigger: nil)) { error in
            if error != nil { exit(1) }
            print("sent")
            exit(0)
        }
    }
    dispatchMain()
}

if CommandLine.arguments.count == 2 && ["--authorize", "--status"].contains(CommandLine.arguments[1]) {
    let center = UNUserNotificationCenter.current()
    center.getNotificationSettings { settings in
        switch settings.authorizationStatus {
        case .notDetermined where CommandLine.arguments.contains("--authorize"):
            center.requestAuthorization(options: [.alert]) { allowed, error in
                if error != nil { exit(1) }
                print(allowed ? "allowed" : "denied")
                exit(0)
            }
            return
        case .notDetermined: print("pending")
        case .denied: print("denied")
        case .authorized, .provisional: print("allowed")
        default: exit(1)
        }
        exit(0)
    }
    dispatchMain()
}

let app = NSApplication.shared
private let agent = Agent()
agent.start() // Install the delegate before applicationDidFinishLaunching.
app.run()
