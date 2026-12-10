//! 网卡枚举：直接调 iphlpapi 的 GetAdaptersAddresses。
//!
//! 结构体按 Windows 实际布局手写，只声明到用得到的字段，避免引入 windows-sys
//! 带来的版本差异。

use std::ffi::CStr;
use std::os::raw::c_void;

type ChangeCallback = unsafe extern "system" fn(*mut c_void, *const c_void, i32);

#[repr(C)]
struct SocketAddress {
    lp_sockaddr: *const SockaddrIn,
    #[allow(dead_code)]
    len: i32,
}

#[repr(C)]
struct SockaddrIn {
    family: u16,
    #[allow(dead_code)]
    port: u16,
    addr: [u8; 4],
    #[allow(dead_code)]
    zero: [u8; 8],
}

#[repr(C)]
struct UnicastAddress {
    #[allow(dead_code)]
    length: u32,
    #[allow(dead_code)]
    flags: u32,
    next: *const UnicastAddress,
    address: SocketAddress,
}

#[repr(C)]
struct AdapterAddresses {
    length: u32,
    if_index: u32,
    next: *const AdapterAddresses,
    adapter_name: *const u8,
    first_unicast: *const UnicastAddress,
    first_anycast: usize,
    first_multicast: usize,
    first_dns: usize,
    dns_suffix: *const u16,
    description: *const u16,
    friendly_name: *const u16,
    physical_address: [u8; 8],
    physical_address_length: u32,
    flags: u32,
    mtu: u32,
    if_type: u32,
    oper_status: u32,
    ipv6_if_index: u32,
    zone_indices: [u32; 16],
    first_prefix: usize,
    transmit_link_speed: u64,
    receive_link_speed: u64,
    first_wan_prefix: usize,
    luid: u64,
}

const AF_UNSPEC: u32 = 0;
const AF_INET: u16 = 2;
/// 跳过任播、多播与 DNS 服务器地址。
const GAA_FLAGS: u32 = 0x0002 | 0x0004 | 0x0008;
const ERROR_BUFFER_OVERFLOW: u32 = 111;
const IF_OPER_STATUS_UP: u32 = 1;
const IF_TYPE_TUNNEL: u32 = 131;
const IF_TYPE_IEEE80211: u32 = 71;

#[link(name = "iphlpapi")]
extern "system" {
    fn GetAdaptersAddresses(
        family: u32,
        flags: u32,
        reserved: *mut c_void,
        buffer: *mut u8,
        size: *mut u32,
    ) -> u32;
    fn NotifyIpInterfaceChange(family: u16, callback: ChangeCallback, context: *mut c_void, initial: u8, handle: *mut usize) -> u32;
    fn NotifyUnicastIpAddressChange(family: u16, callback: ChangeCallback, context: *mut c_void, initial: u8, handle: *mut usize) -> u32;
    fn CancelMibChangeNotify2(handle: usize) -> u32;
}

pub(crate) struct ChangeWatch {
    context: *mut Box<dyn Fn() + Send + Sync>,
    handles: Vec<usize>,
}

unsafe extern "system" fn on_network_change(context: *mut c_void, _row: *const c_void, _kind: i32) {
    let wake = unsafe { &*context.cast::<Box<dyn Fn() + Send + Sync>>() };
    wake();
}

impl ChangeWatch {
    pub(crate) fn new(wake: impl Fn() + Send + Sync + 'static) -> Self {
        let context = Box::into_raw(Box::new(Box::new(wake) as Box<dyn Fn() + Send + Sync>));
        let mut handles = Vec::new();
        for register in [NotifyIpInterfaceChange, NotifyUnicastIpAddressChange] {
            let mut handle = 0;
            let result = unsafe { register(AF_INET, on_network_change, context.cast(), 0, &mut handle) };
            if result == 0 {
                handles.push(handle);
            }
        }
        Self { context, handles }
    }
}

