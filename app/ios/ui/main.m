#import "PageView.h"

// One window and one tab. Session numbers distinguish late callbacks from a
// disconnected scene. Only the main queue touches UIKit's view hierarchy.
@interface BrowserController : UIViewController <UITextFieldDelegate>
@property(nonatomic, strong) PageView *page;
@property(nonatomic, strong) UITextField *address;
@property(nonatomic, strong) UIButton *back, *forward, *reload, *share, *exitButton;
@property(nonatomic, strong) UIStackView *nav, *actions;
@property(nonatomic, strong) UIControl *field;
@property(nonatomic, strong) UIImageView *icon;
@property(nonatomic, strong) UIActivityIndicatorView *spinner;
@property(nonatomic, strong) NSLayoutConstraint *addressEnd;
@property(nonatomic, strong) NSArray<NSLayoutConstraint *> *wide, *compact, *expanded, *activeLayout;
@property(nonatomic, copy) NSString *url;
@property(nonatomic) BOOL loading, unverifiedTLS, dark, fullscreen;
@property(nonatomic) CGSize viewport;
@property(nonatomic) CGFloat scale;
@property(nonatomic) CGPoint touch, velocity;
@property(nonatomic, strong) CADisplayLink *momentum;
@end

static __weak BrowserController *front;

@implementation BrowserController
- (UIButton *)button:(NSString *)symbol label:(NSString *)label action:(SEL)action {
    UIButton *b = [UIButton buttonWithType:UIButtonTypeSystem];
    [b setPreferredSymbolConfiguration:[UIImageSymbolConfiguration configurationWithPointSize:18 weight:UIImageSymbolWeightMedium]
                          forImageInState:UIControlStateNormal];
    [b setImage:[UIImage systemImageNamed:symbol] forState:UIControlStateNormal];
    b.accessibilityLabel = label;
    b.pointerInteractionEnabled = YES;
    [b addTarget:self action:action forControlEvents:UIControlEventTouchUpInside];
    return b;
}

