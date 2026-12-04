//! Windows guest-memory section extension to the retained Apple-PV C ABI.
use crate::device::RvgMemoryMap;
use crate::status::{RvgStatus, RVG_ERR_INVALID_ARGUMENT};
use reims_vgpu::MemoryMap;

/// One range's section and byte offset, with pointer-width-independent fields.
#[repr(C)]
pub struct SinapisMemorySection {
    /// A borrowed Windows section handle, never a CRT file descriptor.
    pub handle: u64,
    /// Offset of the range in its section, in host pages.
    pub offset: u64,
}

#[cfg(not(windows))]
pub(crate) unsafe fn memory_map(
    _map: *const RvgMemoryMap,
    _sections: *const SinapisMemorySection,
    _count: usize,
) -> Result<Option<MemoryMap>, RvgStatus> {
    Err(RVG_ERR_INVALID_ARGUMENT)
}

#[cfg(windows)]
pub(crate) unsafe fn memory_map(
    map: *const RvgMemoryMap,
    sections: *const SinapisMemorySection,
    count: usize,
) -> Result<Option<MemoryMap>, RvgStatus> {
    use reims_vgpu::MemoryFile;
    use std::os::windows::io::{AsRawHandle, FromRawHandle, OwnedHandle};
    use windows_sys::Win32::Foundation::{DuplicateHandle, DUPLICATE_SAME_ACCESS};
    use windows_sys::Win32::System::Threading::GetCurrentProcess;
    use std::sync::Arc;
    use windows_sys::Win32::System::Memory::{MapViewOfFile, UnmapViewOfFile, FILE_MAP_READ, FILE_MAP_WRITE};
    use windows_sys::Win32::System::SystemInformation::GetSystemInfo;

    // SAFETY: the entry point's live-config contract.
    let map = unsafe { map.as_ref() }.ok_or(RVG_ERR_INVALID_ARGUMENT)?;
    if count == 0 || count > 65536 || map.range_count != count ||
        map.ranges.is_null() || sections.is_null() {
        return Err(RVG_ERR_INVALID_ARGUMENT);
    }
    let mut info = std::mem::MaybeUninit::uninit();
    // SAFETY: GetSystemInfo fills the supplied SYSTEM_INFO.
    let info = unsafe { GetSystemInfo(info.as_mut_ptr()); info.assume_init() };
    // SAFETY: count entries are required by the caller's contract.
    let ranges = unsafe { std::slice::from_raw_parts(map.ranges, count) };
    let sections = unsafe { std::slice::from_raw_parts(sections, count) };
    let mut result = MemoryMap::new();
    for (range, section) in ranges.iter().zip(sections) {
        let handle = usize::try_from(section.handle).map_err(|_| RVG_ERR_INVALID_ARGUMENT)?;
        let page = u64::from(info.dwPageSize);
        if handle == 0 || handle == usize::MAX || range.host_address.is_null() ||
            range.physical_length == 0 || range.physical_length % page != 0 ||
            section.offset % page != 0 || (range.host_address as usize as u64) % page != 0 {
            return Err(RVG_ERR_INVALID_ARGUMENT);
        }
        let base = section.offset / u64::from(info.dwAllocationGranularity) * u64::from(info.dwAllocationGranularity);
        let bytes = (section.offset - base).checked_add(range.physical_length)
            .and_then(|n| usize::try_from(n).ok()).ok_or(RVG_ERR_INVALID_ARGUMENT)?;
        // SAFETY: the handle is borrowed for this call; duplication acquires an
        // independent owner. The OS rejects invalid handles and map extents.
        let mut copy = std::ptr::null_mut();
        // SAFETY: the OS validates the input handle and writes a new one.
        let duplicated = unsafe { DuplicateHandle(GetCurrentProcess(), handle as *mut _,
            GetCurrentProcess(), &mut copy, 0, 0, DUPLICATE_SAME_ACCESS) };
        if duplicated == 0 { return Err(RVG_ERR_INVALID_ARGUMENT); }
        // SAFETY: DuplicateHandle returned a unique owned handle.
        let owned = unsafe { OwnedHandle::from_raw_handle(copy) };
        let view = unsafe { MapViewOfFile(owned.as_raw_handle(), FILE_MAP_READ | FILE_MAP_WRITE,
                                          (base >> 32) as u32, base as u32, bytes) };
        if view.Value.is_null() { return Err(RVG_ERR_INVALID_ARGUMENT); }
        // SAFETY: the temporary validation view is unused beyond this point.
        unsafe { UnmapViewOfFile(view); }
        // SAFETY: the host keeps its range mapped for the device's lifetime;
        // the retained duplicate keeps the same section available to aliases.
        unsafe { result.push_with_file(range.physical_address, range.physical_length,
                     range.host_address.cast(), Some(MemoryFile {fd: Arc::new(owned), offset: section.offset})); }
    }
    Ok(Some(result))
}
