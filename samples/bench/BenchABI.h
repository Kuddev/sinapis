// SPDX-License-Identifier: MIT
// Public iOS 15 arm64 interfaces used by the standalone benchmark.
#pragma once
#include "../hello/PublicABI.h"
#include <stdint.h>

typedef struct { CGFloat top, left, bottom, right; } UIEdgeInsets;
typedef struct { int64_t value; int32_t timescale; uint32_t flags; int64_t epoch; } CMTime;
@class NSURL, NSData, CALayer, UIImage, UIImageView, NSRunLoop;
extern NSString *NSHomeDirectory(void);
extern NSString *NSTemporaryDirectory(void);
extern double CACurrentMediaTime(void);
extern uint64_t clock_gettime_nsec_np(int clock_id);
enum { ProcessCPUClock = 12, ThreadCPUClock = 16 };
extern void *malloc(unsigned long);
extern void free(void *);
extern void *memcpy(void *, const void *, unsigned long);
extern int memcmp(const void *, const void *, unsigned long);
extern void qsort(void *, unsigned long, unsigned long, int (*)(const void *, const void *));
extern double sin(double), cos(double);

@interface NSString (Bench)
- (NSString *)stringByAppendingPathComponent:(NSString *)component;
- (instancetype)initWithData:(NSData *)data encoding:(NSUInteger)encoding;
- (BOOL)isEqualToString:(NSString *)text;
@end
@interface NSArray (Bench)
- (id)objectAtIndexedSubscript:(NSUInteger)index;
@property(readonly) NSUInteger count;
@end
@interface NSMutableArray : NSArray
+ (instancetype)array;
- (void)addObject:(id)object;
@end
@interface NSDictionary (Bench)
+ (instancetype)dictionaryWithObjects:(const id [])objects forKeys:(const id [])keys count:(NSUInteger)count;
- (id)objectForKeyedSubscript:(id)key;
@end
@interface NSNumber : NSObject
+ (instancetype)numberWithUnsignedInteger:(NSUInteger)n;
+ (instancetype)numberWithInt:(int)n;
+ (instancetype)numberWithUnsignedInt:(unsigned)n;
+ (instancetype)numberWithLong:(long)n;
+ (instancetype)numberWithInteger:(NSInteger)n;
+ (instancetype)numberWithUnsignedLong:(unsigned long)n;
+ (instancetype)numberWithLongLong:(long long)n;
+ (instancetype)numberWithBool:(BOOL)b;
+ (instancetype)numberWithDouble:(double)d;
@property(readonly) double doubleValue;
@end
@interface NSUUID : NSObject
+ (instancetype)UUID;
@property(readonly) NSString *UUIDString;
@end
@interface NSDate : NSObject
+ (instancetype)date;
@property(readonly) double timeIntervalSince1970;
@end
@interface NSRunLoop : NSObject
+ (instancetype)mainRunLoop;
@end
extern NSString *const NSRunLoopCommonModes;
@interface NSURL : NSObject
+ (instancetype)fileURLWithPath:(NSString *)path;
@end
@interface NSBundle : NSObject
+ (instancetype)mainBundle;
- (NSString *)pathForResource:(NSString *)resource ofType:(NSString *)type;
@property(readonly) NSURL *resourceURL;
@end
@interface NSData : NSObject
+ (instancetype)dataWithContentsOfFile:(NSString *)path;
+ (instancetype)dataWithBytes:(const void *)bytes length:(NSUInteger)length;
- (BOOL)writeToFile:(NSString *)path atomically:(BOOL)atomic;
@property(readonly) const void *bytes;
@property(readonly) NSUInteger length;
@end
@interface NSFileManager : NSObject
+ (instancetype)defaultManager;
- (BOOL)removeItemAtPath:(NSString *)path error:(id __autoreleasing *)error;
@end
@interface NSJSONSerialization : NSObject
+ (NSData *)dataWithJSONObject:(id)object options:(NSUInteger)options error:(id __autoreleasing *)error;
@end