- (void)setupToolbar {
    self.back = [self button:@"chevron.backward" label:@"Back" action:@selector(goBack)];
    self.forward = [self button:@"chevron.forward" label:@"Forward" action:@selector(goForward)];
    self.share = [self button:@"square.and.arrow.up" label:@"Share page" action:@selector(sharePage)];
    self.back.enabled = self.forward.enabled = self.share.enabled = NO;
    self.reload = [self button:@"arrow.clockwise" label:@"Reload" action:@selector(refresh)];
    UIButton *home = [self button:@"house" label:@"Start page" action:@selector(home)];
    self.nav = [[UIStackView alloc] initWithArrangedSubviews:@[self.back, self.forward]];
    self.actions = [[UIStackView alloc] initWithArrangedSubviews:@[home, self.share]];
    self.nav.distribution = self.actions.distribution = UIStackViewDistributionFillEqually;

    self.field = [[UIControl alloc] init];
    self.field.layer.cornerRadius = 22;
    [self.field addTarget:self action:@selector(focusAddress) forControlEvents:UIControlEventTouchUpInside];
    self.icon = [[UIImageView alloc] init];
    self.icon.contentMode = UIViewContentModeCenter;
    self.icon.preferredSymbolConfiguration = [UIImageSymbolConfiguration configurationWithPointSize:16 weight:UIImageSymbolWeightMedium];
    self.spinner = [[UIActivityIndicatorView alloc] initWithActivityIndicatorStyle:UIActivityIndicatorViewStyleMedium];
    self.address = [[UITextField alloc] init];
    self.address.delegate = self;
    self.address.attributedPlaceholder = [[NSAttributedString alloc] initWithString:@"Search or enter address"
        attributes:@{NSForegroundColorAttributeName: UIColor.secondaryLabelColor}];
    self.address.font = [UIFont systemFontOfSize:16];
    self.address.autocapitalizationType = UITextAutocapitalizationTypeNone;
    self.address.autocorrectionType = UITextAutocorrectionTypeNo;
    self.address.spellCheckingType = UITextSpellCheckingTypeNo;
    self.address.smartQuotesType = UITextSmartQuotesTypeNo;
    self.address.smartDashesType = UITextSmartDashesTypeNo;
    self.address.keyboardType = UIKeyboardTypeWebSearch;
    self.address.returnKeyType = UIReturnKeyGo;
    self.address.clearButtonMode = UITextFieldViewModeWhileEditing;
    self.address.borderStyle = UITextBorderStyleNone;
    self.address.focusEffect = nil;
    [self.address setContentCompressionResistancePriority:UILayoutPriorityDefaultLow forAxis:UILayoutConstraintAxisHorizontal];
    for (UIView *item in @[self.nav, self.actions, self.field]) {
        item.translatesAutoresizingMaskIntoConstraints = NO;
        [self.view addSubview:item];
    }
    for (UIView *item in @[self.icon, self.spinner, self.address, self.reload]) {
        item.translatesAutoresizingMaskIntoConstraints = NO;
        [self.field addSubview:item];
    }

    UILayoutGuide *safe = self.view.safeAreaLayoutGuide;
    self.exitButton = [self button:@"xmark" label:@"Exit fullscreen" action:@selector(exitFullscreen)];
    self.exitButton.translatesAutoresizingMaskIntoConstraints = NO;
    self.exitButton.tintColor = UIColor.whiteColor;
    self.exitButton.backgroundColor = [UIColor colorWithWhite:0 alpha:0.65];
    self.exitButton.layer.cornerRadius = 22;
    self.exitButton.hidden = YES;
    [self.view addSubview:self.exitButton];

    self.addressEnd = [self.address.trailingAnchor constraintEqualToAnchor:self.field.trailingAnchor];
    [NSLayoutConstraint activateConstraints:@[
        [self.field.topAnchor constraintEqualToAnchor:safe.topAnchor constant:6],
        [self.field.centerXAnchor constraintEqualToAnchor:safe.centerXAnchor],
        [self.field.heightAnchor constraintEqualToConstant:44],
        [self.nav.leadingAnchor constraintEqualToAnchor:safe.leadingAnchor constant:10],
        [self.nav.heightAnchor constraintEqualToConstant:44],
        [self.actions.trailingAnchor constraintEqualToAnchor:safe.trailingAnchor constant:-10],
        [self.actions.heightAnchor constraintEqualToConstant:44],
        [self.icon.centerXAnchor constraintEqualToAnchor:self.field.leadingAnchor constant:23],
        [self.icon.centerYAnchor constraintEqualToAnchor:self.field.centerYAnchor],
        [self.spinner.centerXAnchor constraintEqualToAnchor:self.icon.centerXAnchor],
        [self.spinner.centerYAnchor constraintEqualToAnchor:self.icon.centerYAnchor],
        [self.address.leadingAnchor constraintEqualToAnchor:self.field.leadingAnchor constant:42],
        self.addressEnd,
        [self.address.topAnchor constraintEqualToAnchor:self.field.topAnchor],
        [self.address.bottomAnchor constraintEqualToAnchor:self.field.bottomAnchor],
        [self.reload.trailingAnchor constraintEqualToAnchor:self.field.trailingAnchor constant:-1],
        [self.reload.centerYAnchor constraintEqualToAnchor:self.field.centerYAnchor],
        [self.reload.widthAnchor constraintEqualToConstant:44],
        [self.reload.heightAnchor constraintEqualToConstant:44],
        [self.exitButton.leadingAnchor constraintEqualToAnchor:safe.leadingAnchor constant:12],
        [self.exitButton.topAnchor constraintEqualToAnchor:safe.topAnchor constant:10],
        [self.exitButton.widthAnchor constraintEqualToConstant:44],
        [self.exitButton.heightAnchor constraintEqualToConstant:44],
    ]];
    self.expanded = @[
        [self.page.topAnchor constraintEqualToAnchor:self.view.topAnchor],
        [self.page.leadingAnchor constraintEqualToAnchor:self.view.leadingAnchor],
        [self.page.trailingAnchor constraintEqualToAnchor:self.view.trailingAnchor],
        [self.page.bottomAnchor constraintEqualToAnchor:self.view.bottomAnchor],
    ];
    NSArray *inlinePage = @[
        [self.page.topAnchor constraintEqualToAnchor:self.field.bottomAnchor constant:6],
        [self.page.leadingAnchor constraintEqualToAnchor:safe.leadingAnchor],
        [self.page.trailingAnchor constraintEqualToAnchor:safe.trailingAnchor],
        [self.page.bottomAnchor constraintLessThanOrEqualToAnchor:self.view.keyboardLayoutGuide.topAnchor],
    ];
    NSLayoutConstraint *fill = [self.field.leadingAnchor constraintEqualToAnchor:self.nav.trailingAnchor constant:12];
    fill.priority = UILayoutPriorityDefaultHigh + 1;
    NSLayoutConstraint *bottom = [self.page.bottomAnchor constraintEqualToAnchor:self.nav.topAnchor constant:-2];
    bottom.priority = UILayoutPriorityDefaultHigh + 1;
    self.wide = [inlinePage arrayByAddingObjectsFromArray:@[
        [self.nav.centerYAnchor constraintEqualToAnchor:self.field.centerYAnchor],
        [self.actions.centerYAnchor constraintEqualToAnchor:self.field.centerYAnchor],
        [self.nav.widthAnchor constraintEqualToConstant:96],
        [self.actions.widthAnchor constraintEqualToConstant:96],
        [self.field.widthAnchor constraintLessThanOrEqualToConstant:800], fill,
        [self.page.bottomAnchor constraintEqualToAnchor:self.view.keyboardLayoutGuide.topAnchor],
    ]];
    self.compact = [inlinePage arrayByAddingObjectsFromArray:@[
        [self.field.leadingAnchor constraintEqualToAnchor:safe.leadingAnchor constant:12],
        [self.nav.bottomAnchor constraintEqualToAnchor:safe.bottomAnchor],
        [self.actions.bottomAnchor constraintEqualToAnchor:safe.bottomAnchor],
        [self.nav.trailingAnchor constraintEqualToAnchor:safe.centerXAnchor],
        [self.actions.leadingAnchor constraintEqualToAnchor:safe.centerXAnchor], bottom,
    ]];
    [self layoutToolbar];
    [self styleToolbar];
}

