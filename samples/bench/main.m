// SPDX-License-Identifier: MIT
#import "DeviceABI.h"
#include "Metrics.h"
#include "Motion.h"

typedef enum {
    Baseline, Settings, Pages, Photos, Decode, Layers, Web, Video, Mixed,
    Compute, Pointer, Copy, Disk, Inertia, Snap, Cards, Reveal, Online, Network,
    Parallel, Rear, Front, Music, MusicPhotos, MusicWeb, Typing, TouchList, TouchPages, TouchDrag, SceneCount
} Scene;

typedef struct {
    NSString *__unsafe_unretained key, *__unsafe_unretained title, *__unsafe_unretained unit;
} Scenario;

static const Scenario tests[] = {
    {@"baseline", @"基础动画", @"updates"},
    {@"settings", @"设置列表", @"updates"},
    {@"pages", @"桌面横滑", @"updates"},
    {@"photos", @"相册滚动", @"updates"},
    {@"decode", @"图像解码与绘制", @"images"},
    {@"layers", @"半透明图层合成", @"updates"},
    {@"web", @"离线网页滚动", @"updates"},
    {@"video", @"本地高清视频", @"media_ms"},
    {@"mixed", @"视频与信息流", @"updates"},
    {@"compute", @"整数运算", @"iterations"},
    {@"pointer", @"跨页依赖读取", @"loads"},
    {@"copy", @"内存复制", @"bytes"},
    {@"disk", @"文件写入与读回", @"bytes"},
    {@"inertia", @"列表甩动与反向", @"updates"},
    {@"snap", @"连续翻页与吸附", @"updates"},
    {@"cards", @"多层卡片拖移", @"updates"},
    {@"reveal", @"模拟解锁上滑", @"updates"},
    {@"online", @"联网网页加载与滚动", @"updates"},
    {@"network", @"网络串行请求", @"bytes"},
    {@"parallel", @"网络并发请求", @"bytes"},
    {@"rear", @"后置摄像头", @"samples"},
    {@"front", @"前置摄像头", @"samples"},
    {@"music", @"双声道连续播放", @"media_ms"},
    {@"music-photos", @"播放与相册滚动", @"media_ms"},
    {@"music-web", @"播放与网页滚动", @"media_ms"},
    {@"typing", @"键入、退格和提交", @"edits"},
    {@"touch-list", @"手势 · 上下滚动", @"moving_frames"},
    {@"touch-pages", @"手势 · 左右翻页", @"moving_frames"},
    {@"touch-drag", @"手势 · 拖动卡片", @"moving_frames"},
};
_Static_assert(sizeof(tests) / sizeof(tests[0]) == SceneCount, "missing scene");
enum { Nodes = 1 << 20, CopyBytes = 1 << 20, FileBytes = 64 << 10 };

static CGRect rect(double x, double y, double w, double h) {
    return (CGRect){{x,y},{w,h}};
}
static UIColor *color(unsigned rgb) {
    return [UIColor colorWithRed:(rgb >> 16)/255.0 green:((rgb >> 8)&255)/255.0
                            blue:(rgb&255)/255.0 alpha:1];
}
static double wallMS(void) {
    return [NSDate date].timeIntervalSince1970 * 1000;
}
static double memoryMiB(void) {
    TaskMemory m = {0};
    unsigned length = sizeof(m) / sizeof(int);
    if (task_info(mach_task_self_, 20, (int *)&m, &length) != 0 || length < 4) return -1;
    return m.residentBytes / 1048576.0;
}
static NSString *resource(NSString *stem, NSString *ext) {
    return [[NSBundle mainBundle] pathForResource:stem ofType:ext];
}
static UILabel *label(UIView *parent, CGRect frame, double size, unsigned rgb, NSString *text) {
    UILabel *l = [[UILabel alloc] initWithFrame:frame];
    l.text = text;
    l.textColor = color(rgb);
    l.font = [UIFont systemFontOfSize:size weight:0.35];
    l.adjustsFontSizeToFitWidth = YES;
    [parent addSubview:l];
    return l;
}
static UIView *panel(UIView *parent, CGRect frame, unsigned rgb, double radius) {
    UIView *v = [[UIView alloc] initWithFrame:frame];
    v.backgroundColor = color(rgb);
    v.layer.cornerRadius = radius;
    v.clipsToBounds = YES;
    [parent addSubview:v];
    return v;
}
static UIButton *button(UIView *parent, CGRect frame, NSString *name, id target, SEL action) {
    UIButton *b = [UIButton buttonWithType:UIButtonTypeSystem];
    b.frame = frame;
    b.layer.cornerRadius = 13;
    b.backgroundColor = color(0x1d3340);
    [b setTitle:name forState:0];
    [b setTitleColor:color(0x86f5cf) forState:0];
    [b addTarget:target action:action forControlEvents:UIControlEventTouchUpInside];
    [parent addSubview:b];
    return b;
}

@interface BenchController : UIViewController
- (void)suspend;
- (void)observeTouch:(UIEvent *)event;
@end

@implementation BenchController {
    UIView *_canvas, *_marker, *_bar;
    UILabel *_title, *_caption, *_live;
    UIButton *_toggle, *_copy;
    CADisplayLink *_link;
    NSMutableArray *_results;
    NSString *_runID, *_path, *_error, *_tmp;
    NSData *_json;
    UIScrollView *_scroll;
    NSMutableArray *_items;
    UIImageView *_preview;
    WKWebView *_web;
    BOOL _loaded, _began, _waiting, _running;
    AVPlayer *_player;
    AVAudioPlayer *_audio;
    double _audioStart, _audioLast, _deviceStart, _deviceLast, _worstAudioLag;
    unsigned _audioStalls;
    BOOL _audioUnavailable;
    UITextField *_field;
    unsigned _mismatches;
    BOOL _submitted;
    double _firstEdit, _lastEdit, _submitMS, _maxEditGap;
    AVPlayerLayer *_screen;
    Scene _scene, _first, _limit;
    Travel _travel;
    Series _eventLag;
    unsigned _gestures, _coasting;
    CGPoint _origin;
    unsigned _pass, _frames, _warnings;
    double _runStart, _sceneWall, _setup, _started, _previous, _lastUI;
    double _videoStart, _videoEnd, _peak, _rss, _width, _height, _baseline;
    Series _deltas, _work, _lag;
    double _itemMS, _displayMS, _clockMS;
    uint64_t _mainCPU, _processCPU;
    unsigned long _units;
    uint32_t *_nodes, _cursor, _hash;
    unsigned char *_dst;
    NSData *_block;
    NSURLSession *_session;
    NSMutableArray *_requests;
    unsigned _epoch, _sent, _received, _failed, _dropped;
    NSInteger _httpCode, _permission;
    double _loadMS, _transferMS, _cameraStart, _firstCameraMS, _prevCamera;
    BOOL _cameraFound;
    AVCaptureSession *_camera;
    AVCaptureVideoDataOutput *_cameraOutput;
    NSOperationQueue *_cameraQueue;
    Series _cameraDeltas;
}

