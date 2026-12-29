//! 无线层：直接调 wlanapi.dll，不经过任何包装库。
//!
//! 位置约束：Windows 11 24H2 起 WlanGetAvailableNetworkList、WlanGetNetworkBssList、
//! WlanQueryInterface(current_connection)、WlanScan 都会触发任务栏「位置正在使用中」指示器。
//! 因此 current() 只用免位置接口：SSID/配置名走 WinRT GetConnectedSsid（winrt_wifi），
//! 信号/频段/速率走 WlanQueryInterface(realtime_connection_quality=19)，任何一步失败
//! 才退回 netsh；绝不退回位置敏感的 WlanQueryInterface(current_connection)。
//!
//! scan() 属于按需扫描（只在断网选网、切换或手动查看时调用），结构体偏移来自真机实测。
//! WLAN_AVAILABLE_NETWORK 在 SSID 之后比 SDK 头文件靠后 4 字节，两套偏移都试，
//! 取字段值合理的那一套；解析不过就退回已保存配置列表，绝不把垃圾数据交给策略层。

use std::os::raw::c_void;
use std::process::Command;
use std::sync::Mutex;
use std::time::{Duration, Instant};

use serde::Serialize;

use crate::netif;
use crate::policy::{Band, Network};

type Handle = isize;

const WLAN_CLIENT_VERSION: u32 = 2;
const OPCODE_RADIO_STATE: u32 = 4;
const OPCODE_REALTIME_QUALITY: u32 = 19;
const CONNECTION_MODE_PROFILE: u32 = 0;
const BSS_TYPE_INFRASTRUCTURE: u32 = 1;
const BSS_TYPE_ANY: u32 = 3;
const RADIO_STATE_ON: u32 = 1;
const FLAG_CONNECTED: u32 = 0x0000_0001;

// WLAN_REALTIME_CONNECTION_QUALITY（opcode 19）：头 24B，链路项从 24 起、步长 272B。
// 步长里的 wlanRateSet 真实定义是 ULONG uRateSetLength + USHORT usRateSet[126] = 256B。
// 字段名叫 ulChannelCenterFrequencyMhz、官方文档文字写 kHz，真机实测给的是 MHz（如 5805），
// 解析时按数值范围兼容两种口径。
const Q_LINKS_OFF: usize = 24;
const Q_LINK_STRIDE: usize = 272;
const Q_LINK_FREQ_OFF: usize = 4;
const MAX_QUALITY_BYTES: usize = 65_536;

// WLAN_AVAILABLE_NETWORK：配置名与 SSID 同样按头文件布局。
const NET_PROFILE_OFF: usize = 0;
const NET_SSID_LEN_OFF: usize = 512;
const NET_SSID_OFF: usize = 516;

// WLAN_BSS_ENTRY：真机核对过，SSID 长度在 +0、SSID 在 +4、BSSID 在 +40、
// RSSI 在 +56、中心频率在 +92。
const BSS_SSID_LEN_OFF: usize = 0;
const BSS_SSID_OFF: usize = 4;
const BSS_BSSID_OFF: usize = 40;
const BSS_TYPE_OFF: usize = 48;
const BSS_PHY_OFF: usize = 52;
const BSS_RSSI_OFF: usize = 56;
const BSS_LINK_OFF: usize = 60;
const BSS_FREQ_OFF: usize = 92;
const BSS_NEED: usize = 96;

const ACTIVE_SCAN_INTERVAL: Duration = Duration::from_secs(30);
const ACTIVE_SCAN_WAIT: Duration = Duration::from_millis(2500);
const MAX_BSS_LIST_BYTES: usize = 1 << 20;

#[repr(C)]
#[derive(Clone, Copy, PartialEq, Eq)]
pub struct Guid {
    data1: u32,
    data2: u16,
    data3: u16,
    data4: [u8; 8],
}

impl Guid {
    fn to_string(&self) -> String {
        format!(
            "{{{:08x}-{:04x}-{:04x}-{:02x}{:02x}-{:02x}{:02x}{:02x}{:02x}{:02x}{:02x}}}",
            self.data1,
            self.data2,
            self.data3,
            self.data4[0],
            self.data4[1],
            self.data4[2],
            self.data4[3],
            self.data4[4],
            self.data4[5],
            self.data4[6],
            self.data4[7]
        )
    }

    /// 按 Windows GUID 的小端内存布局与 16 字节缓冲比较。
    pub(crate) fn matches_bytes(&self, bytes: &[u8; 16]) -> bool {
        self.data1.to_le_bytes().as_slice() == &bytes[0..4]
            && self.data2.to_le_bytes().as_slice() == &bytes[4..6]
            && self.data3.to_le_bytes().as_slice() == &bytes[6..8]
            && self.data4.as_slice() == &bytes[8..16]
    }
}

#[repr(C)]
struct InterfaceInfo {
    guid: Guid,
    description: [u16; 256],
    state: u32,
}

#[repr(C)]
struct InterfaceInfoList {
    number_of_items: u32,
    index: u32,
    items: [InterfaceInfo; 1],
}

#[repr(C)]
struct ProfileInfo {
    name: [u16; 256],
    flags: u32,
}

#[repr(C)]
struct ProfileInfoList {
    number_of_items: u32,
    index: u32,
    items: [ProfileInfo; 1],
}

#[repr(C)]
struct ConnectionParameters {
    connection_mode: u32,
    profile: *const u16,
    dot11_ssid: *const u8,
    desired_bssid_list: *const u8,
    bssid_type: u32,
    flags: u32,
}

#[repr(C)]
#[derive(Clone, Copy)]
struct PhyRadioState {
    phy_index: u32,
    hardware_radio_state: u32,
    software_radio_state: u32,
}

#[repr(C)]
struct RadioState {
    number_of_phys: u32,
    phy: [PhyRadioState; 1],
}

