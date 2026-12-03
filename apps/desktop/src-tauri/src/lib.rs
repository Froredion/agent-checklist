// Agent Checklist on macOS and Windows: the phone app's screens (apps/mobile, built for the web) in a window, plus a
// menu bar / tray icon showing how many alerts are still open. Notifications themselves come from the agentping
// CLI on each computer (docs/PLAN.md §4.4); this app is where they're kept.
use std::{path::PathBuf, thread, time::Duration};
use tauri::{
    menu::{CheckMenuItem, Menu, MenuItem, PredefinedMenuItem},
    tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent},
    AppHandle, Manager, RunEvent, WindowEvent,
};
use tauri_plugin_autostart::{MacosLauncher, ManagerExt};
use tauri_plugin_dialog::{DialogExt, MessageDialogButtons, MessageDialogKind};
use tauri_plugin_updater::UpdaterExt;

const TRAY: &str = "main";
const UPDATE_CHECK_EVERY: Duration = Duration::from_secs(60 * 60);
// Left behind by an update that restarted the app while its window was closed, so it comes back closed.
const STAY_HIDDEN: &str = "stay-hidden-after-update";

fn show(app: &AppHandle) {
    if let Some(w) = app.get_webview_window("main") {
        let _ = w.unminimize();
        let _ = w.show();
        let _ = w.set_focus();
    }
}

/// The page calls this after each load with the number of alerts still waiting (not yet handled at the computer).
#[tauri::command]
fn set_open_count(app: AppHandle, count: u32) {
    if let Some(tray) = app.tray_by_id(TRAY) {
        let tip = match count {
            0 => "Agent Checklist".to_string(),
            1 => "Agent Checklist: 1 open alert".to_string(),
            n => format!("Agent Checklist: {n} open alerts"),
        };
        let _ = tray.set_tooltip(Some(&tip));
        // macOS shows text beside the menu bar icon; Windows has no such thing, so the tooltip carries it there.
        #[cfg(target_os = "macos")]
        let _ = tray.set_title(if count > 0 { Some(count.to_string()) } else { None });
    }
    #[cfg(target_os = "macos")]
    if let Some(w) = app.get_webview_window("main") {
        let _ = w.set_badge_count(if count > 0 { Some(count as i64) } else { None });
    }
}

/// Whether the Claude desktop app is here to open claude:// links, so a claude.ai session link can open in it instead
/// of a browser tab.
#[tauri::command]
fn claude_app_installed() -> bool {
    claude_app_here()
}

/// macOS: the app in either Applications folder.
#[cfg(target_os = "macos")]
fn claude_app_here() -> bool {
    let home = std::env::var_os("HOME").map(PathBuf::from);
    let places = [Some(PathBuf::from("/Applications")), home.map(|h| h.join("Applications"))];
    places.into_iter().flatten().any(|dir| dir.join("Claude.app").exists())
}

/// Windows: something registered to open claude:// links (per user or for the machine; HKCR merges both).
#[cfg(windows)]
fn claude_app_here() -> bool {
    use std::os::windows::process::CommandExt;
    const CREATE_NO_WINDOW: u32 = 0x0800_0000;
    std::process::Command::new("reg")
        .args(["query", r"HKCR\claude\shell\open\command"])
        .creation_flags(CREATE_NO_WINDOW)
        .output()
        .is_ok_and(|o| o.status.success())
}

#[cfg(not(any(target_os = "macos", windows)))]
fn claude_app_here() -> bool {
    false
}

/// The agentping CLI where its installer puts it (cli/install.sh, install.ps1), else whatever PATH has.
fn agentping_exe() -> PathBuf {
    #[cfg(windows)]
    let installed = std::env::var_os("LOCALAPPDATA").map(|d| PathBuf::from(d).join("agentping").join("agentping.exe"));
    #[cfg(not(windows))]
    let installed = std::env::var_os("HOME").map(|h| PathBuf::from(h).join(".local").join("bin").join("agentping"));
    match installed {
        Some(p) if p.exists() => p,
        _ => PathBuf::from("agentping"),
    }
}