impl Drop for ChangeWatch {
    fn drop(&mut self) {
        // Cancel waits for outstanding callbacks. If cancellation ever fails,
        // leave the callback context alive for the rest of the process.
        let mut cancelled = true;
        for handle in &self.handles {
            cancelled &= unsafe { CancelMibChangeNotify2(*handle) } == 0;
        }
        if cancelled {
            drop(unsafe { Box::from_raw(self.context) });
        }
    }
}

/// 一个网卡。
#[derive(Debug, Clone, serde::Serialize)]
pub struct Adapter {
    pub index: u32,
    pub guid: String,
    pub description: String,
    pub friendly_name: String,
    pub ipv4: Vec<String>,
    pub up: bool,
    pub tunnel: bool,
    pub wireless: bool,
}

/// 列出 Windows 知道的全部网卡。
pub fn list() -> Result<Vec<Adapter>, String> {
    let mut size: u32 = 32768;
    let mut buf: Vec<u8>;
    for _ in 0..4 {
        buf = vec![0u8; size as usize];
        let ret = unsafe {
            GetAdaptersAddresses(
                AF_UNSPEC,
                GAA_FLAGS,
                std::ptr::null_mut(),
                buf.as_mut_ptr(),
                &mut size as *mut u32,
            )
        };
        if ret == 0 {
            return Ok(parse(&buf));
        }
        if ret != ERROR_BUFFER_OVERFLOW {
            return Err(format!("GetAdaptersAddresses 失败，错误码 {ret}"));
        }
    }
    Err("GetAdaptersAddresses 一直报告缓冲区不足".into())
}

fn parse(buf: &[u8]) -> Vec<Adapter> {
    let mut out = Vec::new();
    if buf.is_empty() {
        return out;
    }
    let mut p = buf.as_ptr() as *const AdapterAddresses;
    while !p.is_null() {
        let a = unsafe { &*p };
        let mut adapter = Adapter {
            index: a.if_index,
            guid: ansi_string(a.adapter_name),
            description: utf16_string(a.description),
            friendly_name: utf16_string(a.friendly_name),
            ipv4: Vec::new(),
            up: a.oper_status == IF_OPER_STATUS_UP,
            tunnel: a.if_type == IF_TYPE_TUNNEL,
            wireless: a.if_type == IF_TYPE_IEEE80211,
        };
        let mut u = a.first_unicast;
        while !u.is_null() {
            let ua = unsafe { &*u };
            let sa = ua.address.lp_sockaddr;
            if !sa.is_null() {
                let sa = unsafe { &*sa };
                if sa.family == AF_INET {
                    adapter.ipv4.push(format!(
                        "{}.{}.{}.{}",
                        sa.addr[0], sa.addr[1], sa.addr[2], sa.addr[3]
                    ));
                }
            }
            u = ua.next;
        }
        out.push(adapter);
        p = a.next;
    }
    out
}

fn ansi_string(p: *const u8) -> String {
    if p.is_null() {
        return String::new();
    }
    unsafe { CStr::from_ptr(p as *const i8) }.to_string_lossy().to_string()
}

fn utf16_string(p: *const u16) -> String {
    if p.is_null() {
        return String::new();
    }
    let mut len = 0usize;
    unsafe {
        while *p.add(len) != 0 {
            len += 1;
        }
        String::from_utf16_lossy(std::slice::from_raw_parts(p, len))
    }
}

/// 比较 GUID 时忽略大小写与花括号。
pub fn normalize_guid(s: &str) -> String {
    s.chars()
        .filter(|c| *c != '{' && *c != '}')
        .map(|c| c.to_ascii_lowercase())
        .collect()
}

/// 按 GUID 找网卡。
pub fn find_by_guid(guid: &str) -> Option<Adapter> {
    let want = normalize_guid(guid);
    list().ok()?.into_iter().find(|a| normalize_guid(&a.guid) == want)
}

/// 是否有隧道网卡（VPN、TUN 模式代理）处于启用状态。
pub fn any_tunnel_up() -> bool {
    list().map(|l| l.iter().any(|a| a.tunnel && a.up)).unwrap_or(false)
}