- (void)viewDidLoad {
    [super viewDidLoad];
    _cameraQueue = [[NSOperationQueue alloc] init];
    _cameraQueue.maxConcurrentOperationCount = 1;
    self.view.backgroundColor = color(0x0a151e);
    _path = [NSHomeDirectory() stringByAppendingPathComponent:@"Documents/SinapisBench.json"];
}

- (void)viewDidAppear:(BOOL)animated {
    [super viewDidAppear:animated];
    if (_began) return;
    _began = YES;
    CGRect bounds = self.view.bounds;
    UIEdgeInsets insets = self.view.safeAreaInsets;
    double x = 18, y = insets.top + 12;
    double w = bounds.size.width - 2*x;
    double bottom = bounds.size.height - insets.bottom - 64;
    _width = w;
    _height = bottom - y - 154;
    label(self.view, rect(x,y,w,19), 12, 0x85f5cd, @"SINAPIS    /    设备性能");
    _title = label(self.view, rect(x,y+23,w,38), 27, 0xf3f7fc, @"正在准备测试");
    _caption = label(self.view, rect(x,y+63,w,23), 14, 0xa1b6c4, @"画面、计算与存储");
    panel(self.view, rect(x,y+95,w,4), 0x263c47, 2);
    _bar = panel(self.view, rect(x,y+95,0,4), 0x61e8b8, 2);
    _canvas = panel(self.view, rect(x,y+113,w,_height), 0x142634, 18);
    _live = label(self.view, rect(x,bottom-35,w,25), 14, 0xc9dce8, @"");
    _live.font = [UIFont monospacedDigitSystemFontOfSize:14 weight:0.35];
    _toggle = button(self.view,rect(x,bottom,(w-12)/2,48),@"停止",self,@selector(toggle));
    _copy = button(self.view,rect(x+(w+12)/2,bottom,(w-12)/2,48),@"复制报告",self,@selector(export));
    [self start];
}

- (void)save:(BOOL)done {
    NSDictionary *report = @{
        @"schema":@1, @"run_id":_runID, @"complete":@(done),
        @"started_unix_ms":@(_runStart), @"updated_unix_ms":@(wallMS()),
        @"active":_running && _scene < SceneCount ? tests[_scene].key : @"",
        @"measuring":@((BOOL)(_running && !_waiting && _scene < SceneCount)),
        @"target_hz":@60, @"scenes":_results, @"bench_version":@"1.6",
        @"gmt_offset_seconds":@([NSTimeZone localTimeZone].secondsFromGMT)
    };
    _json = [NSJSONSerialization dataWithJSONObject:report options:0 error:0];
    if (![_json writeToFile:_path atomically:YES]) {
        _live.text = @"报告写入失败，可复制当前结果";
        NSLog(@"[SinapisBench] write failed");
    }
}
- (void)export {
    if (!_json || _running) return;
    [UIPasteboard generalPasteboard].string = [[NSString alloc] initWithData:_json encoding:4];
    [_copy setTitle:@"已复制 JSON" forState:0];
}
- (void)toggle {
    if (_running) [self suspend];
    else [self start];
}
- (void)start {
    NSString *suite = [[NSBundle mainBundle] objectForInfoDictionaryKey:@"BenchSuite"];
    BOOL touch = [suite isEqualToString:@"touch"];
    BOOL daily = [suite isEqualToString:@"daily"];
    BOOL typing = [suite isEqualToString:@"typing"];
    _first = typing ? Typing : touch ? TouchList : daily ? Music : Baseline;
    _limit = typing ? TouchList : touch ? SceneCount : daily ? Typing : Music;
    _scene = _first;
    _runStart = wallMS();
    _runID = [NSUUID UUID].UUIDString;
    _results = [NSMutableArray array];
    _running = YES;
    _baseline = 0;
    [UIApplication sharedApplication].idleTimerDisabled = YES;
    [_toggle setTitle:@"停止" forState:0];
    _copy.hidden = YES;
    [self prepare];
    _link = [CADisplayLink displayLinkWithTarget:self selector:@selector(tick:)];
    _link.preferredFramesPerSecond = 60;
    [_link addToRunLoop:[NSRunLoop mainRunLoop] forMode:NSRunLoopCommonModes];
}

- (void)clear {
    _epoch++;
    [_session invalidateAndCancel];
    _session = nil;
    _requests = nil;
    if (_camera) {
        AVCaptureSession *old = _camera;
        [_cameraOutput setSampleBufferDelegate:nil queue:0];
        _cameraOutput = nil;
        _camera = nil;
        [_cameraQueue addOperationWithBlock:^{ [old stopRunning]; }];
    }
    if (_audio) {
        [_audio stop];
        _audio = nil;
        [[AVAudioSession sharedInstance] setActive:NO error:0];
    }
    [_field resignFirstResponder];
    _field = nil;
    [_player pause];
    [_screen removeFromSuperlayer];
    _screen = nil;
    _player = nil;
    _web.navigationDelegate = nil;
    [_web stopLoading];
    _web = nil;
    _scroll = nil;
    _marker = nil;
    _preview = nil;
    _items = nil;
    if (_tmp) {
        [[NSFileManager defaultManager] removeItemAtPath:_tmp error:0];
        _tmp = nil;
    }
    _block = nil;
    free(_nodes);
    _nodes = 0;
    free(_dst);
    _dst = 0;
    CGRect frame = _canvas.frame;
    [_canvas removeFromSuperview];
    _canvas = panel(self.view,frame,0x142634,18);
}
- (void)setProgress:(double)fraction {
    CGRect frame = _bar.frame;
    frame.size.width = _width * fraction;
    _bar.frame = frame;
}
- (void)suspend {
    if (!_running) return;
    [self finish:@"interrupted" reason:@"测试已中断"];
}
- (void)didReceiveMemoryWarning {
    [super didReceiveMemoryWarning];
    _warnings++;
}

