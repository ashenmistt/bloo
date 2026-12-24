#import <Cocoa/Cocoa.h>
#import <objc/runtime.h>
#include <stdatomic.h>
#include <stdbool.h>

// GLFW's PollEvents fetches events with untilDate:distantPast until none
// is left. fetch_event turns the first fetch after a sleep request into a
// timed wait, which makes that one PollEvents a WaitEvents. The wait and
// the fetch are the same call, so no event can slip in between them.

typedef NSEvent *(*fetch_fn)(id, SEL, NSEventMask, NSDate *, NSRunLoopMode, BOOL);
static fetch_fn original_fetch;

static _Atomic double sleep_timeout;
static atomic_bool requested;
static atomic_bool sleeping;
static atomic_bool polling; // inside PollEvents, until it runs dry

static NSEvent *fetch_event(id self, SEL cmd, NSEventMask mask, NSDate *until,
                            NSRunLoopMode mode, BOOL dequeue) {
    bool poll = dequeue && mask == NSEventMaskAny &&
                [mode isEqualToString:NSDefaultRunLoopMode] &&
                [until isEqualToDate:[NSDate distantPast]];
    if (!poll) {
        return original_fetch(self, cmd, mask, until, mode, dequeue);
    }
    atomic_store(&polling, true);
    // Set before requested is read, so that bloo_cancel_idle sees it.
    atomic_store(&sleeping, true);
    if (atomic_exchange(&requested, false)) {
        until = [NSDate dateWithTimeIntervalSinceNow:atomic_load(&sleep_timeout)];
    } else {
        atomic_store(&sleeping, false);
    }
    NSEvent *event = original_fetch(self, cmd, mask, until, mode, dequeue);
    atomic_store(&sleeping, false);
    if (event == nil) {
        atomic_store(&polling, false);
    }
    return event;
}

void bloo_cancel_idle(void) {
    atomic_store(&requested, false);
    if (!atomic_load(&sleeping)) {
        return;
    }
    @autoreleasepool {
        [NSApp postEvent:[NSEvent otherEventWithType:NSEventTypeApplicationDefined
                                            location:NSZeroPoint
                                       modifierFlags:0
                                           timestamp:0
                                        windowNumber:0
                                             context:nil
                                             subtype:0
                                               data1:0
                                               data2:0]
                 atStart:YES];
    }
}

static void install(void) {
    Class cls = object_getClass(NSApp);
    SEL sel = @selector(nextEventMatchingMask:untilDate:inMode:dequeue:);
    Method method = class_getInstanceMethod(cls, sel);
    original_fetch = (fetch_fn)method_getImplementation(method);
    if (!class_addMethod(cls, sel, (IMP)fetch_event, method_getTypeEncoding(method))) {
        method_setImplementation(method, (IMP)fetch_event);
    }

    // These can change what must be on screen without queueing an event.
    for (NSNotificationName name in @[
             NSWindowDidChangeOcclusionStateNotification,
             NSWindowDidDeminiaturizeNotification,
             NSWindowDidChangeScreenNotification,
             NSWindowDidChangeBackingPropertiesNotification,
             NSWindowDidResizeNotification,
             NSApplicationDidBecomeActiveNotification,
             NSApplicationDidChangeScreenParametersNotification,
         ]) {
        [[NSNotificationCenter defaultCenter] addObserverForName:name
                                                          object:nil
                                                           queue:nil
                                                      usingBlock:^(NSNotification *note) {
            bloo_cancel_idle();
        }];
    }
}

void bloo_idle_until_event(double timeout) {
    static dispatch_once_t once;
    dispatch_once(&once, ^{
        @autoreleasepool {
            install();
        }
    });
    // A frame drawn from inside PollEvents (live resize) may run before
    // the event being dispatched is visible to it, so it can't sleep.
    if (atomic_load(&polling)) {
        return;
    }
    atomic_store(&sleep_timeout, timeout);
    atomic_store(&requested, true);
}