#[link(name = "wlanapi")]
extern "system" {
    fn WlanOpenHandle(client_version: u32, reserved: u32, negotiated: *mut u32, handle: *mut Handle) -> u32;
    fn WlanCloseHandle(handle: Handle, reserved: u32) -> u32;
    fn WlanEnumInterfaces(handle: Handle, reserved: u32, list: *mut *mut InterfaceInfoList) -> u32;
    fn WlanGetAvailableNetworkList(
        handle: Handle,
        guid: *const Guid,
        flags: u32,
        reserved: u32,
        list: *mut *mut u8,
    ) -> u32;
    fn WlanGetNetworkBssList(
        handle: Handle,
        guid: *const Guid,
        ssid: *const u8,
        bss_type: u32,
        security_enabled: i32,
        reserved: *mut c_void,
        list: *mut *mut u8,
    ) -> u32;
    fn WlanGetProfileList(handle: Handle, guid: *const Guid, reserved: u32, list: *mut *mut ProfileInfoList) -> u32;
    fn WlanQueryInterface(
        handle: Handle,
        guid: *const Guid,
        opcode: u32,
        reserved: u32,
        size: *mut u32,
        data: *mut *mut u8,
        wlan_phy: *mut u32,
    ) -> u32;
    fn WlanSetInterface(
        handle: Handle,
        guid: *const Guid,
        opcode: u32,
        size: u32,
        data: *const u8,
        reserved: *mut c_void,
    ) -> u32;
    fn WlanConnect(handle: Handle, guid: *const Guid, params: *const ConnectionParameters, reserved: *mut c_void) -> u32;
    fn WlanDisconnect(handle: Handle, guid: *const Guid, reserved: *mut c_void) -> u32;
    fn WlanScan(handle: Handle, guid: *const Guid, ssid: *const u8, ie: *const u8, reserved: *mut c_void) -> u32;
    fn WlanFreeMemory(mem: *mut c_void);
}

/// 可用网络列表的步长与 SSID 之后字段的偏移。
#[derive(Clone, Copy)]
struct NetLayout {
    stride: usize,
    signal: usize,
    flags: usize,
}

const NET_LAYOUTS: [NetLayout; 2] = [
    NetLayout { stride: 628, signal: 604, flags: 620 }, // 当前 Windows 版本
    NetLayout { stride: 624, signal: 600, flags: 616 }, // SDK 头文件布局
];

/// 无线网卡信息。
#[derive(Debug, Clone, Serialize)]
pub struct AdapterInfo {
    pub description: String,
    pub guid: String,
    pub state: u32,
}

/// 当前连接。
#[derive(Debug, Clone, Default, Serialize)]
pub struct Connection {
    pub connected: bool,
    pub ssid: String,
    pub signal: i32,
    pub rx_rate_kbps: u32,
    pub tx_rate_kbps: u32,
    pub profile: String,
    /// 当前 SSID 最强接入点的频段。
    pub band: Band,
}

/// 一次扫描的结果。
#[derive(Debug, Clone, Default)]
pub struct ScanResult {
    pub networks: Vec<Network>,
    /// false 表示列不出附近网络，只有已保存配置。
    pub visible: bool,
}

struct Session {
    handle: Handle,
    guid: Guid,
}

impl Session {
    fn close(&self) {
        unsafe {
            WlanCloseHandle(self.handle, 0);
        }
    }
}

/// wlanapi 实现。切换走 WlanConnect，既不需要定位服务也不需要提权。
pub struct Windows {
    /// 按网卡描述做不区分大小写的子串匹配；为空表示取第一个网卡。
    interface_match: String,
    last_scan: Mutex<Option<Instant>>,
    /// 扫描时读到的「SSID → 配置名」。WlanConnect 要的是配置名，多数机器上两者相同，
    /// 但用户在系统里改过配置名时不同，不能想当然拿 SSID 当配置名。
    profile_by_ssid: Mutex<std::collections::HashMap<String, String>>,
}

impl Windows {
    pub fn new(interface_match: &str) -> Windows {
        Windows {
            interface_match: interface_match.to_string(),
            last_scan: Mutex::new(None),
            profile_by_ssid: Mutex::new(std::collections::HashMap::new()),
        }
    }

    fn open(&self) -> Result<Session, String> {
        let mut negotiated: u32 = 0;
        let mut handle: Handle = 0;
        let rc = unsafe { WlanOpenHandle(WLAN_CLIENT_VERSION, 0, &mut negotiated, &mut handle) };
        if rc != 0 {
            return Err(format!("WlanOpenHandle 失败，错误码 {rc}"));
        }

        let mut list: *mut InterfaceInfoList = std::ptr::null_mut();
        let rc = unsafe { WlanEnumInterfaces(handle, 0, &mut list) };
        if rc != 0 || list.is_null() {
            unsafe { WlanCloseHandle(handle, 0) };
            return Err(format!("WlanEnumInterfaces 失败，错误码 {rc}"));
        }

        let result = unsafe {
            let l = &*list;
            if l.number_of_items == 0 {
                Err("没有找到无线网卡".to_string())
            } else {
                let base = std::ptr::addr_of!(l.items[0]) as *const u8;
                let stride = std::mem::size_of::<InterfaceInfo>();
                let want = self.interface_match.to_lowercase();
                let mut found = None;
                for i in 0..l.number_of_items as usize {
                    let item = &*(base.add(i * stride) as *const InterfaceInfo);
                    let desc = utf16_array_string(&item.description);
                    if !want.is_empty() && !desc.to_lowercase().contains(&want) {
                        continue;
                    }
                    found = Some(Session { handle, guid: item.guid });
                    break;
                }
                match found {
                    Some(s) => Ok(s),
                    None => Err(format!("没有匹配「{}」的无线网卡", self.interface_match)),
                }
            }
        };
        unsafe { WlanFreeMemory(list as *mut c_void) };

        match result {
            Ok(s) => Ok(s),
            Err(e) => {
                unsafe { WlanCloseHandle(handle, 0) };
                Err(e)
            }
        }
    }

    /// 列出所有无线网卡。
    pub fn selected_guid(&self) -> Result<String, String> {
        let session = self.open()?;
        let guid = session.guid.to_string();
        session.close();
        Ok(guid)
    }

