//! 网卡流量计数：直接调 iphlpapi 的 GetIfTable2 拿 64 位字节计数。
//!
//! 结构体按 Windows 头文件布局手写，字段偏移已在本机实测核对（见 tests）。
//! 同一张物理无线网卡在系统里有多个 NDIS 过滤层实例，它们共享同一份计数，
//! 所以必须按接口 GUID 精确匹配一行，不能按类型或描述模糊匹配。

use std::os::raw::c_void;
use std::ptr;

use serde::Serialize;

/// 一次读取的收发字节数。
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize)]
pub struct Counters {
    pub in_bytes: u64,
    pub out_bytes: u64,
}

impl Counters {
    pub fn total(&self) -> u64 {
        self.in_bytes + self.out_bytes
    }
}

#[repr(C)]
#[derive(Clone, Copy)]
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
}

/// MIB_IF_ROW2。按 C 头文件顺序声明，repr(C) 负责对齐。
#[repr(C)]
struct MibIfRow2 {
    interface_luid: u64,
    interface_index: u32,
    interface_guid: Guid,
    alias: [u16; 257],
    description: [u16; 257],
    physical_address_length: u32,
    physical_address: [u8; 32],
    permanent_physical_address: [u8; 32],
    mtu: u32,
    type_: u32,
    tunnel_type: u32,
    media_type: u32,
    physical_medium_type: u32,
    access_type: u32,
    direction_type: u32,
    interface_and_oper_status_flags: u8,
    oper_status: u32,
    admin_status: u32,
    media_connect_state: u32,
    network_guid: Guid,
    connection_type: u32,
    transmit_link_speed: u64,
    receive_link_speed: u64,
    in_octets: u64,
    in_ucast_pkts: u64,
    in_nucast_pkts: u64,
    in_discards: u64,
    in_errors: u64,
    in_unknown_protos: u64,
    in_ucast_octets: u64,
    in_multicast_octets: u64,
    in_broadcast_octets: u64,
    out_octets: u64,
    out_ucast_pkts: u64,
    out_nucast_pkts: u64,
    out_discards: u64,
    out_errors: u64,
    out_ucast_octets: u64,
    out_multicast_octets: u64,
    out_broadcast_octets: u64,
    out_qlen: u64,
}

#[repr(C)]
struct MibIfTable2 {
    num_entries: u32,
    table: [MibIfRow2; 1],
}

#[link(name = "iphlpapi")]
extern "system" {
    fn GetIfTable2(table: *mut *mut MibIfTable2) -> u32;
    fn FreeMibTable(table: *mut c_void);
}

/// 按接口 GUID 读收发字节数。GUID 带不带花括号、大小写都无所谓。
pub fn read_by_guid(guid: &str) -> Result<Counters, String> {
    let want = crate::netif::normalize_guid(guid);
    unsafe {
        let mut table: *mut MibIfTable2 = ptr::null_mut();
        let rc = GetIfTable2(&mut table);
        if rc != 0 || table.is_null() {
            return Err(format!("GetIfTable2 失败，错误码 {rc}"));
        }

        let count = (*table).num_entries as usize;
        let base = ptr::addr_of!((*table).table[0]) as *const MibIfRow2;
        let mut found = None;
        for i in 0..count {
            let row = &*base.add(i);
            if crate::netif::normalize_guid(&row.interface_guid.to_string()) == want {
                found = Some(Counters {
                    in_bytes: row.in_octets,
                    out_bytes: row.out_octets,
                });
                break;
            }
        }
        FreeMibTable(table as *mut c_void);

        found.ok_or_else(|| format!("GetIfTable2 里没有找到接口 {guid}"))
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn row_layout_matches_windows_abi() {
        // 本机实测值：sizeof(MIB_IF_ROW2)=1352，InOctets 在 1208，OutOctets 在 1280。
        assert_eq!(std::mem::size_of::<MibIfRow2>(), 1352);
        let (in_off, out_off, idx_off) = unsafe {
            let row = std::mem::MaybeUninit::<MibIfRow2>::uninit();
            let base = row.as_ptr() as usize;
            (
                std::ptr::addr_of!((*row.as_ptr()).in_octets) as usize - base,
                std::ptr::addr_of!((*row.as_ptr()).out_octets) as usize - base,
                std::ptr::addr_of!((*row.as_ptr()).interface_index) as usize - base,
            )
        };
        assert_eq!(in_off, 1208);
        assert_eq!(out_off, 1280);
        assert_eq!(idx_off, 8);
    }

    #[test]
    fn guid_string_round_trip() {
        let g = Guid {
            data1: 0xd5cc98e9,
            data2: 0xb4a6,
            data3: 0x45a9,
            data4: [0x89, 0x8f, 0x2d, 0xf2, 0xb2, 0x31, 0x2f, 0xef],
        };
        assert_eq!(g.to_string(), "{d5cc98e9-b4a6-45a9-898f-2df2b2312fef}");
    }

    #[test]
    fn unknown_guid_is_an_error_not_a_panic() {
        let err = read_by_guid("{00000000-0000-0000-0000-000000000000}").unwrap_err();
        assert!(err.contains("没有找到接口"), "实际：{err}");
    }

    #[test]
    fn counters_total() {
        let c = Counters { in_bytes: 10, out_bytes: 5 };
        assert_eq!(c.total(), 15);
    }
}
