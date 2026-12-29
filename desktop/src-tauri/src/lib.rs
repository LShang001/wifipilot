//! WiFiPilot 桌面端：纯 Rust 实现，不依赖任何外部进程。

pub mod commands;
pub mod config;
mod health;
pub mod logx;
pub mod netif;
pub mod policy;
pub mod probe;
pub mod state;
pub mod traffic;
pub mod tray;
pub mod update;
pub mod usage;
pub mod wifi;
mod winrt_wifi;

use tauri::Manager;

#[link(name = "kernel32")]
extern "system" {
    fn CreateMutexW(attributes: usize, owner: i32, name: *const u16) -> usize;
    fn CloseHandle(handle: usize) -> i32;
    fn GetLastError() -> u32;
}

struct DaemonGuard(usize);

impl DaemonGuard {
    fn acquire() -> std::io::Result<Option<Self>> {
        let name: Vec<u16> = "Local\\wifipilot.daemon.singleton".encode_utf16().chain([0]).collect();
        let handle = unsafe { CreateMutexW(0, 0, name.as_ptr()) };
        let error = unsafe { GetLastError() };
        if handle == 0 {
            return Err(std::io::Error::from_raw_os_error(error as i32));
        }
        let guard = Self(handle);
        Ok((error != 183).then_some(guard)) // ERROR_ALREADY_EXISTS
    }
}

impl Drop for DaemonGuard {
    fn drop(&mut self) {
        unsafe { CloseHandle(self.0); }
    }
}

pub fn run() {
    let Some(_guard) = DaemonGuard::acquire().expect("检查 WiFiPilot 值守实例失败") else {
        return;
    };
    tauri::Builder::default()
        .plugin(tauri_plugin_notification::init())
        .plugin(tauri_plugin_autostart::init(
            tauri_plugin_autostart::MacosLauncher::LaunchAgent,
            None,
        ))
        // 只用它的签名校验与安装器启动；前端不直接调它，更新入口在 update.rs。
        .plugin(tauri_plugin_updater::Builder::new().build())
        .setup(|app| {
            // 先把旧位置的日志搬走，再启动守护循环，免得它先在新位置建出空文件。
            config::migrate_legacy_log();
            let shared = state::Shared::start(app.handle().clone(), config::default_path())?;
            let updater = update::start(app.handle().clone(), shared.clone());
            app.manage(shared);
            app.manage(health::Session::default());
            app.manage(updater);
            tray::setup(app.handle())?;
            Ok(())
        })
        .on_window_event(|window, event| {
            // 关闭按钮只收起窗口，进程留在托盘里继续值守；真正退出走托盘菜单。
            if let tauri::WindowEvent::CloseRequested { api, .. } = event {
                api.prevent_close();
                let _ = window.hide();
            }
        })
        .invoke_handler(tauri::generate_handler![
            commands::snapshot,
            commands::status,
            commands::scan,
            commands::rank,
            commands::probe_endpoints,
            commands::evaluate,
            commands::switch,
            commands::request_tick,
            commands::set_daemon,
            commands::config_get,
            commands::config_save,
            commands::config_reset,
            commands::history,
            commands::diag,
            health::health_run,
            health::health_cancel,
            health::health_history,
            commands::probe_settings,
            commands::traffic_reset,
            commands::traffic_set_router,
            commands::traffic_clear_router,
            commands::traffic_set_router_day,
            commands::traffic_clear_router_day,
            commands::update_check,
            commands::update_install,
        ])
        .run(tauri::generate_context!())
        .expect("启动 WiFiPilot 失败");
}