/// Runs agentping with args, off the main thread (run-as-admin waits for the UAC prompt). Ok is its output; Err its
/// error output, or why it couldn't run.
async fn agentping<S: Into<String>>(args: Vec<S>) -> Result<String, String> {
    let args: Vec<String> = args.into_iter().map(Into::into).collect();
    tauri::async_runtime::spawn_blocking(move || {
        let mut cmd = std::process::Command::new(agentping_exe());
        cmd.args(&args);
        #[cfg(windows)]
        {
            use std::os::windows::process::CommandExt;
            cmd.creation_flags(0x0800_0000); // CREATE_NO_WINDOW
        }
        let out = cmd.output().map_err(|e| {
            if e.kind() == std::io::ErrorKind::NotFound {
                "agentping isn't installed on this computer".to_string()
            } else {
                e.to_string()
            }
        })?;
        let text = |b: &[u8]| String::from_utf8_lossy(b).trim().to_string();
        if out.status.success() {
            Ok(text(&out.stdout))
        } else {
            let err = text(&out.stderr);
            Err(err.strip_prefix("agentping: ").unwrap_or(&err).to_string())
        }
    })
    .await
    .map_err(|e| e.to_string())?
}

/// Opens a session's web link in an app on this computer, when `agentping config set open-in-app` names one for its
/// address (cli/openinapp.go): a panel's own app instead of a browser tab. False when there is none, and the page opens
/// the link as usual. The app's link comes from this computer's settings, never from the page, which may only open
/// http(s) and claude:// itself.
#[tauri::command]
async fn open_in_app(url: String) -> bool {
    if !(url.starts_with("https://") || url.starts_with("http://")) {
        return false;
    }
    match agentping(vec!["app-link".to_string(), url.clone()]).await {
        Ok(link) if !link.is_empty() && link != url && !link.starts_with("http") => {
            tauri_plugin_opener::open_url(link, None::<&str>).is_ok()
        }
        _ => false,
    }
}

/// What sessions started from the phone may do on this computer (`agentping access --json`, docs/PLAN.md §3a). With
/// request, macOS asks for Accessibility and Screen Recording for agentping. Granting them stays in System Settings.
#[tauri::command]
async fn computer_access(request: bool) -> Result<serde_json::Value, String> {
    let args = if request { vec!["access", "--json", "--request"] } else { vec!["access", "--json"] };
    let out = agentping(args).await?;
    serde_json::from_str(&out).map_err(|_| format!("agentping answered: {out}"))
}

/// Windows: `agentping config set run-as-admin on|off`. On shows Windows' UAC prompt, which only a person at this PC can
/// answer, so this can't be turned on from anywhere else.
#[tauri::command]
async fn set_run_as_admin(on: bool) -> Result<String, String> {
    agentping(vec!["config", "set", "run-as-admin", if on { "on" } else { "off" }]).await
}

const REMOTE_WARNING: &str = "Your phone (and anyone who can sign in to your Agent Checklist account) will be able to start \
Claude Code sessions on this computer, in the folders you list, with your files, your Claude Code permission settings \
and computer use.";