- (NSInteger)tableView:(UITableView *)table numberOfRowsInSection:(NSInteger)section {
    (void)table;
    (void)section;
    return 1200;
}
- (UITableViewCell *)tableView:(UITableView *)table cellForRowAtIndexPath:(NSIndexPath *)index {
    UITableViewCell *cell = [table dequeueReusableCellWithIdentifier:@"row"];
    if (!cell) {
        cell = [[UITableViewCell alloc] initWithStyle:3 reuseIdentifier:@"row"];
        cell.backgroundColor = color(0x142634);
        cell.textLabel.textColor = color(0xe9f1f4);
        cell.detailTextLabel.textColor = color(0x9db9c7);
        cell.accessoryType = 1;
    }
    NSArray *names = @[@"外观与显示",@"通知",@"声音与触感",@"开发工具",@"通用",@"网络",@"存储空间",@"辅助功能"];
    NSInteger i = index.row;
    cell.textLabel.text = names[i % 8];
    cell.detailTextLabel.text = [NSString stringWithFormat:@"设备配置    %04ld",i+1];
    return cell;
}
- (void)list:(double)y {
    UITableView *table = [[UITableView alloc] initWithFrame:rect(0,y,_width,_height-y) style:0];
    table.dataSource = self;
    table.allowsSelection = NO;
    table.rowHeight = 64;
    table.estimatedRowHeight = 0;
    table.contentInsetAdjustmentBehavior = 2;
    [_canvas addSubview:table];
    [table reloadData];
    [table layoutIfNeeded];
    _scroll = table;
}
- (void)photos:(BOOL)horizontal {
    _scroll = [[UIScrollView alloc] initWithFrame:_canvas.bounds];
    _scroll.contentInsetAdjustmentBehavior = 2;
    [_canvas addSubview:_scroll];
    if (horizontal) {
        _scroll.contentSize = (CGSize){_width*5,_height};
        unsigned colors[] = {0x4384ef,0x20b498,0xed7d55,0x8f78ee,0x27678e};
        double cell = _width/4, side = cell*0.68;
        int rows = (int)(_height/cell);
        for (int page = 0; page < 5; page++) {
            for (int i = 0; i < rows*4; i++) {
                double x = page*_width+(i%4)*cell+(cell-side)/2;
                double y = (i/4)*cell+14;
                UIView *icon = panel(_scroll,rect(x,y,side,side),colors[(i+page)%5],side*.24);
                UILabel *n = label(icon,icon.bounds,20,0xffffff,
                                    [NSString stringWithFormat:@"%02d",page*rows*4+i+1]);
                n.textAlignment = 1;
            }
        }
    } else {
        double width = (_width-18)/2;
        _scroll.contentSize = (CGSize){_width,18*(width+6)+6};
        NSMutableArray *tiles = [NSMutableArray array];
        for (int i = 0; i < 6; i++) {
            NSData *d = [NSData dataWithContentsOfFile:resource([NSString stringWithFormat:@"tile%d",i],@"jpg")];
            UIImage *image = [[UIImage imageWithData:d] imageByPreparingForDisplay];
            if (!image) { _error = @"图片资源无法解码"; return; }
            [tiles addObject:image];
        }
        for (int i = 0; i < 36; i++) {
            UIImageView *v = [[UIImageView alloc] initWithFrame:
                rect(6+(i%2)*(width+6),6+(i/2)*(width+6),width,width)];
            v.image = tiles[i%6];
            v.contentMode = 2;
            v.clipsToBounds = YES;
            v.layer.cornerRadius = 10;
            [_scroll addSubview:v];
        }
    }
}

- (void)webView:(WKWebView *)view didFinishNavigation:(id)navigation {
    (void)navigation;
    if (_web == view) {
        _loadMS = (CACurrentMediaTime()-_setup)*1000;
        _loaded = YES;
    }
}
- (void)webView:(WKWebView *)view didFailNavigation:(id)nav withError:(id)error {
    (void)nav;
    (void)error;
    if (_web == view) _error = @"WebKit 加载失败";
}
- (void)webView:(WKWebView *)view didFailProvisionalNavigation:(id)nav withError:(id)error {
    [self webView:view didFailNavigation:nav withError:error];
}
- (void)webViewWebContentProcessDidTerminate:(WKWebView *)view {
    if (_web == view) _error = @"网页内容进程退出";
}

- (void)webView:(WKWebView *)view decidePolicyForNavigationResponse:(WKNavigationResponse *)response
        decisionHandler:(void (^)(NSInteger))reply {
    if (view == _web && _scene == Online && response.forMainFrame) {
        _httpCode = response.response.statusCode;
        if (_httpCode < 200 || _httpCode >= 300) {
            _error = [NSString stringWithFormat:@"远程网页 HTTP %ld",_httpCode];
            reply(0);
            return;
        }
    }
    reply(1);
}

- (void)requestSample {
    unsigned epoch = _epoch;
    NSString *address = [[NSBundle mainBundle] objectForInfoDictionaryKey:@"BenchProbeURL"];
    NSURLRequest *request = [NSURLRequest requestWithURL:[NSURL URLWithString:address]
                                            cachePolicy:1 timeoutInterval:10];
    double start = CACurrentMediaTime();
    _sent++;
    [[_session dataTaskWithRequest:request completionHandler:^(NSData *body, NSHTTPURLResponse *response,
                                                               NSError *error) {
        if (epoch != self->_epoch || !self->_running) return;
        self->_received++;
        NSInteger code = response.statusCode;
        double now = CACurrentMediaTime();
        [self->_requests addObject:@{@"http":@(code), @"error":@(error.code),
             @"bytes":@(body.length), @"elapsed_ms":@((now-start)*1000)}];
        if (error || !body.length || code < 200 || code >= 300) {
            self->_failed++;
        } else {
            self->_units += body.length;
        }
        self->_transferMS = (now-self->_started)*1000;
        if (self->_scene == Network && self->_sent < 4) [self requestSample];
    }] resume];
}

- (void)startCamera:(AVCaptureDevice *)device {
    NSError *failure = nil;
    AVCaptureDeviceInput *input = [AVCaptureDeviceInput deviceInputWithDevice:device error:&failure];
    if (!input) {
        _error = [NSString stringWithFormat:@"摄像头输入失败 %ld",failure.code];
        return;
    }
    AVCaptureSession *session = [[AVCaptureSession alloc] init];
    AVCaptureVideoDataOutput *output = [[AVCaptureVideoDataOutput alloc] init];
    if (![session canAddInput:input]) { _error = @"摄像头输入不受支持"; return; }
    [session addInput:input];
    if (![session canAddOutput:output]) { _error = @"摄像头视频输出不可用"; return; }
    output.alwaysDiscardsLateVideoFrames = YES;
    [output setSampleBufferDelegate:self queue:&_dispatch_main_q];
    [session addOutput:output];
    _cameraOutput = output;
    _camera = session;
    _cameraStart = CACurrentMediaTime();
    [_cameraQueue addOperationWithBlock:^{
        [session startRunning];
        if (!session.running) {
            [[NSOperationQueue mainQueue] addOperationWithBlock:^{
                if (self->_camera == session) self->_error = @"无法启动摄像头";
            }];
        }
    }];
}