- (void)layoutToolbar {
    NSArray *layout = self.view.safeAreaLayoutGuide.layoutFrame.size.width < 570 ? self.compact : self.wide;
    if (self.fullscreen) layout = self.expanded;
    if (self.activeLayout == layout) return;
    if (self.activeLayout) [NSLayoutConstraint deactivateConstraints:self.activeLayout];
    [NSLayoutConstraint activateConstraints:layout];
    self.activeLayout = layout;
}

- (void)viewWillLayoutSubviews {
    [super viewWillLayoutSubviews];
    [self layoutToolbar];
}

- (void)styleToolbar {
    BOOL dark = self.traitCollection.userInterfaceStyle == UIUserInterfaceStyleDark;
    BOOL editing = self.address.isFirstResponder;
    BOOL warning = self.unverifiedTLS && !editing;
    UIColor *accent = dark ? [UIColor colorWithRed:0.64 green:0.81 blue:0.57 alpha:1]
                           : [UIColor colorWithRed:0.24 green:0.43 blue:0.22 alpha:1];
    self.view.backgroundColor = self.fullscreen ? UIColor.blackColor : dark ? [UIColor colorWithRed:0.102 green:0.11 blue:0.125 alpha:1]
                                     : [UIColor colorWithRed:0.98 green:0.976 blue:0.965 alpha:1];
    self.view.tintColor = UIColor.labelColor;
    self.address.tintColor = accent;
    self.field.backgroundColor = dark ? [UIColor colorWithWhite:1 alpha:editing ? 0.105 : 0.07] : UIColor.whiteColor;
    self.field.layer.borderColor = (editing ? [accent colorWithAlphaComponent:0.8] : UIColor.separatorColor).CGColor;
    self.field.layer.borderWidth = editing ? 1.5 : 0.5;
    self.address.accessibilityLabel = warning ? @"Address, certificate not verified" : @"Address";
    self.icon.tintColor = warning ? UIColor.systemOrangeColor : editing ? accent : UIColor.secondaryLabelColor;
    self.icon.image = [UIImage systemImageNamed:warning ? @"exclamationmark.shield" :
                       editing || !self.url.length ? @"magnifyingglass" : @"globe"];
    self.icon.hidden = self.loading && !editing && !warning;
    if (self.icon.hidden) [self.spinner startAnimating]; else [self.spinner stopAnimating];
    self.reload.hidden = editing || (!self.url.length && !self.loading);
    self.addressEnd.constant = self.reload.hidden ? -12 : -44;
}