/// Remote prompts on this computer (docs/PLAN.md §3a): `agentping config set remote-prompts on|off` and
/// `agentping config add|remove remote-folder PATH`. Turning them on and choosing a folder are asked here, in the
/// computer's own dialogs, not by the page: the page holds the account's sign-in, so a script that got into it could
/// otherwise turn them on for any folder and then start a session there, with nobody having agreed to anything. An
/// empty answer means the person said no.
#[tauri::command]
async fn remote_prompts(app: AppHandle, action: String, folder: Option<String>) -> Result<String, String> {
    let args: Vec<String> = match (action.as_str(), folder) {
        ("off", None) => vec!["config".into(), "set".into(), "remote-prompts".into(), "off".into()],
        ("on", None) => {
            let yes = tauri::async_runtime::spawn_blocking(move || {
                app.dialog()
                    .message(REMOTE_WARNING)
                    .title("Let your phone start sessions here?")
                    .kind(MessageDialogKind::Warning)
                    .buttons(MessageDialogButtons::OkCancelCustom("Turn on".into(), "Cancel".into()))
                    .blocking_show()
            })
            .await
            .map_err(|e| e.to_string())?;
            if !yes {
                return Ok(String::new());
            }
            vec!["config".into(), "set".into(), "remote-prompts".into(), "on".into()]
        }
        ("add", None) => {
            let picked = tauri::async_runtime::spawn_blocking(move || {
                app.dialog().file().set_title("A folder sessions from your phone may start in").blocking_pick_folder()
            })
            .await
            .map_err(|e| e.to_string())?;
            let Some(picked) = picked else { return Ok(String::new()) };
            let path = picked.into_path().map_err(|e| e.to_string())?;
            vec!["config".into(), "add".into(), "remote-folder".into(), path.to_string_lossy().into_owned()]
        }
        ("remove", Some(f)) if !f.is_empty() && !f.starts_with('-') => {
            vec!["config".into(), "remove".into(), "remote-folder".into(), f]
        }
        _ => return Err("bad request".into()),
    };
    agentping(args).await
}

/// macOS: opens System Settings at the Accessibility or Screen Recording list.
#[tauri::command]
fn open_privacy_settings(pane: String) -> Result<(), String> {
    #[cfg(target_os = "macos")]
    {
        let anchor = match pane.as_str() {
            "accessibility" => "Privacy_Accessibility",
            "screen_recording" => "Privacy_ScreenCapture",
            _ => return Err("unknown pane".into()),
        };
        std::process::Command::new("open")
            .arg(format!("x-apple.systempreferences:com.apple.preference.security?{anchor}"))
            .status()
            .map_err(|e| e.to_string())?;
        Ok(())
    }
    #[cfg(not(target_os = "macos"))]
    {
        let _ = pane;
        Err("only on macOS".into())
    }
}

/// Runs a system tool and gives its output, without a console window flashing up on Windows.
fn tool_output(program: &str, args: &[&str]) -> Option<String> {
    let mut cmd = std::process::Command::new(program);
    cmd.args(args);
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        cmd.creation_flags(0x0800_0000); // CREATE_NO_WINDOW
    }
    let out = cmd.output().ok()?;
    out.status.success().then(|| String::from_utf8_lossy(&out.stdout).into_owned())
}

/// The OS's hardware or install id, read the way agentping reads it (cli/machinekey.go: hardwareID).
fn hardware_id() -> Option<String> {
    #[cfg(target_os = "macos")]
    {
        let out = tool_output("ioreg", &["-rd1", "-c", "IOPlatformExpertDevice"])?;
        let rest = out.split("\"IOPlatformUUID\" = \"").nth(1)?;
        return rest.split('"').next().filter(|id| !id.is_empty()).map(str::to_string);
    }
    #[cfg(windows)]
    {
        let out = tool_output("reg", &["query", r"HKLM\SOFTWARE\Microsoft\Cryptography", "/v", "MachineGuid"])?;
        let mut words = out.split_whitespace().skip_while(|w| *w != "MachineGuid");
        return match (words.next(), words.next(), words.next()) {
            (Some(_), Some("REG_SZ"), Some(id)) => Some(id.to_string()),
            _ => None,
        };
    }
    #[cfg(not(any(target_os = "macos", windows)))]
    {
        ["/etc/machine-id", "/var/lib/dbus/machine-id"]
            .iter()
            .filter_map(|p| std::fs::read_to_string(p).ok())
            .map(|s| s.trim().to_string())
            .find(|s| !s.is_empty())
    }
}