    pub fn adapters(&self) -> Result<Vec<AdapterInfo>, String> {
        let mut negotiated: u32 = 0;
        let mut handle: Handle = 0;
        let rc = unsafe { WlanOpenHandle(WLAN_CLIENT_VERSION, 0, &mut negotiated, &mut handle) };
        if rc != 0 {
            return Err(format!("WlanOpenHandle 失败，错误码 {rc}"));
        }

        let mut list: *mut InterfaceInfoList = std::ptr::null_mut();
        let rc = unsafe { WlanEnumInterfaces(handle, 0, &mut list) };
        if rc != 0 || list.is_null() {
            unsafe { WlanCloseHandle(handle, 0) };
            return Err(format!("WlanEnumInterfaces 失败，错误码 {rc}"));
        }

        let out = unsafe {
            let l = &*list;
            let base = std::ptr::addr_of!(l.items[0]) as *const u8;
            let stride = std::mem::size_of::<InterfaceInfo>();
            let mut out = Vec::with_capacity(l.number_of_items as usize);
            for i in 0..l.number_of_items as usize {
                let item = &*(base.add(i * stride) as *const InterfaceInfo);
                out.push(AdapterInfo {
                    description: utf16_array_string(&item.description),
                    guid: item.guid.to_string(),
                    state: item.state,
                });
            }
            out
        };

        unsafe {
            WlanFreeMemory(list as *mut c_void);
            WlanCloseHandle(handle, 0);
        }
        Ok(out)
    }

    /// 列出附近网络。Windows 拒绝扫描（定位服务关闭）时退回已保存配置，
    /// 故障转移只切已保存的网络，所以这仍然够用。
    pub fn scan(&self) -> Result<ScanResult, String> {
        let s = self.open()?;

        self.maybe_trigger_scan(&s);

        let mut list: *mut u8 = std::ptr::null_mut();
        let rc = unsafe {
            WlanGetAvailableNetworkList(s.handle, &s.guid, 0, 0, &mut list)
        };
        if rc != 0 || list.is_null() {
            s.close();
            return self.profile_fallback();
        }

        let result = unsafe {
            let hdr = std::slice::from_raw_parts(list, 8);
            let count = u32::from_le_bytes([hdr[0], hdr[1], hdr[2], hdr[3]]) as usize;
            if count == 0 || count > 512 {
                Ok(ScanResult { networks: Vec::new(), visible: true })
            } else {
                let base = list.add(8);
                match pick_net_layout(base, count) {
                    None => Err(()),
                    Some(layout) => {
                        let need = layout.flags + 4;
                        let mut by_ssid: std::collections::HashMap<String, Network> = std::collections::HashMap::new();
                        let mut order: Vec<String> = Vec::new();
                        let mut found_profiles: std::collections::HashMap<String, String> =
                            std::collections::HashMap::new();
                        for i in 0..count {
                            let entry = std::slice::from_raw_parts(base.add(i * layout.stride), need);
                            let Some(ssid) = ssid_at(entry, NET_SSID_LEN_OFF, NET_SSID_OFF) else {
                                // 步长对不上了，保留已经解析出的部分。
                                break;
                            };
                            let mut signal = u32_at(entry, layout.signal) as i32;
                            if signal > 100 {
                                signal = 100;
                            }
                            let profile = utf16_at(entry, NET_PROFILE_OFF, 256);
                            let saved = !profile.is_empty();
                            if saved {
                                found_profiles.insert(ssid.clone(), profile);
                            }
                            let connected = u32_at(entry, layout.flags) & FLAG_CONNECTED != 0;
                            match by_ssid.get_mut(&ssid) {
                                Some(existing) => {
                                    if signal > existing.signal {
                                        existing.signal = signal;
                                    }
                                    existing.saved = existing.saved || saved;
                                    existing.connected = existing.connected || connected;
                                }
                                None => {
                                    by_ssid.insert(
                                        ssid.clone(),
                                        Network {
                                            ssid: ssid.clone(),
                                            signal,
                                            band: Band::Unknown,
                                            saved,
                                            connected,
                                            hotspot: false,
                                            metered: false,
                                            over_quota: false,
                                        },
                                    );
                                    order.push(ssid);
                                }
                            }
                        }
                        let bands = bss_bands(&s);
                        *self.profile_by_ssid.lock().unwrap() = found_profiles;
                        let networks = order
                            .into_iter()
                            .map(|ssid| {
                                let mut n = by_ssid.remove(&ssid).unwrap();
                                if let Some(band) = bands.get(&ssid) {
                                    n.band = *band;
                                }
                                n
                            })
                            .collect();
                        Ok(ScanResult { networks, visible: true })
                    }
                }
            }
        };

        unsafe { WlanFreeMemory(list as *mut c_void) };
        s.close();

        match result {
            Ok(r) => Ok(r),
            // 未知布局：绝不把垃圾交给策略层，已保存配置足够维持故障转移。
            Err(()) => self.profile_fallback(),
        }
    }

    fn profile_fallback(&self) -> Result<ScanResult, String> {
        let nets = self.profiles_as_networks()?;
        Ok(ScanResult { networks: nets, visible: false })
    }

    /// 让网卡扫一遍所有信道。已关联的网卡会压制后台扫描，不主动触发的话
    /// 列表可能一直停在当前网络。
    fn maybe_trigger_scan(&self, s: &Session) {
        let due = {
            let last = self.last_scan.lock().unwrap();
            match *last {
                Some(t) => t.elapsed() > ACTIVE_SCAN_INTERVAL,
                None => true,
            }
        };
        if !due {
            return;
        }
        let rc = unsafe {
            WlanScan(s.handle, &s.guid, std::ptr::null(), std::ptr::null(), std::ptr::null_mut())
        };
        if rc != 0 {
            // 扫描被拒（网卡忙、定位服务关闭）：不记时间、不白等 2.5 秒，
            // 下一轮还会再试，而不是把 30 秒窗口白白用掉。
            return;
        }
        *self.last_scan.lock().unwrap() = Some(Instant::now());
        std::thread::sleep(ACTIVE_SCAN_WAIT);
    }