- (void)viewDidLoad {
    [super viewDidLoad];
    front = self;
    self.page = [[PageView alloc] initWithFrame:CGRectZero];
    self.page.userInteractionEnabled = YES;
    self.page.translatesAutoresizingMaskIntoConstraints = NO;
    self.page.autocapitalizationType = UITextAutocapitalizationTypeNone;
    self.page.autocorrectionType = UITextAutocorrectionTypeNo;
    [self.page addGestureRecognizer:[[UITapGestureRecognizer alloc] initWithTarget:self action:@selector(tap:)]];
    UIPanGestureRecognizer *nested = [[UIPanGestureRecognizer alloc] initWithTarget:self action:@selector(pan:)];
    [nested requireGestureRecognizerToFail:self.page.panGestureRecognizer];
    [self.page addGestureRecognizer:nested];
    // Trackpads and mouse wheels send scroll events, with their own momentum.
    UIPanGestureRecognizer *wheel = [[UIPanGestureRecognizer alloc] initWithTarget:self action:@selector(wheel:)];
    wheel.allowedScrollTypesMask = UIScrollTypeMaskAll;
    wheel.allowedTouchTypes = @[];
    [wheel requireGestureRecognizerToFail:self.page.panGestureRecognizer];
    [self.page addGestureRecognizer:wheel];
    [self.view addSubview:self.page];

    UIToolbar *accessory = [[UIToolbar alloc] init];
    accessory.items = @[
        [[UIBarButtonItem alloc] initWithBarButtonSystemItem:UIBarButtonSystemItemFlexibleSpace target:nil action:nil],
        [[UIBarButtonItem alloc] initWithBarButtonSystemItem:UIBarButtonSystemItemDone target:self action:@selector(dismissKeyboard)]
    ];
    [accessory sizeToFit];
    self.page.inputAccessoryView = accessory;
    self.address.inputAccessoryView = accessory;

    [self setupToolbar];
    [self registerForTraitChanges:@[UITraitUserInterfaceStyle.class, UITraitDisplayScale.class]
                       withAction:@selector(updateAppearance)];
}

- (void)updateAppearance {
    [self styleToolbar];
    [self updateViewport];
}

- (void)didReceiveMemoryWarning {
    [super didReceiveMemoryWarning];
    ScoutTrim();
}

- (void)viewDidLayoutSubviews {
    [super viewDidLayoutSubviews];
    [self updateViewport];
}

- (void)updateViewport {
    CGSize size = self.page.bounds.size;
    CGFloat scale = self.traitCollection.displayScale;
    BOOL dark = self.traitCollection.userInterfaceStyle == UIUserInterfaceStyleDark;
    if (size.width < 1 || size.height < 1 || scale <= 0) return;
    if (!self.page.session) {
        self.page.session = ScoutOpen(size.width, size.height, scale, dark,
                                     self.traitCollection.userInterfaceIdiom == UIUserInterfaceIdiomPad,
                                     (int)UIDevice.currentDevice.systemVersion.integerValue);
    } else if (!CGSizeEqualToSize(size, self.viewport) || self.scale != scale || self.dark != dark) {
        ScoutResize(self.page.session, size.width, size.height, scale, dark);
    }
    self.viewport = size;
    self.scale = scale;
    self.dark = dark;
}