/// The key agentping sends for this computer when it signs in (cli/machinekey.go: machineKey), so the server can tell
/// that the app's sign-in and a connected computer are the same one. It must stay byte for byte what the CLI makes.
fn machine_key_of(hardware_id: &str) -> String {
    use sha2::{Digest, Sha256};
    let mut h = Sha256::new();
    h.update(b"agent-ping machine key\0");
    h.update(hardware_id.as_bytes());
    h.finalize().iter().map(|b| format!("{b:02x}")).collect()
}

fn computer_name() -> Option<String> {
    #[cfg(target_os = "macos")]
    let name = tool_output("scutil", &["--get", "ComputerName"]).or_else(|| tool_output("hostname", &[]));
    #[cfg(windows)]
    let name = std::env::var("COMPUTERNAME").ok();
    #[cfg(not(any(target_os = "macos", windows)))]
    let name = tool_output("hostname", &[]);
    name.map(|n| n.trim().to_string()).filter(|n| !n.is_empty())
}

/// What the app tells the server about its sign-in, for Settings' list of where the account is signed in
/// (docs/PLAN.md §6). The hardware id itself never leaves the computer, only its hash.
#[tauri::command]
async fn this_computer(app: AppHandle) -> Result<serde_json::Value, String> {
    let version = app.package_info().version.to_string();
    tauri::async_runtime::spawn_blocking(move || {
        let os = if cfg!(target_os = "macos") { "darwin" } else { std::env::consts::OS };
        serde_json::json!({
            "name": computer_name(),
            "os": os,
            "app_version": version,
            "machine_key": hardware_id().map(|id| machine_key_of(&id)),
        })
    })
    .await
    .map_err(|e| e.to_string())
}

fn stay_hidden_marker(app: &AppHandle) -> Option<PathBuf> {
    app.path().app_data_dir().ok().map(|dir| dir.join(STAY_HIDDEN))
}

/// Checks agent-ping.com/dl/latest.json now and then; the plugin refuses anything not signed with our updater key.
/// A copy running from a build folder is someone working on the app, so it leaves that alone.
fn auto_update(app: AppHandle) {
    let in_build_folder = std::env::current_exe()
        .map(|exe| exe.components().any(|c| c.as_os_str() == "target"))
        .unwrap_or(true);
    if cfg!(debug_assertions) || in_build_folder {
        return;
    }
    thread::spawn(move || {
        thread::sleep(Duration::from_secs(30)); // let the network come up after a login
        loop {
            if let Err(e) = tauri::async_runtime::block_on(update_once(&app)) {
                eprintln!("update check failed: {e}");
            }
            thread::sleep(UPDATE_CHECK_EVERY);
        }
    });
}

async fn update_once(app: &AppHandle) -> tauri_plugin_updater::Result<()> {
    let Some(update) = app.updater()?.check().await? else {
        return Ok(());
    };
    let bytes = update.download(|_, _| {}, || {}).await?;
    // Installing restarts the app, so wait until nobody is reading it.
    let window = app.get_webview_window("main");
    while window.as_ref().is_some_and(|w| w.is_focused().unwrap_or(false)) {
        thread::sleep(Duration::from_secs(60));
    }
    let hidden = window.as_ref().is_some_and(|w| !w.is_visible().unwrap_or(true));
    if hidden {
        if let Some(marker) = stay_hidden_marker(app) {
            if let Some(dir) = marker.parent() {
                let _ = std::fs::create_dir_all(dir);
            }
            let _ = std::fs::write(marker, "");
        }
    }
    // Windows: this starts the installer, which closes the app and starts the new one.
    update.install(bytes)?;
    app.restart();
}