    /// 当前连接（免位置）。WinRT 读取失败时退回 netsh；未关联 WiFi 时直接返回默认空连接。
    pub fn current(&self) -> Result<Connection, String> {
        match self.current_without_location() {
            Ok(conn) => Ok(conn),
            Err(_) => self.current_via_netsh(),
        }
    }

    fn current_without_location(&self) -> Result<Connection, String> {
        let s = self.open()?;
        let profile = crate::winrt_wifi::connected_profile(&s.guid);
        let quality = query_realtime_quality(&s)
            .ok()
            .and_then(|b| parse_realtime_quality(&b));
        s.close();

        let Some((ssid, profile_name)) = profile? else {
            return Ok(Connection::default());
        };
        if !profile_name.is_empty() {
            self.profile_by_ssid
                .lock()
                .unwrap()
                .insert(ssid.clone(), profile_name.clone());
        }
        if let Some(q) = quality {
            return Ok(Connection {
                connected: true,
                ssid,
                signal: q.signal,
                rx_rate_kbps: q.rx_rate_kbps,
                tx_rate_kbps: q.tx_rate_kbps,
                profile: profile_name,
                band: q.band,
            });
        }
        // 老驱动不支持 opcode 19 时，用 netsh 补信号/频段/速率；SSID 与配置名仍以 WinRT 为准。
        let fallback = self.current_via_netsh().unwrap_or_default();
        Ok(Connection {
            connected: true,
            ssid,
            signal: fallback.signal,
            rx_rate_kbps: fallback.rx_rate_kbps,
            tx_rate_kbps: fallback.tx_rate_kbps,
            profile: profile_name,
            band: fallback.band,
        })
    }

    fn current_via_netsh(&self) -> Result<Connection, String> {
        let text = run_netsh(&["wlan", "show", "interfaces"])?;
        Ok(parse_netsh_interfaces(&text, &self.interface_match))
    }

    /// 已保存的配置列表。
    pub fn profiles(&self) -> Result<Vec<String>, String> {
        let s = self.open()?;
        let mut list: *mut ProfileInfoList = std::ptr::null_mut();
        let rc = unsafe { WlanGetProfileList(s.handle, &s.guid, 0, &mut list) };
        if rc != 0 || list.is_null() {
            s.close();
            return Err(format!("WlanGetProfileList 失败，错误码 {rc}"));
        }
        let out = unsafe {
            let l = &*list;
            let base = std::ptr::addr_of!(l.items[0]) as *const u8;
            let stride = std::mem::size_of::<ProfileInfo>();
            let mut out = Vec::with_capacity(l.number_of_items as usize);
            for i in 0..l.number_of_items as usize {
                let item = &*(base.add(i * stride) as *const ProfileInfo);
                let name = utf16_array_string(&item.name);
                if !name.is_empty() {
                    out.push(name);
                }
            }
            out
        };
        unsafe { WlanFreeMemory(list as *mut c_void) };
        s.close();
        Ok(out)
    }

    fn profiles_as_networks(&self) -> Result<Vec<Network>, String> {
        let profiles = self.profiles()?;
        let cur = self.current().unwrap_or_default();
        Ok(profiles
            .into_iter()
            .map(|p| Network {
                connected: cur.connected && cur.ssid == p,
                saved: true,
                ssid: p,
                signal: 0,
                band: Band::Unknown,
                hotspot: false,
                metered: false,
                over_quota: false,
            })
            .collect())
    }

    /// 请求系统关联到一个已保存的配置。
    ///
    /// WlanConnect 要的是「配置名」而不是 SSID。扫描时读到过真实配置名就用它，
    /// 没读到（还没扫过）才退回把 SSID 当配置名——两者不同的网络以前会一直连不上。
    pub fn connect(&self, ssid: &str) -> Result<(), String> {
        let profile_name = self
            .profile_by_ssid
            .lock()
            .unwrap()
            .get(ssid)
            .filter(|p| !p.is_empty())
            .cloned()
            .unwrap_or_else(|| ssid.to_string());
        let s = self.open()?;
        let profile: Vec<u16> = profile_name.encode_utf16().chain(std::iter::once(0)).collect();
        let params = ConnectionParameters {
            connection_mode: CONNECTION_MODE_PROFILE,
            profile: profile.as_ptr(),
            dot11_ssid: std::ptr::null(),
            desired_bssid_list: std::ptr::null(),
            bssid_type: BSS_TYPE_INFRASTRUCTURE,
            flags: 0,
        };
        let rc = unsafe { WlanConnect(s.handle, &s.guid, &params, std::ptr::null_mut()) };
        s.close();
        if rc != 0 {
            return Err(format!(
                "WlanConnect({ssid}，配置名 {profile_name}) 失败，错误码 {rc}"
            ));
        }
        Ok(())
    }

    /// 断开当前连接。
    pub fn disconnect(&self) -> Result<(), String> {
        let s = self.open()?;
        let rc = unsafe { WlanDisconnect(s.handle, &s.guid, std::ptr::null_mut()) };
        s.close();
        if rc != 0 {
            return Err(format!("WlanDisconnect 失败，错误码 {rc}"));
        }
        Ok(())
    }