- (void)stopMomentum {
    [self.momentum invalidate];
    self.momentum = nil;
}
- (void)dismissKeyboard { [self.view endEditing:YES]; }
- (void)command:(char *)command {
    [self stopMomentum];
    [self dismissKeyboard];
    if (self.page.session) ScoutInput(self.page.session, command, NULL);
}
- (BOOL)prefersStatusBarHidden { return self.fullscreen; }
- (BOOL)prefersHomeIndicatorAutoHidden { return self.fullscreen; }

- (void)hideExitButton {
    [UIView animateWithDuration:0.2 animations:^{ self.exitButton.alpha = 0; }];
}
- (void)showExitButton {
    [NSObject cancelPreviousPerformRequestsWithTarget:self selector:@selector(hideExitButton) object:nil];
    [self.exitButton.layer removeAllAnimations];
    self.exitButton.alpha = 1;
    if (!UIAccessibilityIsVoiceOverRunning()) {
        [self performSelector:@selector(hideExitButton) withObject:nil afterDelay:3.0];
    }
}
- (void)setFullscreen:(BOOL)fullscreen {
    if (_fullscreen == fullscreen) return;
    _fullscreen = fullscreen;
    [self stopMomentum];
    self.field.hidden = self.nav.hidden = self.actions.hidden = fullscreen;
    self.exitButton.hidden = !fullscreen;
    if (fullscreen) {
        [self dismissKeyboard];
        [self showExitButton];
    }
    [self layoutToolbar];
    [self styleToolbar];
    [self setNeedsStatusBarAppearanceUpdate];
    [self setNeedsUpdateOfHomeIndicatorAutoHidden];
    [self.view setNeedsLayout];
}
- (void)exitFullscreen { [self command:"exit-fullscreen"]; }
- (void)escape {
    if (self.fullscreen) [self exitFullscreen];
    else [self dismissKeyboard];
}
- (void)goBack { [self command:"back"]; }
- (void)goForward { [self command:"forward"]; }
- (void)home { [self command:"home"]; }
- (void)refresh { [self command:self.loading ? "stop" : "reload"]; }

- (void)focusAddress {
    [self.address becomeFirstResponder];
    [self.address selectAll:nil];
}
- (void)sharePage {
    NSURL *url = [NSURL URLWithString:self.url];
    if (!url) return;
    [self dismissKeyboard];
    UIActivityViewController *sheet = [[UIActivityViewController alloc] initWithActivityItems:@[url] applicationActivities:nil];
    sheet.popoverPresentationController.sourceView = self.share;
    sheet.popoverPresentationController.sourceRect = self.share.bounds;
    [self presentViewController:sheet animated:YES completion:nil];
}
- (NSArray<UIKeyCommand *> *)keyCommands {
    UIKeyCommand *escape = [UIKeyCommand keyCommandWithInput:UIKeyInputEscape modifierFlags:0 action:@selector(escape)];
    if (self.fullscreen) return @[escape];
    return @[
        [UIKeyCommand keyCommandWithInput:@"l" modifierFlags:UIKeyModifierCommand action:@selector(focusAddress)],
        [UIKeyCommand keyCommandWithInput:@"r" modifierFlags:UIKeyModifierCommand action:@selector(refresh)],
        [UIKeyCommand keyCommandWithInput:@"[" modifierFlags:UIKeyModifierCommand action:@selector(goBack)],
        [UIKeyCommand keyCommandWithInput:@"]" modifierFlags:UIKeyModifierCommand action:@selector(goForward)],
        escape,
    ];
}
- (void)textFieldDidBeginEditing:(UITextField *)field {
    [self styleToolbar];
    [self stopMomentum];
    dispatch_async(dispatch_get_main_queue(), ^{ [field selectAll:nil]; });
}
- (BOOL)textFieldShouldReturn:(UITextField *)field {
    NSString *input = field.text;
    [field resignFirstResponder];
    if (self.page.session) ScoutInput(self.page.session, "navigate", (char *)input.UTF8String);
    return YES;
}
- (void)textFieldDidEndEditing:(UITextField *)field {
    field.text = self.url;
    [self styleToolbar];
}

