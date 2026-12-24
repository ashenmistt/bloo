#import <Cocoa/Cocoa.h>
#import <dispatch/dispatch.h>

// NSMenu may only be touched from Cocoa's actual main thread (AppKit
// asserts this and aborts otherwise) — but Ebitengine's Update/Draw
// callbacks run on its own dedicated game-loop OS thread, not that one.
// dispatch_sync onto the main queue, rather than running the body
// inline, is what makes this safe to call from Go's Update; sync (not
// async) lets us learn synchronously whether the item was found, so
// the Go side knows when it can stop retrying.
BOOL bloo_clear_quit_shortcut(void) {
    __block BOOL found = NO;
    dispatch_sync(dispatch_get_main_queue(), ^{
        NSApplication *app = [NSApplication sharedApplication];
        NSMenu *mainMenu = [app mainMenu];
        if (mainMenu == nil) {
            return;
        }
        for (NSMenuItem *item in [mainMenu itemArray]) {
            NSMenu *submenu = [item submenu];
            if (submenu == nil) {
                continue;
            }
            for (NSMenuItem *sub in [submenu itemArray]) {
                if ([sub action] == @selector(terminate:)) {
                    [sub setKeyEquivalent:@""];
                    found = YES;
                }
            }
        }
    });
    return found;
}
