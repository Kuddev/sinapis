// SPDX-License-Identifier: MIT
#import "PublicABI.h"

@interface HelloViewController : UIViewController <UITextFieldDelegate> {
    NSUInteger _tapCount;
    UILabel *_countLabel;
    UITextField *_textField;
}
@end

@implementation HelloViewController
- (void)viewDidLoad {
    [super viewDidLoad];
    self.view.backgroundColor = [UIColor systemBackgroundColor];

    UILabel *title = [[UILabel alloc] init];
    title.text = @"Sinapis Hello";
    title.font = [UIFont preferredFontForTextStyle:UIFontTextStyleLargeTitle];
    title.textColor = [UIColor labelColor];
    title.numberOfLines = 0;
    title.adjustsFontForContentSizeCategory = YES;
    title.accessibilityIdentifier = @"hello.title";

    _countLabel = [[UILabel alloc] init];
    _countLabel.text = @"Taps: 0";
    _countLabel.font = [UIFont preferredFontForTextStyle:UIFontTextStyleTitle2];
    _countLabel.textColor = [UIColor labelColor];
    _countLabel.numberOfLines = 0;
    _countLabel.adjustsFontForContentSizeCategory = YES;
    _countLabel.accessibilityIdentifier = @"hello.count";

    UIButton *button = [UIButton buttonWithType:UIButtonTypeSystem];
    [button setTitle:@"Tap me" forState:UIControlStateNormal];
    button.titleLabel.font = [UIFont preferredFontForTextStyle:UIFontTextStyleBody];
    button.titleLabel.adjustsFontForContentSizeCategory = YES;
    button.titleLabel.numberOfLines = 0;
    button.accessibilityIdentifier = @"hello.tap";
    [button addTarget:self action:@selector(tap:) forControlEvents:UIControlEventTouchUpInside];
    [button.heightAnchor constraintGreaterThanOrEqualToConstant:44].active = YES;

    UILabel *inputLabel = [[UILabel alloc] init];
    inputLabel.text = @"English text";
    inputLabel.font = [UIFont preferredFontForTextStyle:UIFontTextStyleBody];
    inputLabel.textColor = [UIColor secondaryLabelColor];
    inputLabel.numberOfLines = 0;
    inputLabel.adjustsFontForContentSizeCategory = YES;

    _textField = [[UITextField alloc] init];
    _textField.placeholder = @"Type hello here";
    _textField.accessibilityLabel = @"English text";
    _textField.accessibilityIdentifier = @"hello.input";
    _textField.font = [UIFont preferredFontForTextStyle:UIFontTextStyleBody];
    _textField.textColor = [UIColor labelColor];
    _textField.adjustsFontForContentSizeCategory = YES;
    _textField.borderStyle = UITextBorderStyleRoundedRect;
    _textField.keyboardType = UIKeyboardTypeASCIICapable;
    _textField.autocapitalizationType = UITextAutocapitalizationTypeNone;
    _textField.autocorrectionType = UITextAutocorrectionTypeNo;
    _textField.spellCheckingType = UITextSpellCheckingTypeNo;
    _textField.returnKeyType = UIReturnKeyDone;
    _textField.clearButtonMode = UITextFieldViewModeWhileEditing;
    _textField.delegate = self;
    [_textField addTarget:self action:@selector(textChanged:) forControlEvents:UIControlEventEditingChanged];
    [_textField.heightAnchor constraintGreaterThanOrEqualToConstant:44].active = YES;

    UIScrollView *scroll = [[UIScrollView alloc] init];
    scroll.translatesAutoresizingMaskIntoConstraints = NO;
    scroll.keyboardDismissMode = UIScrollViewKeyboardDismissModeOnDrag;
    [self.view addSubview:scroll];
    UILayoutGuide *safe = self.view.safeAreaLayoutGuide;
    [scroll.topAnchor constraintEqualToAnchor:safe.topAnchor].active = YES;
    [scroll.bottomAnchor constraintEqualToAnchor:self.view.keyboardLayoutGuide.topAnchor].active = YES;
    [scroll.leadingAnchor constraintEqualToAnchor:safe.leadingAnchor].active = YES;
    [scroll.trailingAnchor constraintEqualToAnchor:safe.trailingAnchor].active = YES;

    UIStackView *stack = [[UIStackView alloc] initWithArrangedSubviews:@[title, _countLabel, button, inputLabel, _textField]];
    stack.axis = UILayoutConstraintAxisVertical;
    stack.spacing = 16;
    stack.translatesAutoresizingMaskIntoConstraints = NO;
    [scroll addSubview:stack];
    [stack.topAnchor constraintEqualToAnchor:scroll.contentLayoutGuide.topAnchor constant:24].active = YES;
    [stack.leadingAnchor constraintEqualToAnchor:scroll.contentLayoutGuide.leadingAnchor constant:24].active = YES;
    [stack.trailingAnchor constraintEqualToAnchor:scroll.contentLayoutGuide.trailingAnchor constant:-24].active = YES;
    [stack.bottomAnchor constraintEqualToAnchor:scroll.contentLayoutGuide.bottomAnchor constant:-24].active = YES;
    [stack.widthAnchor constraintEqualToAnchor:scroll.frameLayoutGuide.widthAnchor constant:-48].active = YES;
}

- (void)viewDidAppear:(BOOL)animated {
    [super viewDidAppear:animated];
    NSLog(@"[SinapisHello] visible bundle=dev.sinapis.hello");
}

- (void)tap:(id)sender {
    (void)sender;
    ++_tapCount;
    _countLabel.text = [NSString stringWithFormat:@"Taps: %lu", _tapCount];
    NSLog(@"[SinapisHello] tap count=%lu", _tapCount);
}

- (void)textChanged:(UITextField *)field {
    NSLog(@"[SinapisHello] input length=%lu", field.text.length);
}

- (BOOL)textFieldShouldReturn:(UITextField *)field {
    [field resignFirstResponder];
    NSLog(@"[SinapisHello] input done length=%lu", field.text.length);
    return YES;
}
@end

@interface HelloAppDelegate : UIResponder <UIApplicationDelegate>
@property(strong) UIWindow *window;
@end

@implementation HelloAppDelegate
- (BOOL)application:(UIApplication *)application didFinishLaunchingWithOptions:(NSDictionary *)options {
    (void)application;
    (void)options;
    self.window = [[UIWindow alloc] initWithFrame:[UIScreen mainScreen].bounds];
    self.window.rootViewController = [[HelloViewController alloc] init];
    [self.window makeKeyAndVisible];
    NSLog(@"[SinapisHello] launch bundle=dev.sinapis.hello version=1.0");
    return YES;
}
- (void)applicationDidBecomeActive:(UIApplication *)application {
    (void)application;
    NSLog(@"[SinapisHello] active");
}
- (void)applicationWillResignActive:(UIApplication *)application {
    (void)application;
    NSLog(@"[SinapisHello] inactive");
}
- (void)applicationDidEnterBackground:(UIApplication *)application {
    (void)application;
    NSLog(@"[SinapisHello] background");
}
@end

int main(int argc, char **argv) {
    @autoreleasepool {
        NSLog(@"[SinapisHello] entry");
        return UIApplicationMain(argc, argv, nil, NSStringFromClass([HelloAppDelegate class]));
    }
}
