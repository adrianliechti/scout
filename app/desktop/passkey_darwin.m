#import <AppKit/AppKit.h>
#import <LocalAuthentication/LocalAuthentication.h>

extern void ScoutPasskeyDone(uintptr_t token, int index, int verified);

// All sessions and completions are serialized on the main thread. A tab
// can go away while a sheet or a system verification is still running.
@interface ScoutPasskey : NSObject
@property(nonatomic) uintptr_t token;
@property(nonatomic, weak) NSWindow *window;
@property(nonatomic) NSAlert *alert;
@property(nonatomic) LAContext *verification;
@end

static NSMutableDictionary<NSNumber *, ScoutPasskey *> *sessions;

@implementation ScoutPasskey
- (void)finish:(NSInteger)index verified:(BOOL)verified {
    if (!self.token) return;
    uintptr_t token = self.token;
    self.token = 0;
    [sessions removeObjectForKey:@(token)];
    ScoutPasskeyDone(token, (int)index, verified);
}

- (void)cancel {
    if (!self.token) return;
    [self.verification invalidate];
    if (self.alert.window.sheetParent) {
        [self.window endSheet:self.alert.window returnCode:NSModalResponseCancel];
    }
    [self finish:-1 verified:NO];
}

- (void)verify:(NSInteger)index origin:(NSString *)origin {
    self.verification = [LAContext new];
    NSString *reason = [NSString stringWithFormat:@"Sign in to %@ with the selected Proton Pass passkey", origin];
    [self.verification evaluatePolicy:LAPolicyDeviceOwnerAuthentication localizedReason:reason
                               reply:^(BOOL success, NSError *error) {
        dispatch_async(dispatch_get_main_queue(), ^{
            BOOL verified = success && self.window.isVisible;
            [self finish:verified ? index : -1 verified:verified];
        });
    }];
}

- (void)choose:(NSDictionary *)prompt {
    NSAlert *alert = [NSAlert new];
    self.alert = alert;
    NSString *origin = prompt[@"Origin"];
    NSString *message = prompt[@"Message"];
    if (message.length) {
        alert.messageText = [NSString stringWithFormat:@"Can’t sign in to %@ with a passkey", origin];
        alert.informativeText = message;
        [alert addButtonWithTitle:@"OK"];
        [alert beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse response) {
            self.alert = nil;
            [self finish:-1 verified:NO];
        }];
        return;
    }
    BOOL verify = [prompt[@"Verify"] boolValue];
    alert.messageText = [NSString stringWithFormat:@"Sign in to %@?", origin];
    alert.informativeText = [NSString stringWithFormat:@"Choose a Proton Pass passkey for %@.%@", prompt[@"RPID"],
        verify ? @" This site requires you to verify your identity on this Mac." : @""];
    NSPopUpButton *menu = [[NSPopUpButton alloc] initWithFrame:NSMakeRect(0, 0, 320, 28) pullsDown:NO];
    menu.accessibilityLabel = @"Proton Pass account";
    for (NSDictionary *choice in prompt[@"Choices"]) {
        // Keep untrusted names out of the prompt's title. Use the underlying
        // menu so duplicate account names still have distinct indices.
        NSString *label = [NSString stringWithFormat:@"%@ — %@", choice[@"Username"], choice[@"Vault"]];
        [menu.menu addItemWithTitle:label action:nil keyEquivalent:@""];
    }
    [menu selectItemAtIndex:0];
    alert.accessoryView = menu;
    [alert addButtonWithTitle:verify ? @"Continue" : @"Sign In"];
    [alert addButtonWithTitle:@"Cancel"];
    [alert beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse response) {
        self.alert = nil;
        if (!self.token) return;
        NSInteger index = menu.indexOfSelectedItem;
        if (response != NSAlertFirstButtonReturn || index < 0 || !self.window.isVisible) {
            [self finish:-1 verified:NO];
        } else if (verify) {
            [self verify:index origin:origin];
        } else {
            [self finish:index verified:NO];
        }
    }];
}
@end

void ScoutRequestPasskey(uintptr_t token, uintptr_t window, const char *json) {
    @autoreleasepool {
        NSData *data = [NSData dataWithBytes:json length:strlen(json)];
        dispatch_async(dispatch_get_main_queue(), ^{
            // Compare the borrowed pointer on the main thread. Never
            // dereference a window that may already have been closed.
            NSWindow *w = NSApp.keyWindow;
            NSDictionary *p = [NSJSONSerialization JSONObjectWithData:data options:0 error:nil];
            if (!p || !NSApp.isActive || !w || (uintptr_t)(__bridge void *)w != window || w.attachedSheet) {
                ScoutPasskeyDone(token, -1, 0);
                return;
            }
            ScoutPasskey *session = [ScoutPasskey new];
            session.token = token;
            session.window = w;
            if (!sessions) sessions = [NSMutableDictionary dictionary];
            sessions[@(token)] = session;
            [session choose:p];
        });
    }
}

void ScoutCancelPasskey(uintptr_t token) {
    dispatch_async(dispatch_get_main_queue(), ^{
        [sessions[@(token)] cancel];
    });
}
