// 发布构建不弹控制台窗口；调试构建保留，方便看 sidecar 的输出。
#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

fn main() {
    wifipilot_desktop_lib::run()
}