    /// 无线射频是否打开。
    pub fn radio_on(&self) -> Result<bool, String> {
        let s = self.open()?;
        let mut data: *mut u8 = std::ptr::null_mut();
        let mut size: u32 = 0;
        let rc = unsafe {
            WlanQueryInterface(
                s.handle,
                &s.guid,
                OPCODE_RADIO_STATE,
                0,
                &mut size,
                &mut data,
                std::ptr::null_mut(),
            )
        };
        if rc != 0 || data.is_null() {
            s.close();
            return Err(format!("WlanQueryInterface(radio_state) 失败，错误码 {rc}"));
        }
        // 按返回长度校验，别信 number_of_phys：字段被污染时越界读是未定义行为。
        let on = unsafe {
            let rs = &*(data as *const RadioState);
            let phys = rs.number_of_phys as usize;
            let stride = std::mem::size_of::<PhyRadioState>();
            let need = 4 + stride * phys.max(1);
            if phys == 0 || phys > 8 || (size as usize) < need {
                false
            } else {
                let base = std::ptr::addr_of!(rs.phy[0]) as *const u8;
                let mut on = false;
                for i in 0..phys {
                    let st = &*(base.add(i * stride) as *const PhyRadioState);
                    if st.hardware_radio_state == RADIO_STATE_ON
                        && st.software_radio_state == RADIO_STATE_ON
                    {
                        on = true;
                        break;
                    }
                }
                on
            }
        };
        unsafe { WlanFreeMemory(data as *mut c_void) };
        s.close();
        Ok(on)
    }

    /// 打开无线射频。先试 WlanSetInterface（不需要提权），失败再走 netsh（需要提权）。
    pub fn turn_on(&self) -> Result<(), String> {
        let s = self.open()?;
        let st = RadioState {
            number_of_phys: 1,
            phy: [PhyRadioState {
                phy_index: 0,
                hardware_radio_state: RADIO_STATE_ON,
                software_radio_state: RADIO_STATE_ON,
            }],
        };
        let rc = unsafe {
            WlanSetInterface(
                s.handle,
                &s.guid,
                OPCODE_RADIO_STATE,
                std::mem::size_of::<RadioState>() as u32,
                &st as *const RadioState as *const u8,
                std::ptr::null_mut(),
            )
        };
        if rc == 0 {
            s.close();
            return Ok(());
        }

        let guid = s.guid.to_string();
        s.close();
        let name = match netif::find_by_guid(&guid) {
            Some(na) => na.friendly_name,
            None => {
                return Err(format!(
                    "WlanSetInterface(radio_state) 失败，错误码 {rc}，且拿不到网卡名称"
                ))
            }
        };
        if name.is_empty() {
            return Err(format!(
                "WlanSetInterface(radio_state) 失败，错误码 {rc}，且拿不到网卡名称"
            ));
        }
        let name_arg = format!("name={name}");
        run_netsh(&["interface", "set", "interface", &name_arg, "admin=enabled"]).map_err(|e| {
            format!("WlanSetInterface 失败（错误码 {rc}），netsh 无法启用 {name}（可能需要管理员权限）：{e}")
        })?;
        Ok(())
    }
}

/// wlan_intf_opcode_realtime_connection_quality（19）：微软文档明确不含位置敏感字段、不需要位置权限。
fn query_realtime_quality(s: &Session) -> Result<Vec<u8>, String> {
    let mut data: *mut u8 = std::ptr::null_mut();
    let mut size: u32 = 0;
    let rc = unsafe {
        WlanQueryInterface(
            s.handle,
            &s.guid,
            OPCODE_REALTIME_QUALITY,
            0,
            &mut size,
            &mut data,
            std::ptr::null_mut(),
        )
    };
    if rc != 0 || data.is_null() {
        return Err(format!("WlanQueryInterface(realtime_connection_quality) 失败，错误码 {rc}"));
    }
    if size < Q_LINKS_OFF as u32 || size as usize > MAX_QUALITY_BYTES {
        unsafe { WlanFreeMemory(data as *mut c_void) };
        return Err(format!("WlanQueryInterface(19) 返回了不合理的长度 {size}"));
    }
    // 先拷贝再释放：调用方绝不读 Windows 拥有的内存。
    let out = unsafe { std::slice::from_raw_parts(data, size as usize).to_vec() };
    unsafe { WlanFreeMemory(data as *mut c_void) };
    Ok(out)
}

struct QualityInfo {
    signal: i32,
    rx_rate_kbps: u32,
    tx_rate_kbps: u32,
    band: Band,
}

fn parse_realtime_quality(b: &[u8]) -> Option<QualityInfo> {
    if b.len() < Q_LINKS_OFF {
        return None;
    }
    let signal = u32_at(b, 4);
    if signal > 100 {
        return None;
    }
    let rx = u32_at(b, 8);
    let tx = u32_at(b, 12);
    if !plausible_rate(rx) || !plausible_rate(tx) {
        return None;
    }
    let num_links = u32_at(b, 20) as usize;
    let mut band = Band::Unknown;
    if num_links > 0 && num_links <= 16 {
        for i in 0..num_links {
            let off = Q_LINKS_OFF + i * Q_LINK_STRIDE + Q_LINK_FREQ_OFF;
            if off + 4 > b.len() {
                break;
            }
            let freq = u32_at(b, off);
            let khz = if freq > 0 && freq < 100_000 { freq * 1000 } else { freq };
            let candidate = band_from_frequency(khz);
            if candidate != Band::Unknown {
                band = candidate;
                break;
            }
        }
    }
    Some(QualityInfo {
        signal: signal as i32,
        rx_rate_kbps: rx,
        tx_rate_kbps: tx,
        band,
    })
}

/// 把每个可见 SSID 映射到它最强接入点的频段。
fn bss_bands(s: &Session) -> std::collections::HashMap<String, Band> {
    let mut out: std::collections::HashMap<String, Band> = std::collections::HashMap::new();
    let mut best: std::collections::HashMap<String, i32> = std::collections::HashMap::new();

    // SSID 传 NULL 表示要全部网络。当前版本上按 SSID 过滤并关掉安全标志会返回空，
    // 所以两种安全设置轮流试。
    for secured in [1i32, 0] {
        let mut list: *mut u8 = std::ptr::null_mut();
        let rc = unsafe {
            WlanGetNetworkBssList(
                s.handle,
                &s.guid,
                std::ptr::null(),
                BSS_TYPE_ANY,
                secured,
                std::ptr::null_mut(),
                &mut list,
            )
        };
        if rc != 0 || list.is_null() {
            continue;
        }
        unsafe {
            let hdr = std::slice::from_raw_parts(list, 8);
            let total = u32::from_le_bytes([hdr[0], hdr[1], hdr[2], hdr[3]]) as usize;
            if total > 8 && total <= MAX_BSS_LIST_BYTES {
                let buf = std::slice::from_raw_parts(list, total);
                let mut off = 8usize;
                while off + BSS_NEED <= total {
                    if let Some((ssid, rssi, freq)) = bss_entry_at(&buf[off..]) {
                        if let Some(prev) = best.get(&ssid) {
                            if *prev >= rssi {
                                off += 4;
                                continue;
                            }
                        }
                        best.insert(ssid.clone(), rssi);
                        out.insert(ssid, band_from_frequency(freq));
                    }
                    off += 4;
                }
            }
            WlanFreeMemory(list as *mut c_void);
        }
        if !out.is_empty() {
            break;
        }
    }
    out
}

