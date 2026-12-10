//! 托盘：四态图标、右键菜单、左键显示主窗口。
//!
//! 图标按最近一次评估的健康状态切换，让用户不看窗口也能知道当前网络情况。

use std::sync::Arc;

use tauri::image::Image;
use tauri::menu::{Menu, MenuItem, PredefinedMenuItem};
use tauri::tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent};
use tauri::{AppHandle, Manager};

use crate::policy::Health;
use crate::state::Shared;

/// 托盘菜单项的 id。
const ID_SHOW: &str = "show";
const ID_EVALUATE: &str = "evaluate";
const ID_QUIT: &str = "quit";

/// 四态图标在编译期嵌入，运行时按状态切换。
const ICONS: [(Health, &[u8]); 4] = [
    (Health::Healthy, include_bytes!("../icons/tray-healthy.png")),
    (Health::Degraded, include_bytes!("../icons/tray-degraded.png")),
    (Health::Failed, include_bytes!("../icons/tray-failed.png")),
    (Health::Unknown, include_bytes!("../icons/tray-unknown.png")),
];

fn icon_for(health: Health) -> Option<Image<'static>> {
    ICONS
        .iter()
        .find(|(h, _)| *h == health)
        .and_then(|(_, bytes)| decode_png(bytes))
}

/// 把内嵌的 PNG 解码成 Tauri 需要的 RGBA 图像。
fn decode_png(bytes: &[u8]) -> Option<Image<'static>> {
    let mut decoder = png::Decoder::new(std::io::Cursor::new(bytes));
    decoder.set_transformations(png::Transformations::EXPAND | png::Transformations::STRIP_16);
    let mut reader = decoder.read_info().ok()?;
    let mut buf = vec![0u8; reader.output_buffer_size()];
    let info = reader.next_frame(&mut buf).ok()?;
    let data = &buf[..info.buffer_size()];
    let rgba: Vec<u8> = match info.color_type {
        png::ColorType::Rgba => data.to_vec(),
        png::ColorType::Rgb => data.chunks_exact(3).flat_map(|c| [c[0], c[1], c[2], 255]).collect(),
        png::ColorType::GrayscaleAlpha => {
            data.chunks_exact(2).flat_map(|c| [c[0], c[0], c[0], c[1]]).collect()
        }
        png::ColorType::Grayscale => data.iter().flat_map(|g| [*g, *g, *g, 255]).collect(),
        _ => return None,
    };
    Some(Image::new_owned(rgba, info.width, info.height))
}

/// 建立托盘图标与菜单。
pub fn setup(app: &AppHandle) -> tauri::Result<()> {
    let show = MenuItem::with_id(app, ID_SHOW, "显示主窗口", true, None::<&str>)?;
    let evaluate = MenuItem::with_id(app, ID_EVALUATE, "立即评估", true, None::<&str>)?;
    let quit = MenuItem::with_id(app, ID_QUIT, "退出", true, None::<&str>)?;
    let menu = Menu::with_items(
        app,
        &[
            &show,
            &evaluate,
            &PredefinedMenuItem::separator(app)?,
            &quit,
        ],
    )?;

    let handle = app.clone();
    // 兜底给一个 1×1 透明图标，避免解码失败时托盘建不起来。
    let initial = icon_for(Health::Unknown).unwrap_or_else(|| Image::new_owned(vec![0; 4], 1, 1));
    TrayIconBuilder::with_id("wifipilot-tray")
        .icon(initial)
        .tooltip("WiFiPilot")
        .menu(&menu)
        .show_menu_on_left_click(false)
        .on_menu_event(move |app, event| match event.id().as_ref() {
            ID_SHOW => show_window(app),
            ID_EVALUATE => {
                if let Some(shared) = app.try_state::<Arc<Shared>>() {
                    shared.request_tick();
                }
            }
            ID_QUIT => {
                if let Some(shared) = app.try_state::<Arc<Shared>>() {
                    shared.shutdown();
                } else {
                    app.exit(0);
                }
            }
            _ => {}
        })
        .on_tray_icon_event(move |_tray, event| {
            if let TrayIconEvent::Click {
                button: MouseButton::Left,
                button_state: MouseButtonState::Up,
                ..
            } = event
            {
                show_window(&handle);
            }
        })
        .build(app)?;

    Ok(())
}

/// 显示并聚焦主窗口。
pub fn show_window(app: &AppHandle) {
    if let Some(win) = app.get_webview_window("main") {
        let _ = win.show();
        let _ = win.unminimize();
        let _ = win.set_focus();
    }
}

/// 按健康状态换托盘图标。图标解码失败时保持原样。
pub fn set_health(app: &AppHandle, health: Health) {
    if let Some(tray) = app.tray_by_id("wifipilot-tray") {
        if let Some(icon) = icon_for(health) {
            let _ = tray.set_icon(Some(icon));
        }
        let tip = match health {
            Health::Healthy => "WiFiPilot · 网络正常",
            Health::Degraded => "WiFiPilot · 网络很慢",
            Health::Failed => "WiFiPilot · 网络断开",
            Health::Unknown => "WiFiPilot",
        };
        let _ = tray.set_tooltip(Some(tip));
    }
}
