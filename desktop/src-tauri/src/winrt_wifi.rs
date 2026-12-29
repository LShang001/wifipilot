//! WinRT 免位置读取当前 WiFi 的 SSID 与配置名。
//!
//! Windows 11 24H2 起 `WlanQueryInterface(current_connection)` 等四个 WLAN API 被纳入位置
//! 权限与任务栏位置指示器管控。微软官方推荐的免位置替代是
//! `WlanConnectionProfileDetails.GetConnectedSsid`：只有当前真正关联的 WLAN profile
//! 返回非空 SSID（未连接的已保存 profile 返回空串），且不依赖互联网是否可达。
//!
//! 不引入 windows crate：从 combase.dll 动态解析 WinRT 入口与 HSTRING 函数，
//! 按 windows-rs 官方绑定定义并经真机验证的 vtable 槽位调用。所有 COM 指针与
//! HSTRING 均由 RAII 守卫释放。

use std::os::raw::c_void;
use std::sync::OnceLock;

#[link(name = "kernel32")]
extern "system" {
    fn LoadLibraryW(name: *const u16) -> *mut c_void;
    fn GetProcAddress(module: *mut c_void, name: *const u8) -> isize;
}

/// 与 Windows GUID 内存布局一致的 16 字节结构，用于传 IID。
#[repr(C)]
struct ComGuid(u32, u16, u16, [u8; 8]);

const IID_ACTIVATION_FACTORY: ComGuid = ComGuid(
    0x0000_0035,
    0x0000,
    0x0000,
    [0xc0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46],
);
const IID_NETWORK_INFORMATION_STATICS: ComGuid = ComGuid(
    0x5074_f851,
    0x950d,
    0x4165,
    [0x9c, 0x15, 0x36, 0x56, 0x19, 0x48, 0x1e, 0xea],
);
const IID_CONNECTION_PROFILE2: ComGuid = ComGuid(
    0xe204_5145,
    0x4c9f,
    0x400c,
    [0x91, 0x50, 0x7e, 0xc7, 0xd6, 0xe2, 0x88, 0x8a],
);

const RO_INIT_MULTITHREADED: u32 = 1;
/// 线程已被别人初始化成 STA：同步 WinRT API 仍可直接用，只是不能改为 MTA、也不需配对 Uninitialize。
const RPC_E_CHANGED_MODE: u32 = 0x8001_0106;
const MAX_PROFILES: u32 = 512;

type RoInitializeFn = unsafe extern "system" fn(u32) -> i32;
type RoUninitializeFn = unsafe extern "system" fn();
type RoGetActivationFactoryFn = unsafe extern "system" fn(*mut c_void, *const ComGuid, *mut *mut c_void) -> i32;
type WindowsCreateStringFn = unsafe extern "system" fn(*const u16, u32, *mut *mut c_void) -> i32;
type WindowsGetStringRawBufferFn = unsafe extern "system" fn(*mut c_void, *mut u32) -> *const u16;
type WindowsDeleteStringFn = unsafe extern "system" fn(*mut c_void) -> i32;

type QueryInterfaceFn = unsafe extern "system" fn(*mut c_void, *const ComGuid, *mut *mut c_void) -> i32;
type ReleaseFn = unsafe extern "system" fn(*mut c_void) -> u32;

struct WinRtApi {
    ro_initialize: RoInitializeFn,
    ro_uninitialize: RoUninitializeFn,
    ro_get_activation_factory: RoGetActivationFactoryFn,
    create_string: WindowsCreateStringFn,
    get_string_raw_buffer: WindowsGetStringRawBufferFn,
    delete_string: WindowsDeleteStringFn,
}

