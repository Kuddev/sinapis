#import <Cocoa/Cocoa.h>
#import <Carbon/Carbon.h>
#include <stdint.h>

extern int mujicaGlobalShortcutEvent(uint32_t identifier, uint32_t kind);

static const OSType mujicaHotKeySignature = 0x4D554A49; // 'MUJI'
static EventHandlerRef mujicaHotKeyHandler;
static uint32_t mujicaHotKeyCount;

static OSStatus mujica_hot_key_event(EventHandlerCallRef next, EventRef event, void *unused) {
    EventHotKeyID hotkey;
    OSStatus status = GetEventParameter(event, kEventParamDirectObject, typeEventHotKeyID,
                                        NULL, sizeof(hotkey), NULL, &hotkey);
    if (status != noErr || hotkey.signature != mujicaHotKeySignature) {
        return eventNotHandledErr;
    }
    return mujicaGlobalShortcutEvent(hotkey.id, GetEventKind(event)) ? noErr : eventNotHandledErr;
}

static void mujica_hot_key_main(void (^work)(void)) {
    if ([NSThread isMainThread]) {
        work();
    } else {
        dispatch_sync(dispatch_get_main_queue(), work);
    }
}

int32_t mujica_global_shortcut_register(uint32_t code, uint32_t modifiers, uint32_t identifier, EventHotKeyRef *reference) {
    __block OSStatus status = noErr;
    mujica_hot_key_main(^{
        EventTargetRef target = GetApplicationEventTarget();
        if (mujicaHotKeyHandler == NULL) {
            const EventTypeSpec types[] = {
                {kEventClassKeyboard, kEventHotKeyPressed},
                {kEventClassKeyboard, kEventHotKeyReleased},
            };
            status = InstallEventHandler(target, mujica_hot_key_event, 2, types, NULL, &mujicaHotKeyHandler);
            if (status != noErr) {
                return;
            }
        }
        EventHotKeyID hotkey = {mujicaHotKeySignature, identifier};
        status = RegisterEventHotKey(code, modifiers, hotkey, target, 0, reference);
        if (status == noErr) {
            ++mujicaHotKeyCount;
        } else if (mujicaHotKeyCount == 0) {
            RemoveEventHandler(mujicaHotKeyHandler);
            mujicaHotKeyHandler = NULL;
        }
    });
    return status;
}

void mujica_global_shortcut_unregister(EventHotKeyRef reference) {
    mujica_hot_key_main(^{
        UnregisterEventHotKey(reference);
        if (--mujicaHotKeyCount == 0) {
            RemoveEventHandler(mujicaHotKeyHandler);
            mujicaHotKeyHandler = NULL;
        }
    });
}

int32_t mujica_global_shortcut_test_event(uint32_t identifier, uint32_t kind) {
    __block OSStatus status;
    mujica_hot_key_main(^{
        EventRef event = NULL;
        status = CreateEvent(NULL, kEventClassKeyboard, kind, GetCurrentEventTime(), kEventAttributeNone, &event);
        if (status != noErr) {
            return;
        }
        EventHotKeyID hotkey = {mujicaHotKeySignature, identifier};
        status = SetEventParameter(event, kEventParamDirectObject, typeEventHotKeyID, sizeof(hotkey), &hotkey);
        if (status == noErr) {
            status = SendEventToEventTarget(event, GetApplicationEventTarget());
        }
        ReleaseEvent(event);
    });
    return status;
}