- (void)openCamera {
    NSInteger position = _scene == Rear ? 1 : 2;
    _permission = [AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeVideo];
    AVCaptureDevice *device = [AVCaptureDevice defaultDeviceWithDeviceType:AVCaptureDeviceTypeBuiltInWideAngleCamera
                                                               mediaType:AVMediaTypeVideo position:position];
    if (!device) { _error = @"未找到对应广角摄像头"; return; }
    _cameraFound = YES;
    if (_permission == 3) { [self startCamera:device]; return; }
    if (_permission != 0) { _error = _permission == 1 ? @"系统限制相机访问" : @"相机访问被拒绝"; return; }
    unsigned epoch = _epoch;
    [AVCaptureDevice requestAccessForMediaType:AVMediaTypeVideo completionHandler:^(BOOL allowed) {
        [[NSOperationQueue mainQueue] addOperationWithBlock:^{
            if (epoch != self->_epoch || !self->_running) return;
            self->_permission = [AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeVideo];
            if (allowed) [self startCamera:device];
            else self->_error = @"相机访问被拒绝";
        }];
    }];
}

- (void)captureOutput:(AVCaptureVideoDataOutput *)output didOutputSampleBuffer:(void *)sample
       fromConnection:(id)connection {
    (void)connection;
    if (_cameraOutput != output || !sample) return;
    double now = CACurrentMediaTime();
    if (_firstCameraMS < 0) _firstCameraMS = (now-_cameraStart)*1000;
    if (_waiting) return;
    if (_prevCamera) record(&_cameraDeltas,1000*(now-_prevCamera));
    _prevCamera = now;
    _units++;
}
- (void)captureOutput:(AVCaptureVideoDataOutput *)output didDropSampleBuffer:(void *)sample
       fromConnection:(id)connection {
    (void)sample;
    (void)connection;
    if (output == _cameraOutput && !_waiting) _dropped++;
}