unsafe fn resolve_fn<T: Copy>(module: *mut c_void, name: &[u8]) -> Result<T, String> {
    let ptr = GetProcAddress(module, name.as_ptr());
    if ptr == 0 {
        return Err(format!(
            "combase.dll 找不到导出函数 {}",
            String::from_utf8_lossy(&name[..name.len().saturating_sub(1)])
        ));
    }
    assert_eq!(std::mem::size_of::<T>(), std::mem::size_of::<isize>());
    Ok(std::mem::transmute_copy::<isize, T>(&ptr))
}

impl WinRtApi {
    fn load() -> Result<Self, String> {
        let dll: Vec<u16> = "combase.dll".encode_utf16().chain(std::iter::once(0)).collect();
        let module = unsafe { LoadLibraryW(dll.as_ptr()) };
        if module.is_null() {
            return Err("加载 combase.dll 失败".to_string());
        }
        unsafe {
            Ok(Self {
                ro_initialize: resolve_fn(module, b"RoInitialize\0")?,
                ro_uninitialize: resolve_fn(module, b"RoUninitialize\0")?,
                ro_get_activation_factory: resolve_fn(module, b"RoGetActivationFactory\0")?,
                create_string: resolve_fn(module, b"WindowsCreateString\0")?,
                get_string_raw_buffer: resolve_fn(module, b"WindowsGetStringRawBuffer\0")?,
                delete_string: resolve_fn(module, b"WindowsDeleteString\0")?,
            })
        }
    }

    fn make_hstring(&'static self, s: &str) -> Result<HString, String> {
        let wide: Vec<u16> = s.encode_utf16().collect();
        let mut raw: *mut c_void = std::ptr::null_mut();
        let hr = unsafe { (self.create_string)(wide.as_ptr(), wide.len() as u32, &mut raw) };
        if hr < 0 {
            return Err(format!("WindowsCreateString 失败，HRESULT {hr:#x}"));
        }
        Ok(HString(raw, self))
    }

    fn read_hstring(&self, raw: *mut c_void) -> String {
        if raw.is_null() {
            return String::new();
        }
        let mut len: u32 = 0;
        let ptr = unsafe { (self.get_string_raw_buffer)(raw, &mut len) };
        if ptr.is_null() || len == 0 {
            return String::new();
        }
        let slice = unsafe { std::slice::from_raw_parts(ptr, len as usize) };
        String::from_utf16_lossy(slice)
    }
}

static API: OnceLock<WinRtApi> = OnceLock::new();

fn api() -> Result<&'static WinRtApi, String> {
    if let Some(a) = API.get() {
        return Ok(a);
    }
    let loaded = WinRtApi::load()?;
    let _ = API.set(loaded);
    API.get().ok_or_else(|| "WinRT API 初始化缓存失败".to_string())
}

unsafe fn slot_fn<T: Copy>(obj: *mut c_void, slot: usize) -> T {
    let vtbl = *(obj as *const *const *const c_void);
    let entry = *vtbl.add(slot);
    assert_eq!(std::mem::size_of::<T>(), std::mem::size_of::<*const c_void>());
    std::mem::transmute_copy::<*const c_void, T>(&entry)
}

struct ComPtr(*mut c_void);

impl ComPtr {
    fn as_ptr(&self) -> *mut c_void {
        self.0
    }
}

impl Drop for ComPtr {
    fn drop(&mut self) {
        if !self.0.is_null() {
            unsafe {
                let release: ReleaseFn = slot_fn(self.0, 2);
                release(self.0);
            }
            self.0 = std::ptr::null_mut();
        }
    }
}

