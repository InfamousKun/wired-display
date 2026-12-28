import UIKit

@main
final class AppDelegate: UIResponder, UIApplicationDelegate {
    func application(_ application: UIApplication, configurationForConnecting session: UISceneSession,
                     options: UIScene.ConnectionOptions) -> UISceneConfiguration {
        let config = UISceneConfiguration(name: nil, sessionRole: session.role)
        config.delegateClass = SceneDelegate.self
        return config
    }
}

final class SceneDelegate: UIResponder, UIWindowSceneDelegate {
    var window: UIWindow?

    func scene(_ scene: UIScene, willConnectTo session: UISceneSession, options: UIScene.ConnectionOptions) {
        guard let scene = scene as? UIWindowScene else { return }
        let window = UIWindow(windowScene: scene)
        window.rootViewController = MonitorController()
        window.makeKeyAndVisible()
        self.window = window
    }

    func sceneDidBecomeActive(_ scene: UIScene) {
        UIApplication.shared.isIdleTimerDisabled = true
        controller?.link.start()
    }

    // iPadOS suspends the app soon after this, so close cleanly instead of freezing.
    func sceneDidEnterBackground(_ scene: UIScene) {
        controller?.link.stop()
    }

    private var controller: MonitorController? { window?.rootViewController as? MonitorController }
}

final class MonitorController: UIViewController {
    let link = Link()
    private let screenView = ScreenView()
    private let heading = UILabel()
    private let detail = UILabel()
    private let cover = UIView()
    private var sentSize = CGSize.zero

    override var prefersStatusBarHidden: Bool { true }
    override var prefersHomeIndicatorAutoHidden: Bool { true }
    override var preferredScreenEdgesDeferringSystemGestures: UIRectEdge { .all }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .black
        screenView.frame = view.bounds
        screenView.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        view.addSubview(screenView)

        cover.frame = view.bounds
        cover.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        cover.backgroundColor = UIColor(red: 0.07, green: 0.094, blue: 0.082, alpha: 1)
        cover.isUserInteractionEnabled = false
        heading.font = .systemFont(ofSize: 32, weight: .semibold)
        heading.textColor = UIColor(red: 0.91, green: 0.937, blue: 0.92, alpha: 1)
        detail.font = .systemFont(ofSize: 18)
        detail.textColor = UIColor(red: 0.61, green: 0.68, blue: 0.64, alpha: 1)
        for label in [heading, detail] {
            label.textAlignment = .center
            label.numberOfLines = 0
        }
        let stack = UIStackView(arrangedSubviews: [heading, detail])
        stack.axis = .vertical
        stack.spacing = 8
        stack.translatesAutoresizingMaskIntoConstraints = false
        cover.addSubview(stack)
        NSLayoutConstraint.activate([
            stack.centerXAnchor.constraint(equalTo: cover.centerXAnchor),
            stack.centerYAnchor.constraint(equalTo: cover.centerYAnchor),
            stack.widthAnchor.constraint(lessThanOrEqualTo: cover.widthAnchor, multiplier: 0.75),
        ])
        view.addSubview(cover)
        showWaiting()

        let decoder = screenView.decoder
        link.onConfig = { decoder.configure($0) }
        link.onFrame = { decoder.show($0) }
        decoder.onFirstFrame = { [weak self] in
            DispatchQueue.main.async { self?.cover.isHidden = true }
        }
        link.onStatus = { [weak self] text in
            decoder.coverShown()
            let parts = text.split(separator: "\n", maxSplits: 1, omittingEmptySubsequences: false)
            DispatchQueue.main.async {
                self?.show(String(parts[0]), parts.count > 1 ? String(parts[1]) : "")
            }
        }
        link.onClosed = { [weak self] in
            decoder.reset()
            DispatchQueue.main.async { self?.showWaiting() }
        }
        screenView.onTouches = { [weak self] in self?.link.send("T", $0) }
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        guard view.bounds.size != sentSize, let screen = view.window?.windowScene?.screen else { return }
        sentSize = view.bounds.size
        let scale = screen.nativeScale
        link.describe(width: Int((view.bounds.width * scale).rounded()),
                      height: Int((view.bounds.height * scale).rounded()),
                      hz: screen.maximumFramesPerSecond)
    }

    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        view.setNeedsLayout()
    }

    private func showWaiting() {
        show("Waiting for your PC", Pairing.exists
            ? "Open Relay Display on your PC. Use the cable, or the same Wi-Fi."
            : "Connect the cable and open Relay Display on your PC. After that, Wi-Fi works too.")
    }

    private func show(_ title: String, _ text: String) {
        heading.text = title
        detail.text = text
        cover.isHidden = false
    }
}