fn band_from_frequency(khz: u32) -> Band {
    match khz {
        5_925_000..=7_125_000 => Band::Ghz6,
        4_900_000..=5_900_000 => Band::Ghz5,
        2_400_000..=2_500_000 => Band::Ghz24,
        _ => Band::Unknown,
    }
}

/// 在缓冲区里按形状识别一个 WLAN_BSS_ENTRY。BSS 列表里塞着变长的信息元素，
/// 不能按固定步长走，只能在 Windows 报告的缓冲区范围内靠固定部分的形状认出来。
fn bss_entry_at(b: &[u8]) -> Option<(String, i32, u32)> {
    if b.len() < BSS_NEED {
        return None;
    }
    let n = u32_at(b, BSS_SSID_LEN_OFF) as usize;
    if n == 0 || n > 32 || BSS_SSID_OFF + n > b.len() {
        return None;
    }
    let raw = &b[BSS_SSID_OFF..BSS_SSID_OFF + n];
    if raw.iter().any(|c| *c < 0x20) {
        return None;
    }
    let bssid = &b[BSS_BSSID_OFF..BSS_BSSID_OFF + 6];
    if bssid.iter().all(|c| *c == 0) {
        return None;
    }
    let t = u32_at(b, BSS_TYPE_OFF);
    if t == 0 || t > 2 {
        return None;
    }
    if u32_at(b, BSS_PHY_OFF) > 16 {
        return None;
    }
    let r = u32_at(b, BSS_RSSI_OFF) as i32;
    if r > 0 || r < -120 {
        return None;
    }
    if u32_at(b, BSS_LINK_OFF) > 100 {
        return None;
    }
    let f = u32_at(b, BSS_FREQ_OFF);
    if band_from_frequency(f) == Band::Unknown {
        return None;
    }
    Some((String::from_utf8_lossy(raw).to_string(), r, f))
}

fn u32_at(b: &[u8], off: usize) -> u32 {
    if off + 4 > b.len() {
        return 0;
    }
    u32::from_le_bytes([b[off], b[off + 1], b[off + 2], b[off + 3]])
}

fn utf16_at(b: &[u8], off: usize, max_chars: usize) -> String {
    if off >= b.len() {
        return String::new();
    }
    let mut u = Vec::with_capacity(max_chars);
    for i in 0..max_chars {
        let p = off + 2 * i;
        if p + 2 > b.len() {
            break;
        }
        let c = u16::from_le_bytes([b[p], b[p + 1]]);
        if c == 0 {
            break;
        }
        u.push(c);
    }
    String::from_utf16_lossy(&u)
}

fn utf16_array_string(a: &[u16; 256]) -> String {
    let end = a.iter().position(|c| *c == 0).unwrap_or(a.len());
    String::from_utf16_lossy(&a[..end])
}

/// 读指定偏移上的 DOT11_SSID，并判断它像不像真 SSID——布局是否选对就靠这个。
fn ssid_at(b: &[u8], len_off: usize, data_off: usize) -> Option<String> {
    let n = u32_at(b, len_off) as usize;
    if n == 0 || n > 32 || data_off + n > b.len() {
        return None;
    }
    let raw = &b[data_off..data_off + n];
    if raw.iter().all(|c| *c == 0) {
        return None;
    }
    Some(String::from_utf8_lossy(raw).to_string())
}

fn plausible_rate(kbps: u32) -> bool {
    kbps == 0 || (1000..=10_000_000).contains(&kbps)
}

fn net_entry_valid(entry: &[u8], l: &NetLayout) -> bool {
    if ssid_at(entry, NET_SSID_LEN_OFF, NET_SSID_OFF).is_none() {
        return false;
    }
    u32_at(entry, l.signal) <= 100
}

/// 只用列表的头两条校验候选布局，避免错误步长走得太远。
unsafe fn pick_net_layout(base: *const u8, count: usize) -> Option<NetLayout> {
    let probe = count.min(2);
    for l in NET_LAYOUTS {
        let need = l.flags + 4;
        let mut ok = true;
        for i in 0..probe {
            let entry = std::slice::from_raw_parts(base.add(i * l.stride), need);
            if !net_entry_valid(entry, &l) {
                ok = false;
                break;
            }
        }
        if ok {
            return Some(l);
        }
    }
    None
}

/// 跑一次 netsh 并把输出按 UTF-8 读回来。
///
/// 直接 `Command::new("netsh")` 有两个坑：中文系统上输出是 OEM 代码页（GBK），
/// 按 UTF-8 解码会把中文 SSID 变成乱码；发布构建是 windows 子系统，起子进程会闪黑框。
/// 这里统一走 `cmd /c chcp 65001` 并隐藏窗口。
fn run_netsh(args: &[&str]) -> Result<String, String> {
    use std::os::windows::process::CommandExt;
    const CREATE_NO_WINDOW: u32 = 0x0800_0000;
    let mut line = String::from("chcp 65001>nul && netsh");
    for a in args {
        line.push(' ');
        line.push_str(a);
    }
    let out = Command::new("cmd")
        .args(["/c", &line])
        .creation_flags(CREATE_NO_WINDOW)
        .output()
        .map_err(|e| format!("运行 netsh 失败：{e}"))?;
    if !out.status.success() {
        return Err(format!(
            "netsh 退出码 {:?}：{}",
            out.status.code(),
            String::from_utf8_lossy(&out.stdout).trim()
        ));
    }
    Ok(String::from_utf8_lossy(&out.stdout).to_string())
}