- (void)prepare {
    [self clear];
    _error = nil;
    _loaded = NO;
    _httpCode = _sent = _received = _failed = _dropped = 0;
    _permission = -1;
    _firstCameraMS = _transferMS = _loadMS = -1;
    _cameraFound = NO;
    _prevCamera = 0;
    _cameraDeltas = (Series){0};
    _waiting = YES;
    _pass = _frames = _warnings = _units = _cursor = 0;
    _started = _lastUI = _previous = _videoStart = _videoEnd = 0;
    _peak = _rss = memoryMiB();
    _hash = 1234567;
    _work = (Series){0};
    _deltas = (Series){0};
    _lag = (Series){0};
    _itemMS = _displayMS = _clockMS = -1;
    _mainCPU = _processCPU = 0;
    [self save:NO];
    _title.text = tests[_scene].title;
    _caption.text = [NSString stringWithFormat:@"第 %d / %d 项     ·     载入中",_scene-_first+1,_limit-_first];
    _live.text = @"正在准备资源";
    [self setProgress:(_scene-_first)/(double)(_limit-_first)];
    _sceneWall = wallMS();
    _setup = CACurrentMediaTime();
    _gestures = _coasting = 0;
    _eventLag = (Series){0};
    _travel = (Travel){.first = -1};
    _audioStalls = 0;
    _audioUnavailable = NO;
    _audioStart = _audioLast = _deviceStart = _deviceLast = _worstAudioLag = 0;
    if (_scene >= Music && _scene <= MusicWeb) {
        NSString *path = resource(@"reference", @"wav");
        AVAudioSession *session = [AVAudioSession sharedInstance];
        if (!path || ![session setCategory:AVAudioSessionCategoryPlayback error:0] ||
            ![session setActive:YES error:0]) {
            _audioUnavailable = YES;
        } else {
            _audio = [[AVAudioPlayer alloc] initWithContentsOfURL:[NSURL fileURLWithPath:path] error:0];
            if (![_audio play]) {
                _audioUnavailable = YES;
                [session setActive:NO error:0];
            }
        }
    }
    switch (_scene) {
    case Typing:
        _mismatches = 0;
        _firstEdit = _lastEdit = _submitMS = -1;
        _submitted = NO;
        _maxEditGap = 0;
        label(_canvas,rect(12,12,_width-24,50),15,0xffffff,@"键入 fastx，退格，再键入 qvm 并回车");
        _field = [[UITextField alloc] initWithFrame:rect(12,72,_width-24,48)];
        _field.backgroundColor = color(0xffffff);
        _field.textColor = color(0x102030);
        _field.autocapitalizationType = 0;
        _field.autocorrectionType = 1;
        _field.spellCheckingType = 1;
        [_field addTarget:self action:@selector(edited) forControlEvents:UIControlEventEditingChanged];
        [_field addTarget:self action:@selector(submitted) forControlEvents:UIControlEventEditingDidEndOnExit];
        [_canvas addSubview:_field];
        [_field becomeFirstResponder];
        break;
    case Music:
        label(_canvas,rect(12,18,_width-24,40),16,0xffffff,@"48 kHz 双声道连续性测试");
        break;
    case MusicPhotos: [self photos:NO]; break;
    case TouchList:
    case TouchPages:
        if (_scene == TouchList) [self list:0];
        else {
            [self photos:YES];
            _scroll.pagingEnabled = YES;
        }
        [_scroll.panGestureRecognizer addTarget:self action:@selector(pan:)];
        break;
    case TouchDrag: {
        _marker = panel(_canvas,rect(0,0,116,90),0x197668,18);
        label(_marker,rect(15,12,86,66),17,0xffffff,@"拖动卡片");
        double y = self.view.bounds.size.height/2 - _canvas.frame.origin.y;
        _marker.center = (CGPoint){_width/2,y};
        _travel.x = _width/2;
        _travel.y = y;
        [_canvas addGestureRecognizer:[[UIPanGestureRecognizer alloc] initWithTarget:self
                                                               action:@selector(pan:)]];
        break;
    }
    case Cards:
        [self photos:YES];
        _items = [NSMutableArray array];
        for (unsigned i=0; i<16; i++) {
            UIView *card = panel(_canvas,rect(0,0,144,98),i%2 ? 0x3e7dea : 0x178775,14);
            card.alpha = .56 + i*.027;
            label(card,rect(12,12,120,28),16,0xffffff,[NSString stringWithFormat:@"窗口 %02u",i+1]);
            panel(card,rect(12,56,116,8),0x98d6ec,4);
            panel(card,rect(12,72,74,8),0x98d6ec,4);
            [_items addObject:card];
        }
        break;
    case Reveal:
        [self photos:YES];
        _marker = panel(_canvas,_canvas.bounds,0x205064,18);
        label(_marker,rect(22,36,_width-44,92),64,0xe0eafa,@"08:30");
        for (int i=0; i<3; i++) {
            UIView *notice = panel(_marker,rect(12,_height*.37+i*56,_width-24,50),0x306074,14);
            label(notice,rect(12,4,_width-48,42),15,0xe0eafa,@"芥子    ·    设备性能测试");
        }
        panel(_marker,rect(_width/2-60,_height-18,120,6),0xffffff,3);
        break;
    case Inertia:
    case Settings: [self list:0]; break;
    case Snap:
    case Pages: [self photos:YES]; break;
    case Photos: [self photos:NO]; break;
    case Decode:
        _items = [NSMutableArray array];
        for (int i = 0; i < 6; i++) {
            NSString *name = [NSString stringWithFormat:@"tile%d",i];
            NSData *data = [NSData dataWithContentsOfFile:resource(name,@"jpg")];
            if (!data) { _error = @"缺少 JPEG"; return; }
            [_items addObject:data];
        }
        _preview = [[UIImageView alloc] initWithFrame:_canvas.bounds];
        _preview.contentMode = 2;
        [_canvas addSubview:_preview];
        break;
    case Layers:
        _items = [NSMutableArray array];
        for (int i = 0; i < 48; i++) {
            double size = 36 + (i%7)*11;
            unsigned palette[] = {0x20cbaa,0x4298ed,0x8577e6,0xffbf73};
            UIView *v = panel(_canvas,rect(0,0,size,size),palette[i%4],size/2);
            v.alpha = .42;
            [_items addObject:v];
        }
        break;
    case Rear:
    case Front:
        label(_canvas,rect(16,24,_width-32,48),15,0xc3d7e6,@"只统计送帧时间，不存储画面");
        [self openCamera];
        break;
    case Network:
    case Parallel: {
        NSURLSessionConfiguration *config = [NSURLSessionConfiguration ephemeralSessionConfiguration];
        config.timeoutIntervalForResource = 12;
        _session = [NSURLSession sessionWithConfiguration:config delegate:nil
                                          delegateQueue:[NSOperationQueue mainQueue]];
        _requests = [NSMutableArray array];
        label(_canvas,rect(16,24,_width-32,48),15,0xc3d7e6,@"4 次请求    ·    跳过本地缓存");
        _marker = panel(_canvas,rect(0,0,80,80),0x6aeace,24);
        break;
    }
    case MusicWeb:
    case Online:
    case Web: {
        _web = [[WKWebView alloc] initWithFrame:_canvas.bounds
                         configuration:[[WKWebViewConfiguration alloc] init]];
        _web.navigationDelegate = self;
        _scroll = _web.scrollView;
        [_canvas addSubview:_web];
        if (_scene == Online) {
            NSString *url = [[NSBundle mainBundle] objectForInfoDictionaryKey:@"BenchWebURL"];
            NSURLRequest *request = [NSURLRequest requestWithURL:[NSURL URLWithString:url]
                                                     cachePolicy:1 timeoutInterval:18];
            if (![_web loadRequest:request]) _error = @"无法发起网页请求";
            break;
        }
        NSString *path = resource(@"page",@"html");
        if (!path || ![_web loadFileURL:[NSURL fileURLWithPath:path]
                 allowingReadAccessToURL:[NSBundle mainBundle].resourceURL]) {
            _error = @"无法打开本地网页";
        }
        break;
    }
    case Mixed:
    case Video: {
        NSString *path = resource(@"motion",@"mp4");
        if (!path) { _error = @"缺少视频"; return; }
        _player = [AVPlayer playerWithURL:[NSURL fileURLWithPath:path]];
        if (!_player) { _error = @"无法创建视频播放器"; return; }
        _player.muted = YES;
        _screen = [AVPlayerLayer playerLayerWithPlayer:_player];
        if (!_screen) { _error = @"无法创建视频图层"; return; }
        double height = _scene == Video ? _height : _width*9/16;
        _screen.frame = rect(0,0,_width,height);
        [_canvas.layer addSublayer:_screen];
        if (_scene == Mixed) [self list:height];
        [_player play];
        break;
    }
    default:
        _marker = panel(_canvas,rect(0,0,80,80),0x6aeace,24);
        label(_canvas,rect(18,16,_width-36,32),15,0xc3d7e6,
              _scene == Compute ? @"每次 65,536 轮 xorshift" :
              _scene == Pointer ? @"4 MiB 随机链    ·    每次 16,384 次读取" :
              _scene == Copy ? @"每次复制 1 MiB" :
              _scene == Disk ? @"每次写入并校验 64 KiB" : @"60 Hz 参考动画");
        if (_scene == Pointer || _scene == Copy || _scene == Disk) {
            unsigned bytes = _scene == Pointer ? Nodes * sizeof(uint32_t) : CopyBytes;
            _nodes = malloc(bytes);
            if (!_nodes) { _error = @"无法申请工作内存"; return; }
            for (unsigned i=0; i<bytes/sizeof(uint32_t); i++) {
                _nodes[i] = (1664525u*i + 1013904223u) & (Nodes-1);
            }
            if (_scene == Copy) {
                _dst = malloc(CopyBytes);
                if (!_dst) _error = @"无法申请目标内存";
            } else if (_scene == Disk) {
                _tmp = [NSTemporaryDirectory() stringByAppendingPathComponent:@"sinapis-bench.bin"];
                _block = [NSData dataWithBytes:_nodes length:FileBytes];
            }
        }
        break;
    }
}

- (double)mediaPosition {
    CMTime t = [_player currentTime];
    return (t.flags & 1) && t.timescale > 0 ? (double)t.value / t.timescale : 0;
}

- (void)observeTouch:(UIEvent *)event {
    if (!_running || _waiting || _scene < TouchList || event.type != 0) return;
    record(&_eventLag,(CACurrentMediaTime()-event.timestamp)*1000);
}

- (void)pan:(UIPanGestureRecognizer *)pan {
    if (!_running || _waiting || _scene < TouchList) return;
    if (pan.state == 1) {
        _gestures++;
        _origin = _marker.center;
    }
    if (_scene == TouchDrag && pan.state >= 1 && pan.state <= 3) {
        CGPoint d = [pan translationInView:_canvas];
        double x = _origin.x+d.x, y = _origin.y+d.y;
        _marker.center = (CGPoint){x < 0 ? 0 : x > _width ? _width : x,
                                   y < 0 ? 0 : y > _height ? _height : y};
    }
}

