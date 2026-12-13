//! Manual-reset events latch wakes until the worker begins draining its queues.

use std::os::windows::io::{AsRawHandle, FromRawHandle, OwnedHandle};
#[cfg(test)]
use std::sync::atomic::{AtomicBool, Ordering};
use windows_sys::Win32::Foundation::{
    DUPLICATE_SAME_ACCESS, DuplicateHandle, WAIT_FAILED, WAIT_TIMEOUT,
};
use windows_sys::Win32::System::Threading::{
    CreateEventW, GetCurrentProcess, INFINITE, ResetEvent, SetEvent, WaitForMultipleObjects,
    WaitForSingleObject,
};

/// A borrowed manual-reset event HANDLE, passed at pointer width.
pub type RawDoorbell = usize;
pub(crate) type OwnedDoorbell = OwnedHandle;

pub(crate) fn raw(handle: &OwnedDoorbell) -> RawDoorbell {
    handle.as_raw_handle() as usize
}

#[derive(Debug)]
pub(crate) struct Wake {
    event: OwnedHandle,
    #[cfg(test)]
    sleeping: AtomicBool,
}

impl Wake {
    pub(crate) fn new() -> Option<Self> {
        // SAFETY: an unnamed, initially clear manual-reset event, not inherited by children.
        let event = unsafe { CreateEventW(std::ptr::null(), 1, 0, std::ptr::null()) };
        if event.is_null() {
            return None;
        }
        Some(Self {
            // SAFETY: CreateEventW returned this owned handle.
            event: unsafe { OwnedHandle::from_raw_handle(event) },
            #[cfg(test)]
            sleeping: AtomicBool::new(false),
        })
    }

    pub(crate) fn wake(&self) {
        // SAFETY: self owns the event and holds it throughout this call.
        assert_ne!(unsafe { SetEvent(self.event.as_raw_handle()) }, 0);
    }

    pub(crate) fn sleep(&self, doorbell: Option<RawDoorbell>) {
        let handles = [self.event.as_raw_handle(), doorbell.unwrap_or(0) as *mut _];
        let count = if doorbell.is_some() { 2 } else { 1 };
        #[cfg(test)]
        self.sleeping.store(true, Ordering::SeqCst);
        // SAFETY: both handles stay alive for the wait; the optional one belongs to the device.
        let result = unsafe { WaitForMultipleObjects(count, handles.as_ptr(), 0, INFINITE) };
        #[cfg(test)]
        self.sleeping.store(false, Ordering::SeqCst);
        assert_ne!(result, WAIT_FAILED, "graphics event wait failed");
        for handle in &handles[..count as usize] {
            // SAFETY: these are live manual-reset events. Clear before draining the queues so
            // a wake during the drain remains latched for the next wait.
            assert_ne!(unsafe { ResetEvent(*handle) }, 0);
        }
    }

    #[cfg(test)]
    pub(crate) fn parked(&self, doorbell: Option<RawDoorbell>) -> bool {
        if !self.sleeping.load(Ordering::SeqCst) {
            return false;
        }
        // SAFETY: a zero-time wait observes a manual-reset event without consuming it.
        unsafe {
            WaitForSingleObject(self.event.as_raw_handle(), 0) == WAIT_TIMEOUT
                && doorbell
                    .is_none_or(|handle| WaitForSingleObject(handle as *mut _, 0) == WAIT_TIMEOUT)
        }
    }

    #[cfg(test)]
    pub(crate) fn read_fd(&self) -> RawDoorbell {
        raw(&self.event)
    }
}

pub(crate) fn duplicate(handle: RawDoorbell) -> Option<OwnedDoorbell> {
    if handle == 0 || handle == usize::MAX {
        return None;
    }
    let mut copy = std::ptr::null_mut();
    // SAFETY: DuplicateHandle validates the borrowed handle and writes a new non-inheritable
    // handle, which the caller keeps until its worker has stopped.
    let result = unsafe {
        let process = GetCurrentProcess();
        DuplicateHandle(
            process,
            handle as *mut _,
            process,
            &mut copy,
            0,
            0,
            DUPLICATE_SAME_ACCESS,
        )
    };
    if result == 0 {
        return None;
    }
    // SAFETY: the duplicate is newly owned and valid after the caller closes its original.
    Some(unsafe { OwnedHandle::from_raw_handle(copy) })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn wakes_latch_and_duplicate_doorbells_outlive_the_original() {
        let wake = Wake::new().unwrap();
        wake.wake();
        wake.wake();
        wake.sleep(None);
        let bell = Wake::new().unwrap();
        let copy = duplicate(bell.read_fd()).unwrap();
        bell.wake();
        drop(bell);
        wake.sleep(Some(raw(&copy)));
        // SAFETY: both handles are live manual-reset events.
        unsafe {
            assert_eq!(
                WaitForSingleObject(wake.event.as_raw_handle(), 0),
                WAIT_TIMEOUT
            );
            assert_eq!(WaitForSingleObject(copy.as_raw_handle(), 0), WAIT_TIMEOUT);
        }
        assert!(duplicate(0).is_none());
        assert!(duplicate(usize::MAX).is_none());
    }
}