- (void)tap:(UITapGestureRecognizer *)tap {
    if (self.momentum) { [self stopMomentum]; return; }
    if (self.address.isFirstResponder) { [self dismissKeyboard]; return; }
    if (self.fullscreen) [self showExitButton];
    CGPoint p = [self.page pointInViewport:tap];
    if (self.page.session) ScoutTap(self.page.session, p.x, p.y);
}

- (void)wheel:(UIPanGestureRecognizer *)wheel {
    if (!self.page.session) return;
    [self stopMomentum];
    CGPoint delta = [wheel translationInView:self.page];
    if (wheel.state == UIGestureRecognizerStateBegan) {
        // UIKit moves locationInView with the accumulated translation. Hit
        // test at the real pointer, even when that synthetic point leaves
        // the viewport or moves over a different scrollable element.
        CGPoint p = [self.page pointInViewport:wheel];
        self.touch = CGPointMake(p.x - delta.x, p.y - delta.y);
    }
    [wheel setTranslation:CGPointZero inView:self.page];
    if (delta.x || delta.y) ScoutScroll(self.page.session, self.touch.x, self.touch.y, -delta.x, -delta.y, 1);
}

- (void)pan:(UIPanGestureRecognizer *)pan {
    if (!self.page.session) return;
    if (pan.state == UIGestureRecognizerStateBegan) {
        [self stopMomentum];
        self.touch = [self.page pointInViewport:pan];
    }
    CGPoint delta = [pan translationInView:self.page];
    [pan setTranslation:CGPointZero inView:self.page];
    ScoutScroll(self.page.session, self.touch.x, self.touch.y, -delta.x, -delta.y, 1);
    if (pan.state == UIGestureRecognizerStateEnded) {
        self.velocity = [pan velocityInView:self.page];
        self.momentum = [CADisplayLink displayLinkWithTarget:self selector:@selector(coast:)];
        [self.momentum addToRunLoop:NSRunLoop.mainRunLoop forMode:NSRunLoopCommonModes];
    }
}

- (void)coast:(CADisplayLink *)link {
    double dt = link.targetTimestamp - link.timestamp;
    CGPoint v = self.velocity;
    if (!self.page.session || (fabs(v.x) < 12 && fabs(v.y) < 12)) { [self stopMomentum]; return; }
    ScoutScroll(self.page.session, self.touch.x, self.touch.y, -v.x * dt, -v.y * dt, 1);
    double friction = exp(-5 * dt);
    self.velocity = CGPointMake(v.x * friction, v.y * friction);
}
@end

// Deltas must be applied in order. Wait on the paint goroutine when the
// main queue is busy, so pending tiles cannot accumulate without bound.
void endFrame(void *raw, uintptr_t session) {
    @autoreleasepool {
        ScoutFrame *frame = (__bridge_transfer ScoutFrame *)raw;
        void (^apply)(void) = ^{
            PageView *page = front.page;
            if (page.session == session) {
                [page presentFrame:frame];
                front.fullscreen = page.fullscreen;
            }
        };
        if (NSThread.isMainThread) apply();
        else dispatch_sync(dispatch_get_main_queue(), apply);
    }
}