// 固定序列只做内存比较。报告不包含输入文本或剪贴板内容。
- (void)edited {
    if (!_running || _waiting || _scene != Typing) return;
    static NSString *const prefix[] = {@"f",@"fa",@"fas",@"fast",@"fastx",@"fast",@"fastq",@"fastqv",@"fastqvm"};
    if (_units >= 9 || ![_field.text isEqualToString:prefix[_units]]) _mismatches++;
    double at = 1000*(CACurrentMediaTime()-_started);
    if (!_units) _firstEdit = at;
    else if (at-_lastEdit > _maxEditGap) _maxEditGap = at-_lastEdit;
    _lastEdit = at;
    _units++;
}
- (void)submitted {
    if (!_running || _waiting || _scene != Typing) return;
    _submitted = YES;
    _submitMS = 1000*(CACurrentMediaTime()-_started);
}

- (void)step:(double)t {
    if (_scene == Typing) return;
    if (_scene >= TouchList) {
        CGPoint pos = _scroll ? _scroll.contentOffset : _marker.center;
        if (_scroll.decelerating) _coasting++;
        track(&_travel,pos.x,pos.y,t);
        _units = _travel.moves;
        return;
    }
    if (_scene == Cards) {
        for (unsigned i=0; i<16; i++) {
            UIView *card = _items[i];
            double phase = 3.14159265*(t-.022*(15-i));
            card.center = (CGPoint){_width*(.5+.29*sin(phase)),
                                    _height*(.5+.34*sin(phase*2))};
        }
        _units++;
        return;
    }
    if (_scene == Reveal) {
        double p = swipe(t,1,1);
        _marker.center = (CGPoint){_width/2,_height*(.5-p)};
        _marker.alpha = 1-p*p;
        _scroll.alpha = p;
        _scroll.center = (CGPoint){_width/2,_height*(.62-.12*p)};
        _units++;
        return;
    }
    // Fixed speed in points per second keeps slower hosts on the same route.
    double progress = 0.5 - 0.5*cos(1.57079632679*t);
    if (_marker) {
        _marker.center = (CGPoint){50+(_width-100)*progress,
                                   _height*.54+(_height*.25)*sin(t*3.14159265)};
    }
    if (_scroll) {
        if (_scene == Inertia) {
            _scroll.contentOffset = (CGPoint){0,_height*5*swipe(t,1,1.5)};
        } else if (_scene == Snap) {
            _scroll.contentOffset = (CGPoint){_width*swipe(t,4,.75),0};
        } else if (_scene == Pages) {
            _scroll.contentOffset = (CGPoint){4*_width*progress,0};
        } else {
            double end = _scroll.contentSize.height - _scroll.bounds.size.height;
            if (end > 4*_height) end = 4*_height;
            if (end <= 0) { _error = @"内容不足一屏"; return; }
            _scroll.contentOffset = (CGPoint){0,end*progress};
        }
        [_scroll layoutIfNeeded];
    }
    switch (_scene) {
    case Decode: {
        UIImage *image = [[UIImage imageWithData:_items[_pass%6]] imageByPreparingForDisplay];
        if (!image) { _error = @"JPEG 解码失败"; return; }
        _preview.image = image;
        break;
    }
    case Layers:
        for (unsigned i=0; i<48; i++) {
            UIView *v = _items[i];
            double phase = t*(1.1+(i%5)*.2) + i*1.3;
            v.center = (CGPoint){_width*(.5+.42*sin(phase)),
                                 _height*(.5+.4*cos(phase*1.3))};
        }
        break;
    case Compute:
        _hash = mix(_hash,65536);
        _units += 65536;
        return;
    case Pointer:
        _cursor = chase(_nodes,_cursor,16384);
        _units += 16384;
        return;
    case Copy:
        memcpy(_dst,_nodes,CopyBytes);
        _hash += _dst[(_pass*113u)%CopyBytes];
        _units += CopyBytes;
        return;
    case Disk: {
        if (![_block writeToFile:_tmp atomically:NO]) { _error = @"文件写入失败"; return; }
        NSData *read = [NSData dataWithContentsOfFile:_tmp];
        if (read.length != FileBytes || memcmp(read.bytes,_block.bytes,FileBytes)) {
            _error = @"文件读回不一致";
            return;
        }
        _units += FileBytes*2;
        return;
    }
    case Video:
    case Network:
    case Parallel:
    case Rear:
    case Front: return;
    default: break;
    }
    _units++;
}