/// 解析 `netsh wlan show interfaces` 的输出。
///
/// 中文系统的键名是「名称 / 描述 / 信号 / 配置文件」，英文系统是 Name / Description /
/// Signal / Profile，两套都认；多网卡时优先选描述匹配 interface_match 的那一块，
/// 而不是取输出里最后一个匹配行。
fn parse_netsh_interfaces(text: &str, interface_match: &str) -> Connection {
    #[derive(Default)]
    struct Block {
        desc: String,
        ssid: String,
        signal: i32,
        profile: String,
        band: Band,
    }

    let mut blocks: Vec<Block> = Vec::new();
    let mut cur = Block::default();
    let mut started = false;
    for raw in text.lines() {
        let line = raw.trim();
        let Some((k, v)) = line.split_once(':') else {
            continue;
        };
        let key = k.trim().to_lowercase();
        let val = v.trim();
        let is_name = key == "name" || key == "名称";
        if is_name && started {
            blocks.push(std::mem::take(&mut cur));
        }
        if is_name {
            started = true;
        }
        match key.as_str() {
            "description" | "描述" => cur.desc = val.to_string(),
            "ssid" => cur.ssid = val.to_string(),
            "signal" | "信号" => cur.signal = parse_percent(val),
            "profile" | "配置文件" => cur.profile = val.to_string(),
            "band" | "频带" => cur.band = parse_band(val),
            _ => {}
        }
    }
    if started {
        blocks.push(cur);
    }

    let want = interface_match.to_lowercase();
    let pick = blocks
        .iter()
        .find(|b| !want.is_empty() && b.desc.to_lowercase().contains(&want))
        .or_else(|| blocks.iter().find(|b| !b.ssid.is_empty()))
        .or_else(|| blocks.first());
    match pick {
        Some(b) => Connection {
            connected: !b.ssid.is_empty(),
            ssid: b.ssid.clone(),
            signal: b.signal,
            band: b.band,
            profile: b.profile.clone(),
            ..Connection::default()
        },
        None => Connection::default(),
    }
}

fn parse_percent(s: &str) -> i32 {
    s.trim().trim_end_matches('%').trim().parse::<i32>().unwrap_or(0)
}

