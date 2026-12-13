//! Windows allocation and monotonic time for the graphics transport.

use std::sync::OnceLock;
use windows_sys::Win32::System::Memory::{
    MEM_COMMIT, MEM_RELEASE, MEM_RESERVE, PAGE_READWRITE, VirtualAlloc, VirtualFree,
};
use windows_sys::Win32::System::Performance::{QueryPerformanceCounter, QueryPerformanceFrequency};

pub(crate) fn allocate(len: usize) -> Option<*mut u8> {
    // SAFETY: a new, zero-filled allocation, placed by Windows.
    let base = unsafe {
        VirtualAlloc(
            std::ptr::null(),
            len,
            MEM_RESERVE | MEM_COMMIT,
            PAGE_READWRITE,
        )
    };
    (!base.is_null()).then_some(base.cast())
}

/// # Safety
/// `base` is an allocation returned by `allocate`, with no outstanding readers.
pub(crate) unsafe fn deallocate(base: *mut u8) {
    // SAFETY: the caller owns this complete allocation; MEM_RELEASE requires size zero.
    let released = unsafe { VirtualFree(base.cast(), 0, MEM_RELEASE) };
    debug_assert_ne!(released, 0);
}

pub(crate) fn mono_ns() -> u64 {
    static FREQUENCY: OnceLock<u64> = OnceLock::new();
    let frequency = *FREQUENCY.get_or_init(|| {
        let mut ticks = 0i64;
        // SAFETY: the API writes a single i64 to a live local.
        assert_ne!(unsafe { QueryPerformanceFrequency(&mut ticks) }, 0);
        u64::try_from(ticks)
            .ok()
            .filter(|v| *v > 0)
            .expect("QPC frequency")
    });
    let mut ticks = 0i64;
    // SAFETY: as above. QPC is monotonic and independent of wall-clock adjustments.
    assert_ne!(unsafe { QueryPerformanceCounter(&mut ticks) }, 0);
    let nanos =
        u128::from(u64::try_from(ticks).unwrap_or(0)) * 1_000_000_000 / u128::from(frequency);
    u64::try_from(nanos).unwrap_or(u64::MAX)
}

#[cfg(test)]
pub(crate) fn peak_resident() -> u64 {
    use windows_sys::Win32::System::ProcessStatus::{
        GetProcessMemoryInfo, PROCESS_MEMORY_COUNTERS,
    };
    use windows_sys::Win32::System::Threading::GetCurrentProcess;
    let mut counters = PROCESS_MEMORY_COUNTERS::default();
    counters.cb = std::mem::size_of::<PROCESS_MEMORY_COUNTERS>() as u32;
    // SAFETY: a live counters structure with its exact size, for the current process.
    assert_ne!(
        unsafe { GetProcessMemoryInfo(GetCurrentProcess(), &mut counters, counters.cb) },
        0
    );
    counters.PeakWorkingSetSize as u64
}