- (void)tick:(CADisplayLink *)sender {
    if (!_running) return;
    double now = CACurrentMediaTime();
    if (_player) {
        _videoEnd = [self mediaPosition];
        NSInteger status = _player.currentItem.status;
        if (status == 2) _error = @"视频解码或播放失败";
        if (_waiting) {
            double ms = 1000*(now-_setup);
            if (_itemMS < 0 && status == 1) _itemMS = ms;
            if (_displayMS < 0 && _screen.readyForDisplay) _displayMS = ms;
            if (_clockMS < 0 && _videoEnd > 0) _clockMS = ms;
        }
    }
    if (_audio) {
        double position = _audio.currentTime, clock = _audio.deviceCurrentTime;
        // 启动允许短暂异步准备，音频不可用时仍完整测量网页和相册。
        if (!_audio.playing && (!_waiting || now-_setup >= 2)) _audioUnavailable = YES;
        if (!_waiting) {
            // 分离主线程掉帧和音频时钟停滞，宿主另查缓冲是否重复播放。
            double lag = 1000*((clock-_deviceLast)-(position-_audioLast));
            if (lag > _worstAudioLag) _worstAudioLag = lag;
            if (lag > 40) _audioStalls++;
            _units = position > _audioStart ? (position-_audioStart)*1000 : 0;
        }
        _audioLast = position;
        _deviceLast = clock;
    }
    if (_error) { [self finish:@"failed" reason:_error]; return; }
    if (_waiting) {
        if ((_scene == Rear || _scene == Front) && _firstCameraMS < 0) {
            if (now-_setup > 30) {
                [self finish:@"failed" reason:_permission == 0 ? @"等待相机授权超时" : @"相机未送出首帧"];
            }
            return;
        }
        if (_scene == Online && now-_setup > 30) {
            [self finish:@"failed" reason:_loaded ? @"网页内容不足一屏" : @"远程网页加载超时"];
            return;
        }
        if (now-_setup > 90) {
            NSString *reason = @"场景就绪超时";
            if (_player) {
                reason = _itemMS < 0 ? @"视频资源准备超时" :
                         _displayMS < 0 ? @"视频首帧显示超时" :
                         _clockMS < 0 ? @"视频播放时钟未启动" : @"视频就绪超过 90 秒";
            }
            [self finish:@"failed" reason:reason];
            return;
        }
        if (_scene == Typing && ![_field isFirstResponder]) {
            if (now-_setup >= 5) [self finish:@"failed" reason:@"文本框没有获得焦点"];
            return;
        }
        if (_audio && now-_setup >= 2 && _audioLast <= 0) _audioUnavailable = YES;
        if (now-_setup < .4 || (_audio && !_audioUnavailable && _audioLast <= 0) ||
            (_web && (!_loaded || _scroll.contentSize.height <= _height)) ||
            (_player && (!_screen.readyForDisplay || _videoEnd <= 0))) return;
        _waiting = NO;
        // Publish readiness before taking the timed CPU and media baselines.
        [self save:NO];
        if (_player) _videoEnd = [self mediaPosition];
        _videoStart = _videoEnd;
        if (_audio) {
            _audioStart = _audioLast = _audio.currentTime;
            _deviceStart = _deviceLast = _audio.deviceCurrentTime;
        }
        now = CACurrentMediaTime();
        _started = now;
        if (_session) {
            for (int i = 0; i < (_scene == Parallel ? 4 : 1); i++) [self requestSample];
        }
        _mainCPU = clock_gettime_nsec_np(ThreadCPUClock);
        _processCPU = clock_gettime_nsec_np(ProcessCPUClock);
        _caption.text = [NSString stringWithFormat:@"第 %d / %d 项     ·     采集中",_scene-_first+1,_limit-_first];
    }
    double elapsed = now-_started;
    if (_previous > 0) {
        record(&_deltas,1000*(now-_previous));
        record(&_lag,1000*(now-sender.timestamp));
    }
    _previous = now;
    _frames++;
    double target = _scene == Typing ? 18 : _scene >= TouchList ? 12 : 6;
    if ((_scene == Typing && _submitted) || (elapsed >= target && (_scene >= TouchList || _deltas.count >= 32) &&
         (!_session || _received == 4)) || elapsed >= 18 ||
        _deltas.count == MaxSamples) {
        if (_scene == Typing && (!_submitted || _units != 9 || _mismatches || ![_field.text isEqualToString:@"fastqvm"])) {
            [self finish:@"failed" reason:@"键入次序、退格或提交不匹配"];
        } else if (_scene >= TouchList && (!_gestures || _travel.distance < 24 || _travel.moves < 3)) {
            [self finish:@"failed" reason:@"手势或有效位移不足"];
        } else if (_audioUnavailable || (_audio && [AVAudioSession sharedInstance].sampleRate <= 0)) {
            [self finish:@"failed" reason:@"音频未播放或输出不可用"];
        } else if (_audio && (_audioStalls || _units < elapsed*950 || _deviceLast <= _deviceStart)) {
            [self finish:@"failed" reason:@"音频时钟推进不足或发生停顿"];
        } else if (_session && (_received != 4 || _failed)) {
            [self finish:@"failed" reason:_received < 4 ? @"网络请求超时" : @"网络错误或响应无效"];
        } else if (_camera && (_units < 2 || now-_prevCamera > 1)) {
            [self finish:@"failed" reason:@"摄像头送帧停滞"];
        } else if (_scene == Online && !_httpCode) {
            [self finish:@"failed" reason:@"未确认网页 HTTP 响应"];
        } else if (_player && (_videoEnd-_videoStart < elapsed*.75 || !_screen.readyForDisplay)) {
            [self finish:@"failed" reason:@"视频时钟停滞或画面未就绪"];
        } else if (_deltas.count < 20) {
            [self finish:@"insufficient" reason:@"有效间隔不足 20 个"];
        } else {
            [self finish:@"ok" reason:@""];
        }
        return;
    }
    double before = CACurrentMediaTime();
    [self step:elapsed];
    record(&_work,1000*(CACurrentMediaTime()-before));
    _pass++;
    if (now-_lastUI >= .5) {
        _lastUI = now;
        double mb = memoryMiB();
        if (mb > _peak) _peak = mb;
        double hz = elapsed > 0 ? _deltas.count / elapsed : 0;
        _live.text = [NSString stringWithFormat:@"%.1f Hz    ·    >33 ms   %u    ·    %.0f MiB",hz,_deltas.over33,mb];
        [self setProgress:(_scene-_first+(elapsed<target ? elapsed/target : 1))/(_limit-_first)];
    }
}