fn parse_band(s: &str) -> Band {
    let compact: String = s.chars().filter(|c| !c.is_whitespace()).collect();
    match compact.to_ascii_lowercase().as_str() {
        "2.4ghz" => Band::Ghz24,
        "5ghz" => Band::Ghz5,
        "6ghz" => Band::Ghz6,
        _ => Band::Unknown,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn band_from_frequency_maps_known_ranges() {
        assert_eq!(band_from_frequency(2_412_000), Band::Ghz24);
        assert_eq!(band_from_frequency(5_180_000), Band::Ghz5);
        assert_eq!(band_from_frequency(6_125_000), Band::Ghz6);
        assert_eq!(band_from_frequency(1_000_000), Band::Unknown);
    }

    #[test]
    fn ssid_at_rejects_implausible_values() {
        let mut b = vec![0u8; 64];
        b[0..4].copy_from_slice(&5u32.to_le_bytes());
        b[4..9].copy_from_slice(b"Hello");
        assert_eq!(ssid_at(&b, 0, 4).as_deref(), Some("Hello"));

        // 长度为 0
        assert!(ssid_at(&b, 8, 12).is_none());
        // 长度超过 32
        b[0..4].copy_from_slice(&40u32.to_le_bytes());
        assert!(ssid_at(&b, 0, 4).is_none());
    }

    #[test]
    fn ssid_at_rejects_all_zero_payload() {
        let mut b = vec![0u8; 64];
        b[0..4].copy_from_slice(&4u32.to_le_bytes());
        assert!(ssid_at(&b, 0, 4).is_none());
    }

    #[test]
    fn parse_percent_handles_suffix_and_garbage() {
        assert_eq!(parse_percent("87%"), 87);
        assert_eq!(parse_percent(" 42 "), 42);
        assert_eq!(parse_percent("n/a"), 0);
    }

    #[test]
    fn netsh_parser_handles_chinese_output_and_multiple_adapters() {
        // 中文 Windows 的真实形状：键名是中文、SSID 里可以带逗号与汉字。
        let text = "名称                   : WLAN\n描述                   : Intel(R) Wi-Fi 6E AX211 160MHz\n\
                    状态                   : 已连接\nSSID                   : 我的网络, 2F\nBSSID                  : aa:bb:cc:dd:ee:ff\n\
                    信号                   : 87%\n配置文件               : 我的网络, 2F\n\n\
                    名称                   : WLAN 2\n描述                   : 另一块网卡\nSSID                   : other\n信号                   : 40%\n配置文件               : other\n";
        let c = parse_netsh_interfaces(text, "Intel");
        assert_eq!(c.ssid, "我的网络, 2F");
        assert_eq!(c.signal, 87);
        assert_eq!(c.profile, "我的网络, 2F");
        assert!(c.connected);

        // 按描述选中第二块，而不是拿输出里最后出现的 SSID。
        let c2 = parse_netsh_interfaces(text, "另一块");
        assert_eq!(c2.ssid, "other");
        assert_eq!(c2.signal, 40);

        // 描述匹配不上时，退回第一个真正连着网络的块。
        let c3 = parse_netsh_interfaces(text, "不存在的网卡");
        assert_eq!(c3.ssid, "我的网络, 2F");

        // 英文输出同样认得。
        let en = "Name                   : Wi-Fi\nDescription            : Intel(R) AX211\nSSID                   : Home\nSignal                 : 92%\nProfile                : Home\n";
        let c4 = parse_netsh_interfaces(en, "Intel");
        assert_eq!(c4.ssid, "Home");
        assert_eq!(c4.signal, 92);
    }

    #[test]
    fn netsh_parser_without_ssid_is_disconnected() {
        let text = "名称 : WLAN\n描述 : Intel(R) AX211\n状态 : 已断开\n";
        let c = parse_netsh_interfaces(text, "Intel");
        assert!(!c.connected);
        assert_eq!(c.ssid, "");
    }

    #[test]
    fn utf16_at_stops_at_nul_and_bounds() {
        let mut b = vec![0u8; 16];
        let s: Vec<u16> = "AB".encode_utf16().collect();
        for (i, c) in s.iter().enumerate() {
            b[i * 2..i * 2 + 2].copy_from_slice(&c.to_le_bytes());
        }
        assert_eq!(utf16_at(&b, 0, 8), "AB");
        assert_eq!(utf16_at(&b, 8, 8), "");
    }

    #[test]
    fn bss_entry_at_rejects_wrong_shapes() {
        assert!(bss_entry_at(&[0u8; 96]).is_none());
    }

    #[test]
    fn plausible_rate_bounds() {
        assert!(plausible_rate(0));
        assert!(plausible_rate(1_000));
        assert!(!plausible_rate(500));
        assert!(!plausible_rate(20_000_000));
    }

    #[test]
    fn realtime_quality_parses_mhz_and_khz_center_frequency() {
        // 本机实测：296 字节、ulLinkQuality=67、Rx=576000kbps、Tx=865000kbps、ulNumLinks=1、中心频率 5805(MHz)。
        let mut b = vec![0u8; 296];
        b[0..4].copy_from_slice(&10u32.to_le_bytes()); // dot11PhyType = WiFi6
        b[4..8].copy_from_slice(&67u32.to_le_bytes());
        b[8..12].copy_from_slice(&576_000u32.to_le_bytes());
        b[12..16].copy_from_slice(&865_000u32.to_le_bytes());
        b[20..24].copy_from_slice(&1u32.to_le_bytes()); // ulNumLinks = 1
        let freq_off = Q_LINKS_OFF + Q_LINK_FREQ_OFF;
        b[freq_off..freq_off + 4].copy_from_slice(&5805u32.to_le_bytes());
        b[36..40].copy_from_slice(&(-49i32).to_le_bytes()); // lRssi 在链路项 +12 字节处

        let q = parse_realtime_quality(&b).expect("实测布局必须解析成功");
        assert_eq!(q.signal, 67);
        assert_eq!(q.rx_rate_kbps, 576_000);
        assert_eq!(q.tx_rate_kbps, 865_000);
        assert_eq!(q.band, Band::Ghz5);

        // 若某驱动按文档文字返回 kHz（5805000），同样识别为 5GHz。
        b[freq_off..freq_off + 4].copy_from_slice(&5_805_000u32.to_le_bytes());
        assert_eq!(parse_realtime_quality(&b).unwrap().band, Band::Ghz5);

        // 2.4GHz（2412 MHz）与 6GHz（6125 MHz）。
        b[freq_off..freq_off + 4].copy_from_slice(&2412u32.to_le_bytes());
        assert_eq!(parse_realtime_quality(&b).unwrap().band, Band::Ghz24);
        b[freq_off..freq_off + 4].copy_from_slice(&6125u32.to_le_bytes());
        assert_eq!(parse_realtime_quality(&b).unwrap().band, Band::Ghz6);
    }

    #[test]
    fn realtime_quality_rejects_truncated_or_implausible_shapes() {
        assert!(parse_realtime_quality(&[0u8; 23]).is_none());

        let mut b = vec![0u8; 296];
        b[4..8].copy_from_slice(&101u32.to_le_bytes()); // signal > 100
        assert!(parse_realtime_quality(&b).is_none());

        // numLinks 为 1 但缓冲区只有头 24 字节：不能越界读，signal 仍可读，band 为 Unknown。
        let mut head_only = vec![0u8; 24];
        head_only[4..8].copy_from_slice(&80u32.to_le_bytes());
        head_only[20..24].copy_from_slice(&1u32.to_le_bytes());
        let q = parse_realtime_quality(&head_only).expect("无完整链路项时退回 Unknown 频段");
        assert_eq!(q.signal, 80);
        assert_eq!(q.band, Band::Unknown);
    }

    #[test]
    fn netsh_parser_reads_band() {
        let en = "Name : Wi-Fi\nDescription : Intel(R) AX211\nState : connected\nSSID : MF650-5G\nBand : 5 GHz\nChannel : 161\nSignal : 84%\nProfile : MF650-5G\n";
        let c = parse_netsh_interfaces(en, "Intel");
        assert_eq!(c.ssid, "MF650-5G");
        assert_eq!(c.band, Band::Ghz5);
        assert_eq!(c.signal, 84);
    }

    #[test]
    #[ignore = "读取本机真实无线网卡状态，仅在真机验收时手动运行"]
    fn live_current_without_location_matches_winrt_and_quality() {
        let wifi = Windows::new("");
        if !wifi.radio_on().unwrap_or(false) {
            eprintln!("无线射频关闭，跳过真机读取断言");
            return;
        }
        let s = wifi.open().expect("打开 WLAN 会话");
        let winrt = crate::winrt_wifi::connected_profile(&s.guid);
        let quality = query_realtime_quality(&s)
            .ok()
            .and_then(|b| parse_realtime_quality(&b))
            .map(|q| (q.signal, q.rx_rate_kbps, q.tx_rate_kbps, q.band));
        s.close();
        let cur = wifi.current().expect("current() 免位置读取");

        eprintln!("WinRT connected_profile = {winrt:?}");
        eprintln!("opcode 19 (signal, rx_kbps, tx_kbps, band) = {quality:?}");
        eprintln!("current() = {cur:?}");

        let (expected_ssid, _) = winrt
            .expect("WinRT connected_profile 调用成功")
            .expect("当前有已连接的 WLAN profile");
        assert_eq!(cur.ssid, expected_ssid, "current() 的 SSID 应与 WinRT GetConnectedSsid 一致");
        assert!(cur.signal >= 0 && cur.signal <= 100);
    }
}
