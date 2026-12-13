#import <UIKit/UIKit.h>
#import <QuartzCore/QuartzCore.h>
#include <math.h>

// A small, dependency-free guest application for real device acceptance.
// CADisplayLink measures callbacks delivered to this app, not compositor presents.
@interface AcceptanceView : UIViewController <UITableViewDataSource>
@property UILabel *metrics;
@property UILabel *counter;
@property CADisplayLink *displayLink;
@property UISegmentedControl *mode;
@property UISegmentedControl *rate;
@property UITableView *table;
@property UIView *square;
@property NSInteger clicks;
@end

@implementation AcceptanceView {
    double intervals[600];
    size_t intervalCount, cursor;
    CFTimeInterval previous, reported;
}

static int compare(const void *a, const void *b) {
    double x = *(const double *)a, y = *(const double *)b;
    return (x > y) - (x < y);
}

- (void)viewDidLoad {
    [super viewDidLoad];
    self.view.backgroundColor = UIColor.systemBackgroundColor;
    self.title = @"Sinapis Acceptance";
    self.metrics = [UILabel new];
    self.metrics.font = [UIFont monospacedDigitSystemFontOfSize:13 weight:UIFontWeightRegular];
    self.metrics.numberOfLines = 0;
    self.metrics.accessibilityIdentifier = @"frame-metrics";
    self.rate = [[UISegmentedControl alloc] initWithItems:@[@"60 Hz", @"120 Hz"]];
    self.rate.selectedSegmentIndex = 0;
    self.rate.accessibilityIdentifier = @"test-rate";
    [self.rate addTarget:self action:@selector(changeRate) forControlEvents:UIControlEventValueChanged];
    self.counter = [UILabel new];
    self.counter.text = @"Taps: 0";
    self.counter.accessibilityIdentifier = @"tap-counter";
    UIButton *tap = [UIButton buttonWithType:UIButtonTypeSystem];
    [tap setTitle:@"Tap to verify input" forState:UIControlStateNormal];
    tap.accessibilityIdentifier = @"increment";
    [tap addTarget:self action:@selector(increment) forControlEvents:UIControlEventTouchUpInside];
    self.mode = [[UISegmentedControl alloc] initWithItems:@[@"List", @"Animation"]];
    self.mode.selectedSegmentIndex = 0;
    self.mode.accessibilityIdentifier = @"test-mode";
    [self.mode addTarget:self action:@selector(changeMode) forControlEvents:UIControlEventValueChanged];
    UIStackView *header = [[UIStackView alloc] initWithArrangedSubviews:@[self.metrics,self.counter,tap,self.mode,self.rate]];
    header.axis = UILayoutConstraintAxisVertical;
    header.spacing = 12;
    header.translatesAutoresizingMaskIntoConstraints = NO;
    [self.view addSubview:header];
    self.table = [[UITableView alloc] initWithFrame:CGRectZero style:UITableViewStylePlain];
    self.table.dataSource = self;
    self.table.accessibilityIdentifier = @"scroll-list";
    self.table.translatesAutoresizingMaskIntoConstraints = NO;
    [self.view addSubview:self.table];
    self.square = [[UIView alloc] initWithFrame:CGRectMake(32,280,64,64)];
    self.square.backgroundColor = UIColor.systemGreenColor;
    self.square.layer.cornerRadius = 12;
    self.square.hidden = YES;
    [self.view addSubview:self.square];
    [NSLayoutConstraint activateConstraints:@[
        [header.topAnchor constraintEqualToAnchor:self.view.safeAreaLayoutGuide.topAnchor constant:16],
        [header.leadingAnchor constraintEqualToAnchor:self.view.leadingAnchor constant:16],
        [header.trailingAnchor constraintEqualToAnchor:self.view.trailingAnchor constant:-16],
        [self.table.topAnchor constraintEqualToAnchor:header.bottomAnchor constant:16],
        [self.table.leadingAnchor constraintEqualToAnchor:self.view.leadingAnchor],
        [self.table.trailingAnchor constraintEqualToAnchor:self.view.trailingAnchor],
        [self.table.bottomAnchor constraintEqualToAnchor:self.view.safeAreaLayoutGuide.bottomAnchor]
    ]];
    self.displayLink = [CADisplayLink displayLinkWithTarget:self selector:@selector(frame:)];
    [self changeRate];
    [self.displayLink addToRunLoop:NSRunLoop.mainRunLoop forMode:NSRunLoopCommonModes];
    NSLog(@"SINAPIS_ACCEPTANCE ready bundle=%@", NSBundle.mainBundle.bundleIdentifier);
}