- (void)finish:(NSString *)status reason:(NSString *)reason {
    double end = CACurrentMediaTime();
    uint64_t mainEnd = clock_gettime_nsec_np(ThreadCPUClock);
    uint64_t processEnd = clock_gettime_nsec_np(ProcessCPUClock);
    double setupMS = 1000*((_started ?: end)-_setup);
    double duration = _started ? 1000*(end-_started) : 0;
    double mb = memoryMiB();
    if (mb > _peak) _peak = mb;
    summarize(&_deltas);
    summarize(&_work);
    summarize(&_lag);
    summarize(&_cameraDeltas);
    summarize(&_eventLag);
    double p95 = rankMS(&_deltas,95);
    double work95 = rankMS(&_work,95);
    BOOL ok = [status isEqualToString:@"ok"];
    if (_scene == Baseline && ok) _baseline = p95;
    if (ok) {
        if (_warnings) reason = @"系统内存警告";
        else if (work95 > 16.667) reason = @"主线程任务超帧预算";
        else if (p95 > 33 && _baseline > 33 && p95 <= _baseline*1.2) reason = @"参考动画也较慢";
        else if (p95 > 33) reason = @"检查合成与调度";
        else if (_deltas.over100) reason = @"出现长停顿";
        else if (p95 > 17) reason = @"未稳定达到 60 Hz";
        else reason = @"回调平稳";
    }
    if (_scene == Video && _videoEnd > _videoStart) _units = (_videoEnd-_videoStart)*1000;
    NSArray *outputs = (_audio || _audioUnavailable) ? [AVAudioSession sharedInstance].currentRoute.outputs : nil;
    AVAudioSessionPortDescription *port = outputs.count ? outputs[0] : nil;
    [_results addObject:@{
        @"id":tests[_scene].key, @"name":tests[_scene].title, @"status":status, @"detail":reason,
        @"started_unix_ms":@(_sceneWall), @"setup_ms":@(setupMS), @"duration_ms":@(duration),
        @"frames":@(_frames), @"intervals":@(_deltas.count), @"p50_ms":@(rankMS(&_deltas,50)),
        @"p95_ms":@(p95), @"max_ms":@(_deltas.maximum), @"over_33ms":@(_deltas.over33),
        @"over_100ms":@(_deltas.over100), @"work_ms":@(_work.total), @"work_p95_ms":@(work95),
        @"unit":tests[_scene].unit, @"units":@(_units),
        @"extra":@{@"rss_before_mib":@(_rss), @"rss_peak_mib":@(_peak),
                   @"memory_warnings":@(_warnings), @"checksum":@(_hash ^ _cursor),
                   @"callback_lag_p95_ms":@(rankMS(&_lag,95)),
                   @"main_cpu_ms":@(cpuMS(_mainCPU,mainEnd)),
                   @"process_cpu_ms":@(cpuMS(_processCPU,processEnd)),
                   @"media_ms":@((_videoEnd-_videoStart)*1000),
                   @"network":@{@"sent":@(_sent), @"received":@(_received), @"failed":@(_failed),
                      @"elapsed_ms":@(_transferMS), @"requests":_requests ?: [[NSArray alloc] init],
                      @"web_http":@(_httpCode), @"web_load_ms":@(_loadMS)},
                   @"touch":_scene >= TouchList ? @{
                       @"gestures":@(_gestures), @"distance_pt":@(_travel.distance),
                       @"moving_frames":@(_travel.moves), @"decelerating_frames":@(_coasting),
                       @"reversals":@(_travel.reversals), @"first_move_ms":@(_travel.first),
                       @"events":@(_eventLag.count), @"event_lag_p95_ms":@(rankMS(&_eventLag,95)),
                       @"event_lag_max_ms":@(_eventLag.maximum)
                   } : [[NSDictionary alloc] init],
                   @"typing":_scene == Typing ? @{
                       @"edits":@(_units), @"mismatches":@(_mismatches), @"submitted":@(_submitted),
                       @"first_edit_ms":@(_firstEdit), @"submit_ms":@(_submitMS), @"max_gap_ms":@(_maxEditGap)
                   } : [[NSDictionary alloc] init],
                   @"audio":(_audio || _audioUnavailable) ? @{
                       @"port_type":port.portType ?: @"", @"outputs":@(outputs.count),
                       @"playing":@(_audio.playing), @"unavailable":@(_audioUnavailable),
                       @"media_ms":@(_units), @"device_ms":@(_started ? (_deviceLast-_deviceStart)*1000 : 0),
                       @"max_lag_ms":@(_worstAudioLag), @"stalls_over_40ms":@(_audioStalls),
                       @"sample_rate":@([AVAudioSession sharedInstance].sampleRate),
                       @"buffer_ms":@([AVAudioSession sharedInstance].IOBufferDuration*1000)
                   } : [[NSDictionary alloc] init],
                   @"camera":@{@"device_found":@(_cameraFound), @"authorization":@(_permission),
                      @"first_sample_ms":@(_firstCameraMS), @"dropped":@(_dropped),
                      @"interval_p95_ms":@(rankMS(&_cameraDeltas,95))},
                   @"player":_player ? @{
                       @"item_ready_ms":@(_itemMS), @"display_ready_ms":@(_displayMS),
                       @"clock_start_ms":@(_clockMS), @"item_status":@(_player.currentItem.status),
                       @"time_control_status":@(_player.timeControlStatus),
                       @"wait_reason":_player.reasonForWaitingToPlay ?: @""
                   } : [[NSDictionary alloc] init]}
    }];
    NSLog(@"[SinapisBench] %@ %@ p95=%.2f count=%u",tests[_scene].key,status,p95,_deltas.count);
    BOOL interrupted = [status isEqualToString:@"interrupted"];
    if (!interrupted && ++_scene < _limit) {
        [self prepare];
        return;
    }
    _running = NO;
    [_link invalidate];
    _link = nil;
    [UIApplication sharedApplication].idleTimerDisabled = NO;
    [self save:!interrupted];
    [self clear];
    [self summary:interrupted];
}

- (void)summary:(BOOL)interrupted {
    _title.text = interrupted ? @"测试已中断" : @"性能报告";
    if (!interrupted) [self setProgress:1];
    unsigned count = (unsigned)_results.count;
    unsigned order[SceneCount];
    unsigned good = 0;
    for (unsigned i=0; i<count; i++) {
        NSDictionary *row = _results[i];
        good += [row[@"status"] isEqualToString:@"ok"];
        unsigned j = i;
        while (j && [_results[order[j-1]][@"p95_ms"] doubleValue] < [row[@"p95_ms"] doubleValue]) {
            order[j] = order[j-1];
            j--;
        }
        order[j] = i;
    }
    _caption.text = [NSString stringWithFormat:@"%u / %d 项有效     ·     按回调间隔 p95 排序",good,_limit-_first];
    UIScrollView *list = [[UIScrollView alloc] initWithFrame:_canvas.bounds];
    list.contentSize = (CGSize){_width,68*count+12};
    [_canvas addSubview:list];
    for (unsigned i=0; i<count; i++) {
        NSDictionary *r = _results[order[i]];
        BOOL ok = [r[@"status"] isEqualToString:@"ok"];
        double y = 14+i*68;
        double p = [r[@"p95_ms"] doubleValue];
        label(list,rect(14,y,_width-130,24),16,0xf3f7fc,r[@"name"]);
        UILabel *value = label(list,rect(_width-112,y,98,24),16,
                               ok && p <= 33 ? 0x85f5cd : 0xffbe77,
                               ok ? [NSString stringWithFormat:@"%.1f ms",p] : @"未完成");
        value.textAlignment = 2;
        label(list,rect(14,y+25,_width-28,21),13,0xa8bfcf,r[@"detail"]);
    }
    _live.text = @"上下滚动查看各场景    ·    报告包含内存与工作耗时";
    [_toggle setTitle:@"重新测试" forState:0];
    [_copy setTitle:@"复制报告" forState:0];
    _copy.hidden = NO;
}
@end

@interface BenchWindow : UIWindow
@end

@implementation BenchWindow
- (void)sendEvent:(UIEvent *)event {
    [(BenchController *)self.rootViewController observeTouch:event];
    [super sendEvent:event];
}
@end

@interface BenchApp : UIResponder <UIApplicationDelegate>
@property(strong) UIWindow *window;
@end

@implementation BenchApp
- (BOOL)application:(UIApplication *)app didFinishLaunchingWithOptions:(NSDictionary *)options {
    (void)app;
    (void)options;
    self.window = [[BenchWindow alloc] initWithFrame:[UIScreen mainScreen].bounds];
    self.window.rootViewController = [[BenchController alloc] init];
    [self.window makeKeyAndVisible];
    return YES;
}
- (void)applicationDidEnterBackground:(UIApplication *)app {
    (void)app;
    [(BenchController *)self.window.rootViewController suspend];
}
@end

int main(int argc, char **argv) {
    @autoreleasepool {
        return UIApplicationMain(argc,argv,nil,NSStringFromClass([BenchApp class]));
    }
}
