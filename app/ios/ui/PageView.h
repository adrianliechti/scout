#import <UIKit/UIKit.h>
#import "engine.h"

@class ScoutFrame;

// A single viewport. The native scroll view moves the cached document even
// while the tab is running a script or painting new tiles.
@interface PageView : UIScrollView <UIKeyInput, UIScrollViewDelegate>
@property(nonatomic) uintptr_t session;
@property(nonatomic, readonly) BOOL fullscreen;
@property(nonatomic) UIKeyboardType keyboardType;
@property(nonatomic) UIReturnKeyType returnKeyType;
@property(nonatomic) UITextAutocorrectionType autocorrectionType;
@property(nonatomic) UITextAutocapitalizationType autocapitalizationType;
@property(nonatomic, getter=isSecureTextEntry) BOOL secureTextEntry;
@property(nonatomic, strong, readwrite) UIView *inputAccessoryView;
- (void)presentFrame:(ScoutFrame *)frame;
- (CGPoint)pointInViewport:(UIGestureRecognizer *)gesture;
@end