- (void)increment {
    self.clicks++;
    self.counter.text = [NSString stringWithFormat:@"Taps: %ld",(long)self.clicks];
    NSLog(@"SINAPIS_ACCEPTANCE taps=%ld",(long)self.clicks);
}

- (void)changeRate {
    int target = self.rate.selectedSegmentIndex == 1 ? 120 : 60;
    self.displayLink.preferredFrameRateRange = CAFrameRateRangeMake(30, target, target);
    // 切换时清空旧档位样本，避免把两种帧率混进同一个统计窗口。
    previous = reported = 0;
    intervalCount = cursor = 0;
    self.metrics.text = [NSString stringWithFormat:@"Target %d Hz\nCollecting app frame callbacks", target];
    [self changeMode];
}

- (void)changeMode {
    BOOL animation = self.mode.selectedSegmentIndex == 1;
    self.table.hidden = animation;
    self.square.hidden = !animation;
    [self.square.layer removeAllAnimations];
    self.square.transform = CGAffineTransformIdentity;
    if (animation && !UIAccessibilityIsReduceMotionEnabled()) {
        CGFloat travel = MAX(0,self.view.bounds.size.width-128);
        CABasicAnimation *move = [CABasicAnimation animationWithKeyPath:@"transform"];
        move.fromValue = [NSValue valueWithCATransform3D:CATransform3DIdentity];
        move.toValue = [NSValue valueWithCATransform3D:CATransform3DMakeTranslation(travel,200,0)];
        move.duration = 1;
        move.autoreverses = YES;
        move.repeatCount = HUGE_VALF;
        move.timingFunction = [CAMediaTimingFunction functionWithName:kCAMediaTimingFunctionLinear];
        move.preferredFrameRateRange = self.displayLink.preferredFrameRateRange;
        [self.square.layer addAnimation:move forKey:@"travel"];
    }
}

- (NSInteger)tableView:(UITableView *)tableView numberOfRowsInSection:(NSInteger)section { return 1000; }
- (UITableViewCell *)tableView:(UITableView *)tableView cellForRowAtIndexPath:(NSIndexPath *)indexPath {
    UITableViewCell *cell = [tableView dequeueReusableCellWithIdentifier:@"row"];
    if (!cell) { cell = [[UITableViewCell alloc] initWithStyle:UITableViewCellStyleSubtitle reuseIdentifier:@"row"]; }
    cell.textLabel.text = [NSString stringWithFormat:@"Row %ld",(long)indexPath.row+1];
    cell.detailTextLabel.text = @"Scroll, return, and verify preserved position";
    return cell;
}

- (void)frame:(CADisplayLink *)link {
    if (previous > 0 && link.timestamp > previous) {
        intervals[cursor] = (link.timestamp-previous)*1000;
        cursor = (cursor+1)%600;
        intervalCount = MIN(intervalCount+1,600);
    }
    previous = link.timestamp;
    if (link.timestamp-reported < 1 || intervalCount == 0) { return; }
    reported = link.timestamp;
    double sorted[600],sum=0;
    for (size_t i=0;i<intervalCount;i++) { sorted[i]=intervals[i];sum+=intervals[i]; }
    qsort(sorted,intervalCount,sizeof(double),compare);
    double p95=sorted[(intervalCount-1)*95/100],p99=sorted[(intervalCount-1)*99/100];
    double fps=1000.0*intervalCount/sum;
    self.metrics.text = [NSString stringWithFormat:@"Target %.0f Hz · app callbacks %.1f fps\nP95 %.2f ms · P99 %.2f ms",link.preferredFrameRateRange.preferred,fps,p95,p99];
    NSLog(@"SINAPIS_ACCEPTANCE fps=%.2f p95_ms=%.3f p99_ms=%.3f samples=%zu",fps,p95,p99,intervalCount);
}

- (void)viewDidDisappear:(BOOL)animated { [super viewDidDisappear:animated];self.displayLink.paused=YES; }
- (void)viewDidAppear:(BOOL)animated { [super viewDidAppear:animated];previous=0;self.displayLink.paused=NO; }
@end

@interface AcceptanceApp : UIResponder <UIApplicationDelegate>
@property (nonatomic,strong) UIWindow *window;
@end
@implementation AcceptanceApp
- (BOOL)application:(UIApplication *)application didFinishLaunchingWithOptions:(NSDictionary *)options {
    self.window = [[UIWindow alloc] initWithFrame:UIScreen.mainScreen.bounds];
    self.window.rootViewController = [[UINavigationController alloc] initWithRootViewController:[AcceptanceView new]];
    [self.window makeKeyAndVisible];
    return YES;
}
@end

int main(int argc,char **argv) {
    @autoreleasepool { return UIApplicationMain(argc,argv,nil,NSStringFromClass(AcceptanceApp.class)); }
}