@interface UIColor (Bench)
+ (instancetype)colorWithRed:(CGFloat)r green:(CGFloat)g blue:(CGFloat)b alpha:(CGFloat)alpha;
@end
@interface UIFont (Bench)
+ (instancetype)systemFontOfSize:(CGFloat)size weight:(CGFloat)weight;
+ (instancetype)monospacedDigitSystemFontOfSize:(CGFloat)size weight:(CGFloat)weight;
@end
@interface CALayer : NSObject
@property CGFloat cornerRadius;
@property CGRect frame;
- (void)addSublayer:(CALayer *)layer;
- (void)removeFromSuperlayer;
@end
@interface UIView (Bench)
@property CGRect frame;
@property CGRect bounds;
@property CGPoint center;
@property BOOL clipsToBounds;
@property BOOL hidden;
@property NSInteger contentMode;
@property CGFloat alpha;
@property(readonly) UIEdgeInsets safeAreaInsets;
@property(readonly) CALayer *layer;
- (void)removeFromSuperview;
- (void)layoutIfNeeded;
@end
@interface UILabel (Bench)
@property NSInteger textAlignment;
@property BOOL adjustsFontSizeToFitWidth;
@end
@interface UIButton (Bench)
- (void)setTitleColor:(UIColor *)color forState:(NSUInteger)state;
@end
@interface UIEvent : NSObject
@property(readonly) NSInteger type;
@property(readonly) double timestamp;
@end
@interface UIWindow (Events)
- (void)sendEvent:(UIEvent *)event;
@end
@interface UIPanGestureRecognizer : NSObject
- (instancetype)initWithTarget:(id)target action:(SEL)action;
- (void)addTarget:(id)target action:(SEL)action;
- (CGPoint)translationInView:(UIView *)view;
@property(readonly) NSInteger state;
@end
@interface UIView (Touch)
- (void)addGestureRecognizer:(UIPanGestureRecognizer *)recognizer;
@end
@interface UIScrollView (Bench)
@property(getter=isPagingEnabled) BOOL pagingEnabled;
@property(readonly,getter=isDecelerating) BOOL decelerating;
@property(readonly) UIPanGestureRecognizer *panGestureRecognizer;
@property CGPoint contentOffset;
@property CGSize contentSize;
@property NSInteger contentInsetAdjustmentBehavior;
@end
@interface NSIndexPath : NSObject
@property(readonly) NSInteger row;
@end
@interface UIImage : NSObject
+ (instancetype)imageWithData:(NSData *)data;
- (UIImage *)imageByPreparingForDisplay;
@end
@interface UIImageView : UIView
@property(strong) UIImage *image;
@end
@interface UITableViewCell : UIView
- (instancetype)initWithStyle:(NSInteger)style reuseIdentifier:(NSString *)identifier;
@property(readonly) UILabel *textLabel;
@property(readonly) UILabel *detailTextLabel;
@property NSInteger accessoryType;
@end
@interface UITableView : UIScrollView
- (instancetype)initWithFrame:(CGRect)frame style:(NSInteger)style;
- (UITableViewCell *)dequeueReusableCellWithIdentifier:(NSString *)identifier;
@property(weak) id dataSource;
@property CGFloat rowHeight;
@property CGFloat estimatedRowHeight;
@property BOOL allowsSelection;
- (void)reloadData;
@end
@interface UIViewController (Bench)
- (void)didReceiveMemoryWarning;
@end
@interface UIApplication (Bench)
+ (instancetype)sharedApplication;
@property(getter=isIdleTimerDisabled) BOOL idleTimerDisabled;
@end
@interface UIPasteboard : NSObject
+ (instancetype)generalPasteboard;
@property(copy) NSString *string;
@end
@interface CADisplayLink : NSObject
+ (instancetype)displayLinkWithTarget:(id)target selector:(SEL)selector;
@property NSInteger preferredFramesPerSecond;
@property(readonly) double timestamp;
- (void)addToRunLoop:(NSRunLoop *)loop forMode:(NSString *)mode;
- (void)invalidate;
@end

@interface WKWebViewConfiguration : NSObject
@end
@interface WKWebView : UIView
- (instancetype)initWithFrame:(CGRect)frame configuration:(WKWebViewConfiguration *)config;
@property(weak) id navigationDelegate;
@property(readonly) UIScrollView *scrollView;
- (id)loadFileURL:(NSURL *)url allowingReadAccessToURL:(NSURL *)base;
- (void)stopLoading;
@end
@interface AVPlayerItem : NSObject
@property(readonly) NSInteger status;
@end
@interface AVPlayer : NSObject
+ (instancetype)playerWithURL:(NSURL *)url;
@property(getter=isMuted) BOOL muted;
@property(readonly) AVPlayerItem *currentItem;
@property(readonly) NSInteger timeControlStatus;
@property(readonly) NSString *reasonForWaitingToPlay;
- (CMTime)currentTime;
- (void)play;
- (void)pause;
@end
@interface AVPlayerLayer : CALayer
+ (instancetype)playerLayerWithPlayer:(AVPlayer *)player;
@property(readonly,getter=isReadyForDisplay) BOOL readyForDisplay;
@end

// mach_task_basic_info on Darwin arm64. mach_msg_type_number_t counts 32-bit words.
typedef struct {
    uint64_t virtualBytes, residentBytes, peakBytes;
    int32_t userSeconds, userMicros, systemSeconds, systemMicros, policy, suspendCount;
} TaskMemory;
extern const unsigned mach_task_self_;
extern int task_info(unsigned task, int flavor, int *info, unsigned *length);