struct HString(*mut c_void, &'static WinRtApi);

impl Drop for HString {
    fn drop(&mut self) {
        if !self.0.is_null() {
            unsafe { (self.1.delete_string)(self.0) };
            self.0 = std::ptr::null_mut();
        }
    }
}

unsafe fn query_interface(obj: *mut c_void, iid: &ComGuid) -> Result<ComPtr, String> {
    let qi: QueryInterfaceFn = slot_fn(obj, 0);
    let mut out: *mut c_void = std::ptr::null_mut();
    let hr = qi(obj, iid, &mut out);
    if hr < 0 || out.is_null() {
        return Err(format!("QueryInterface 失败，HRESULT {hr:#x}"));
    }
    Ok(ComPtr(out))
}

fn hresult_err(name: &str, hr: i32) -> String {
    format!("WinRT {name} 失败，HRESULT {hr:#x}")
}

/// 读取指定无线网卡（接口 GUID）当前关联的 `(SSID, 配置名)`。
///
/// - `Ok(Some((ssid, profile)))`：当前已连接该 SSID；
/// - `Ok(None)`：调用成功，但此无线网卡当前没有关联任何 WiFi；
/// - `Err`：WinRT 调用本身失败（调用方应退回其它免位置/兜底途径）。
pub fn connected_profile(adapter_guid: &crate::wifi::Guid) -> Result<Option<(String, String)>, String> {
    let api = api()?;
    let hr = unsafe { (api.ro_initialize)(RO_INIT_MULTITHREADED) };
    if hr < 0 && (hr as u32) != RPC_E_CHANGED_MODE {
        return Err(hresult_err("RoInitialize", hr));
    }
    // S_OK(0) 或 S_FALSE(1) 都增加了一次初始化计数，需要配对 RoUninitialize；
    // RPC_E_CHANGED_MODE 未增加计数，不能调 RoUninitialize。
    let should_uninit = hr >= 0;
    let result = lookup_connected(api, adapter_guid);
    if should_uninit {
        unsafe { (api.ro_uninitialize)() };
    }
    result
}

fn lookup_connected(api: &'static WinRtApi, adapter_guid: &crate::wifi::Guid) -> Result<Option<(String, String)>, String> {
    let class_name = api.make_hstring("Windows.Networking.Connectivity.NetworkInformation")?;
    let mut factory_raw: *mut c_void = std::ptr::null_mut();
    let hr = unsafe { (api.ro_get_activation_factory)(class_name.0, &IID_ACTIVATION_FACTORY, &mut factory_raw) };
    drop(class_name);
    if hr < 0 || factory_raw.is_null() {
        return Err(hresult_err("RoGetActivationFactory", hr));
    }
    let factory = ComPtr(factory_raw);
    let statics = unsafe { query_interface(factory.as_ptr(), &IID_NETWORK_INFORMATION_STATICS) }?;
    drop(factory);

    // INetworkInformationStatics: 槽 6 = GetConnectionProfiles。
    type GetProfilesFn = unsafe extern "system" fn(*mut c_void, *mut *mut c_void) -> i32;
    let mut profiles_raw: *mut c_void = std::ptr::null_mut();
    let hr = unsafe {
        let f: GetProfilesFn = slot_fn(statics.as_ptr(), 6);
        f(statics.as_ptr(), &mut profiles_raw)
    };
    drop(statics);
    if hr < 0 || profiles_raw.is_null() {
        return Err(hresult_err("GetConnectionProfiles", hr));
    }
    let profiles = ComPtr(profiles_raw);

    // IVectorView<ConnectionProfile>: 槽 6 = GetAt，槽 7 = get_Size。
    type GetSizeFn = unsafe extern "system" fn(*mut c_void, *mut u32) -> i32;
    type GetAtFn = unsafe extern "system" fn(*mut c_void, u32, *mut *mut c_void) -> i32;
    let mut count: u32 = 0;
    let hr = unsafe {
        let f: GetSizeFn = slot_fn(profiles.as_ptr(), 7);
        f(profiles.as_ptr(), &mut count)
    };
    if hr < 0 {
        return Err(hresult_err("IVectorView.get_Size", hr));
    }
    if count > MAX_PROFILES {
        return Err(format!("WinRT 返回了异常的配置文件数量 {count}"));
    }

    for i in 0..count {
        let mut item_raw: *mut c_void = std::ptr::null_mut();
        let hr = unsafe {
            let f: GetAtFn = slot_fn(profiles.as_ptr(), 6);
            f(profiles.as_ptr(), i, &mut item_raw)
        };
        if hr < 0 || item_raw.is_null() {
            continue;
        }
        let item = ComPtr(item_raw);

        // IConnectionProfile: 槽 11 = NetworkAdapter。先按网卡 GUID 过滤，避免多块无线网卡拿串。
        type GetNetworkAdapterFn = unsafe extern "system" fn(*mut c_void, *mut *mut c_void) -> i32;
        let mut na_raw: *mut c_void = std::ptr::null_mut();
        let hr_na = unsafe {
            let f: GetNetworkAdapterFn = slot_fn(item.as_ptr(), 11);
            f(item.as_ptr(), &mut na_raw)
        };
        if hr_na >= 0 && !na_raw.is_null() {
            let na = ComPtr(na_raw);
            type GetAdapterIdFn = unsafe extern "system" fn(*mut c_void, *mut c_void) -> i32;
            let mut id_bytes = [0u8; 16];
            let hr_id = unsafe {
                let f: GetAdapterIdFn = slot_fn(na.as_ptr(), 10);
                f(na.as_ptr(), id_bytes.as_mut_ptr() as *mut c_void)
            };
            if hr_id >= 0 && !adapter_guid.matches_bytes(&id_bytes) {
                continue;
            }
        } else {
            continue;
        }

        // IConnectionProfile2: 槽 7 = IsWlanConnectionProfile，槽 9 = WlanConnectionProfileDetails。
        let Ok(cp2) = (unsafe { query_interface(item.as_ptr(), &IID_CONNECTION_PROFILE2) }) else {
            continue;
        };
        let mut is_wlan: u8 = 0;
        let hr_w = unsafe {
            let f: unsafe extern "system" fn(*mut c_void, *mut u8) -> i32 = slot_fn(cp2.as_ptr(), 7);
            f(cp2.as_ptr(), &mut is_wlan)
        };
        if hr_w < 0 || is_wlan == 0 {
            continue;
        }

        let mut details_raw: *mut c_void = std::ptr::null_mut();
        let hr_d = unsafe {
            let f: unsafe extern "system" fn(*mut c_void, *mut *mut c_void) -> i32 =
                slot_fn(cp2.as_ptr(), 9);
            f(cp2.as_ptr(), &mut details_raw)
        };
        if hr_d < 0 || details_raw.is_null() {
            continue;
        }
        let details = ComPtr(details_raw);

        // IWlanConnectionProfileDetails: 槽 6 = GetConnectedSsid（HSTRING）。
        let mut ssid_raw: *mut c_void = std::ptr::null_mut();
        let hr_s = unsafe {
            let f: unsafe extern "system" fn(*mut c_void, *mut *mut c_void) -> i32 =
                slot_fn(details.as_ptr(), 6);
            f(details.as_ptr(), &mut ssid_raw)
        };
        if hr_s < 0 {
            continue;
        }
        let ssid_h = HString(ssid_raw, api);
        let ssid = api.read_hstring(ssid_h.0);
        if ssid.is_empty() {
            // 已保存但未关联的 profile，GetConnectedSsid 返回空串。
            continue;
        }

        // IConnectionProfile: 槽 6 = ProfileName（配置名通常等于 SSID，改过配置名时不同）。
        let mut profile_raw: *mut c_void = std::ptr::null_mut();
        let hr_p = unsafe {
            let f: unsafe extern "system" fn(*mut c_void, *mut *mut c_void) -> i32 =
                slot_fn(item.as_ptr(), 6);
            f(item.as_ptr(), &mut profile_raw)
        };
        let profile = if hr_p >= 0 {
            let ph = HString(profile_raw, api);
            let name = api.read_hstring(ph.0);
            if name.is_empty() { ssid.clone() } else { name }
        } else {
            ssid.clone()
        };

        return Ok(Some((ssid, profile)));
    }

    Ok(None)
}