#[cfg_attr(mobile, tauri::mobile_entry_point)]
pub fn run() {
    let app = tauri::Builder::default()
        // A second launch (say, from the Start menu while it's in the tray) brings the first one forward.
        .plugin(tauri_plugin_single_instance::init(|app, _args, _cwd| show(app)))
        .plugin(tauri_plugin_opener::init())
        .plugin(tauri_plugin_dialog::init())
        .plugin(tauri_plugin_autostart::init(MacosLauncher::LaunchAgent, None))
        .plugin(tauri_plugin_updater::Builder::new().build())
        .invoke_handler(tauri::generate_handler![
            set_open_count,
            claude_app_installed,
            open_in_app,
            computer_access,
            set_run_as_admin,
            remote_prompts,
            open_privacy_settings,
            this_computer
        ])
        .setup(|app| {
            let login = app.autolaunch().is_enabled().unwrap_or(false);
            let open = MenuItem::with_id(app, "open", "Open Agent Checklist", true, None::<&str>)?;
            let at_login = CheckMenuItem::with_id(app, "login", "Open at Login", true, login, None::<&str>)?;
            let quit = MenuItem::with_id(app, "quit", "Quit Agent Checklist", true, None::<&str>)?;
            let sep = PredefinedMenuItem::separator(app)?;
            let menu = Menu::with_items(app, &[&open, &at_login, &sep, &quit])?;

            let at_login_item = at_login.clone();
            TrayIconBuilder::with_id(TRAY)
                .icon(tauri::image::Image::from_bytes(include_bytes!("../icons/tray.png"))?)
                .icon_as_template(true)
                .tooltip("Agent Checklist")
                .menu(&menu)
                .show_menu_on_left_click(false)
                .on_menu_event(move |app, event| match event.id.as_ref() {
                    "open" => show(app),
                    "login" => {
                        let auto = app.autolaunch();
                        let on = !auto.is_enabled().unwrap_or(false);
                        let _ = if on { auto.enable() } else { auto.disable() };
                        let _ = at_login_item.set_checked(auto.is_enabled().unwrap_or(on));
                    }
                    "quit" => app.exit(0),
                    _ => {}
                })
                .on_tray_icon_event(|tray, event| {
                    if let TrayIconEvent::Click { button: MouseButton::Left, button_state: MouseButtonState::Up, .. } =
                        event
                    {
                        show(tray.app_handle());
                    }
                })
                .build(app)?;

            // The window starts hidden (tauri.conf.json) so a restart from an update can keep it closed.
            let marker = stay_hidden_marker(app.handle());
            if !marker.as_ref().is_some_and(|m| std::fs::remove_file(m).is_ok()) {
                show(app.handle());
            }
            auto_update(app.handle().clone());
            Ok(())
        })
        // Closing the window keeps the app in the menu bar / tray; Quit is in its menu.
        .on_window_event(|window, event| {
            if let WindowEvent::CloseRequested { api, .. } = event {
                api.prevent_close();
                let _ = window.hide();
            }
        })
        .build(tauri::generate_context!())
        .expect("error while building Agent Ping");

    app.run(|app, event| {
        // macOS: clicking the Dock icon while the window is hidden.
        #[cfg(target_os = "macos")]
        if let RunEvent::Reopen { .. } = event {
            show(app);
        }
        let _ = (app, event);
    });
}

#[cfg(test)]
mod tests {
    use super::*;

    // The same input and output as cli/machinekey_test.go, so the two can't drift apart.
    #[test]
    fn machine_key_matches_the_cli() {
        assert_eq!(
            machine_key_of("00000000-0000-0000-0000-000000000001"),
            "5713e6a3001f95da4e6f5cca923172ef9444fe98c913a4e49b6196ee51596671"
        );
    }

    // On the computer it runs on, the app's key is the one `agentping` prints, when AGENTPING_MACHINE_KEY has it.
    #[test]
    fn hardware_id_is_readable_here() {
        if cfg!(any(target_os = "macos", windows)) {
            let key = machine_key_of(&hardware_id().expect("a hardware id"));
            assert_eq!(key.len(), 64);
            if let Ok(want) = std::env::var("AGENTPING_MACHINE_KEY") {
                assert_eq!(key, want);
            }
        }
    }
}