void location(uintptr_t session, const char *url, const char *title, int back, int forward, int loading, int unverifiedTLS) {
    @autoreleasepool {
        NSString *address = [NSString stringWithUTF8String:url];
        NSString *name = [NSString stringWithUTF8String:title];
        dispatch_async(dispatch_get_main_queue(), ^{
            BrowserController *c = front;
            if (c.page.session != session) return;
            if (![c.url isEqualToString:address]) {
                [c stopMomentum];
                [c.page resignFirstResponder];
            }
            c.url = address;
            if (!c.address.isFirstResponder) c.address.text = address;
            c.title = name;
            c.back.enabled = back;
            c.forward.enabled = forward;
            c.loading = loading;
            c.unverifiedTLS = unverifiedTLS;
            c.share.enabled = [address hasPrefix:@"https://"] || [address hasPrefix:@"http://"];
            [c styleToolbar];
            c.reload.accessibilityLabel = loading ? @"Stop" : @"Reload";
            [c.reload setImage:[UIImage systemImageNamed:loading ? @"xmark" : @"arrow.clockwise"]
                     forState:UIControlStateNormal];
        });
    }
}

void clipboard(uintptr_t session, const unsigned char *bytes, size_t length) {
    @autoreleasepool {
        NSString *text = [[NSString alloc] initWithBytes:bytes length:length encoding:NSUTF8StringEncoding];
        if (!text) return;
        dispatch_async(dispatch_get_main_queue(), ^{
            PageView *page = front.page;
            if (page.session == session && page.window.windowScene.activationState == UISceneActivationStateForegroundActive) {
                UIPasteboard.generalPasteboard.string = text;
            }
        });
    }
}

void keyboard(uintptr_t session, const char *field) {
    @autoreleasepool {
        NSString *kind = [NSString stringWithUTF8String:field];
        dispatch_async(dispatch_get_main_queue(), ^{
            BrowserController *c = front;
            PageView *p = c.page;
            if (p.session != session || c.address.isFirstResponder) return;
            if (!kind.length) { [p resignFirstResponder]; return; }
            p.secureTextEntry = [kind isEqualToString:@"password"];
            p.keyboardType = UIKeyboardTypeDefault;
            if ([kind isEqualToString:@"email"]) p.keyboardType = UIKeyboardTypeEmailAddress;
            if ([kind isEqualToString:@"tel"]) p.keyboardType = UIKeyboardTypePhonePad;
            if ([kind isEqualToString:@"number"]) p.keyboardType = UIKeyboardTypeNumbersAndPunctuation;
            if ([kind isEqualToString:@"url"]) p.keyboardType = UIKeyboardTypeURL;
            p.returnKeyType = [kind isEqualToString:@"textarea"] ? UIReturnKeyDefault :
                              [kind isEqualToString:@"search"] ? UIReturnKeySearch : UIReturnKeyGo;
            if (p.isFirstResponder) [p reloadInputViews]; else [p becomeFirstResponder];
        });
    }
}

@interface ScoutScene : UIResponder <UIWindowSceneDelegate>
@property(nonatomic, strong) UIWindow *window;
@property(nonatomic, strong) BrowserController *browser;
@end

@implementation ScoutScene
- (void)scene:(UIScene *)scene willConnectToSession:(UISceneSession *)session options:(UISceneConnectionOptions *)options {
    self.window = [[UIWindow alloc] initWithWindowScene:(UIWindowScene *)scene];
    self.browser = [[BrowserController alloc] init];
    self.window.rootViewController = self.browser;
    [self.window makeKeyAndVisible];
}
- (void)sceneDidEnterBackground:(UIScene *)scene {
    [self.browser stopMomentum];
    if (self.browser.page.session) ScoutInput(self.browser.page.session, "hide", NULL);
}
- (void)sceneWillEnterForeground:(UIScene *)scene {
    if (self.browser.page.session) ScoutInput(self.browser.page.session, "show", NULL);
}
- (void)sceneDidDisconnect:(UIScene *)scene {
    [self.browser stopMomentum];
    if (self.browser.page.session) ScoutClose(self.browser.page.session);
    self.browser.page.session = 0;
    self.window = nil;
    self.browser = nil;
}
@end

@interface ScoutApp : UIResponder <UIApplicationDelegate>
@end

@implementation ScoutApp
@end

int main(int argc, char *argv[]) {
    @autoreleasepool {
        return UIApplicationMain(argc, argv, nil, NSStringFromClass(ScoutApp.class));
    }
}
