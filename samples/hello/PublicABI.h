// SPDX-License-Identifier: MIT
// Independently written declarations for the public APIs used by this sample.
// This is an arm64 ABI subset, not an Apple SDK or a general UIKit header.
#ifndef SINAPIS_HELLO_PUBLIC_ABI_H
#define SINAPIS_HELLO_PUBLIC_ABI_H

typedef __typeof__(__objc_yes) BOOL;
typedef unsigned long NSUInteger;
typedef long NSInteger;
typedef double CGFloat;
typedef struct { CGFloat x, y; } CGPoint;
typedef struct { CGFloat width, height; } CGSize;
typedef struct { CGPoint origin; CGSize size; } CGRect;
#define YES __objc_yes
#define NO __objc_no
#define nil ((id)0)

@class NSString, NSArray, NSDictionary, UIColor, UIFont, UILabel;
@class NSLayoutAnchor, NSLayoutDimension, NSLayoutConstraint, UILayoutGuide;
@class UIViewController, UIWindow, UIApplication, UITextField;

__attribute__((objc_root_class))
@interface NSObject
+ (instancetype)alloc;
+ (Class)class;
- (instancetype)init;
@end

@interface NSString : NSObject
+ (instancetype)stringWithFormat:(NSString *)format, ...;
@property(readonly) NSUInteger length;
@end

@interface NSArray : NSObject
+ (instancetype)arrayWithObjects:(const id [])objects count:(NSUInteger)count;
@end

@interface NSDictionary : NSObject
@end

extern void NSLog(NSString *format, ...);
extern NSString *NSStringFromClass(Class cls);

@interface UIColor : NSObject
+ (UIColor *)systemBackgroundColor;
+ (UIColor *)labelColor;
+ (UIColor *)secondaryLabelColor;
@end

extern NSString *const UIFontTextStyleLargeTitle;
extern NSString *const UIFontTextStyleTitle2;
extern NSString *const UIFontTextStyleBody;

@interface UIFont : NSObject
+ (UIFont *)preferredFontForTextStyle:(NSString *)style;
@end

@interface NSLayoutConstraint : NSObject
@property BOOL active;
@end
@interface NSLayoutAnchor : NSObject
- (NSLayoutConstraint *)constraintEqualToAnchor:(NSLayoutAnchor *)anchor;
- (NSLayoutConstraint *)constraintEqualToAnchor:(NSLayoutAnchor *)anchor constant:(CGFloat)value;
@end
@interface NSLayoutDimension : NSLayoutAnchor
- (NSLayoutConstraint *)constraintGreaterThanOrEqualToConstant:(CGFloat)value;
@end
@interface UILayoutGuide : NSObject
@property(readonly) NSLayoutAnchor *topAnchor;
@property(readonly) NSLayoutAnchor *bottomAnchor;
@property(readonly) NSLayoutAnchor *leadingAnchor;
@property(readonly) NSLayoutAnchor *trailingAnchor;
@property(readonly) NSLayoutDimension *widthAnchor;
@end

@interface UIResponder : NSObject
- (BOOL)resignFirstResponder;
@end
@interface UIView : UIResponder
- (instancetype)initWithFrame:(CGRect)frame;
- (void)addSubview:(UIView *)view;
@property BOOL translatesAutoresizingMaskIntoConstraints;
@property(strong) UIColor *backgroundColor;
@property(copy) NSString *accessibilityLabel;
@property(copy) NSString *accessibilityIdentifier;
@property(readonly) UILayoutGuide *safeAreaLayoutGuide;
@property(readonly) UILayoutGuide *keyboardLayoutGuide;
@property(readonly) NSLayoutAnchor *topAnchor;
@property(readonly) NSLayoutAnchor *bottomAnchor;
@property(readonly) NSLayoutAnchor *leadingAnchor;
@property(readonly) NSLayoutAnchor *trailingAnchor;
@property(readonly) NSLayoutDimension *widthAnchor;
@property(readonly) NSLayoutDimension *heightAnchor;
@end
@interface UILabel : UIView
@property(copy) NSString *text;
@property(strong) UIFont *font;
@property(strong) UIColor *textColor;
@property NSInteger numberOfLines;
@property BOOL adjustsFontForContentSizeCategory;
@end
@interface UIControl : UIView
- (void)addTarget:(id)target action:(SEL)action forControlEvents:(NSUInteger)events;
@end
@interface UIButton : UIControl
+ (instancetype)buttonWithType:(NSInteger)type;
- (void)setTitle:(NSString *)title forState:(NSUInteger)state;
@property(readonly) UILabel *titleLabel;
@end
@protocol UITextFieldDelegate
@optional
- (BOOL)textFieldShouldReturn:(UITextField *)textField;
@end
@interface UITextField : UIControl
@property(copy) NSString *text;
@property(copy) NSString *placeholder;
@property(strong) UIFont *font;
@property(strong) UIColor *textColor;
@property(weak) id<UITextFieldDelegate> delegate;
@property BOOL adjustsFontForContentSizeCategory;
@property NSInteger borderStyle;
@property NSInteger keyboardType;
@property NSInteger autocapitalizationType;
@property NSInteger autocorrectionType;
@property NSInteger spellCheckingType;
@property NSInteger returnKeyType;
@property NSInteger clearButtonMode;
@end
@interface UIScrollView : UIView
@property(readonly) UILayoutGuide *contentLayoutGuide;
@property(readonly) UILayoutGuide *frameLayoutGuide;
@property NSInteger keyboardDismissMode;
@end
@interface UIStackView : UIView
- (instancetype)initWithArrangedSubviews:(NSArray *)views;
@property NSInteger axis;
@property CGFloat spacing;
@end
@interface UIViewController : UIResponder
@property(strong) UIView *view;
- (void)viewDidLoad;
- (void)viewDidAppear:(BOOL)animated;
@end
@interface UIScreen : NSObject
+ (UIScreen *)mainScreen;
@property(readonly) CGRect bounds;
@end
@interface UIWindow : UIView
@property(strong) UIViewController *rootViewController;
- (void)makeKeyAndVisible;
@end
@protocol UIApplicationDelegate
@optional
- (BOOL)application:(UIApplication *)application didFinishLaunchingWithOptions:(NSDictionary *)options;
- (void)applicationDidBecomeActive:(UIApplication *)application;
- (void)applicationWillResignActive:(UIApplication *)application;
- (void)applicationDidEnterBackground:(UIApplication *)application;
@end
@interface UIApplication : UIResponder
@end
extern int UIApplicationMain(int argc, char **argv, NSString *principalClassName, NSString *delegateClassName);

enum {
    UIControlEventTouchUpInside = 1UL << 6,
    UIControlEventEditingChanged = 1UL << 17,
    UIControlEventEditingDidEndOnExit = 1UL << 19,
    UIControlStateNormal = 0,
    UIButtonTypeSystem = 1,
    UILayoutConstraintAxisVertical = 1,
    UITextBorderStyleRoundedRect = 3,
    UIKeyboardTypeASCIICapable = 1,
    UITextAutocapitalizationTypeNone = 0,
    UITextAutocorrectionTypeNo = 1,
    UITextSpellCheckingTypeNo = 1,
    UIReturnKeyDone = 9,
    UITextFieldViewModeWhileEditing = 1,
    UIScrollViewKeyboardDismissModeOnDrag = 1,
};
#endif
