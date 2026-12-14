// SPDX-License-Identifier: MIT
// Additional public iOS interfaces for the network and camera workloads.
#pragma once
#import "BenchABI.h"

@interface NSBundle (Settings)
- (id)objectForInfoDictionaryKey:(NSString *)key;
@end
@interface NSURL (Remote)
+ (instancetype)URLWithString:(NSString *)text;
@end
@interface NSOperationQueue : NSObject
+ (instancetype)mainQueue;
@property NSInteger maxConcurrentOperationCount;
- (void)addOperationWithBlock:(void (^)(void))block;
@end
@interface NSError : NSObject
@property(readonly) NSInteger code;
@end
@interface UIResponder (Keyboard)
- (BOOL)becomeFirstResponder;
- (BOOL)isFirstResponder;
@end
@interface NSTimeZone : NSObject
+ (instancetype)localTimeZone;
@property(readonly) NSInteger secondsFromGMT;
@end
extern NSString *const AVAudioSessionCategoryPlayback;
@interface AVAudioSessionPortDescription : NSObject
@property(readonly) NSString *portType;
@end
@interface AVAudioSessionRouteDescription : NSObject
@property(readonly) NSArray *outputs;
@end
@interface AVAudioSession : NSObject
@property(readonly) AVAudioSessionRouteDescription *currentRoute;
+ (instancetype)sharedInstance;
- (BOOL)setCategory:(NSString *)category error:(NSError *__autoreleasing *)error;
- (BOOL)setActive:(BOOL)active error:(NSError *__autoreleasing *)error;
@property(readonly) double sampleRate;
@property(readonly) double IOBufferDuration;
@end
@interface AVAudioPlayer : NSObject
- (instancetype)initWithContentsOfURL:(NSURL *)url error:(NSError *__autoreleasing *)error;
- (BOOL)play;
- (void)stop;
@property(readonly) double currentTime;
@property(readonly) double deviceCurrentTime;
@property(readonly,getter=isPlaying) BOOL playing;
@end
@interface NSURLRequest : NSObject
+ (instancetype)requestWithURL:(NSURL *)url cachePolicy:(NSUInteger)policy timeoutInterval:(double)timeout;
@end
@interface NSHTTPURLResponse : NSObject
@property(readonly) NSInteger statusCode;
@end
@interface NSURLSessionConfiguration : NSObject
+ (instancetype)ephemeralSessionConfiguration;
@property double timeoutIntervalForResource;
@end
@interface NSURLSessionDataTask : NSObject
- (void)resume;
@end
@interface NSURLSession : NSObject
+ (instancetype)sessionWithConfiguration:(NSURLSessionConfiguration *)config
                                delegate:(id)delegate delegateQueue:(NSOperationQueue *)queue;
- (NSURLSessionDataTask *)dataTaskWithRequest:(NSURLRequest *)request
                           completionHandler:(void (^)(NSData *, NSHTTPURLResponse *, NSError *))handler;
- (void)invalidateAndCancel;
@end
@interface WKWebView (Remote)
- (id)loadRequest:(NSURLRequest *)request;
@end
@interface WKNavigationResponse : NSObject
@property(readonly,getter=isForMainFrame) BOOL forMainFrame;
@property(readonly) NSHTTPURLResponse *response;
@end

extern NSString *const AVMediaTypeVideo;
extern NSString *const AVCaptureDeviceTypeBuiltInWideAngleCamera;
extern struct dispatch_queue_s _dispatch_main_q;
@interface AVCaptureDevice : NSObject
+ (instancetype)defaultDeviceWithDeviceType:(NSString *)kind mediaType:(NSString *)media position:(NSInteger)position;
+ (NSInteger)authorizationStatusForMediaType:(NSString *)media;
+ (void)requestAccessForMediaType:(NSString *)media completionHandler:(void (^)(BOOL granted))handler;
@end
@interface AVCaptureDeviceInput : NSObject
+ (instancetype)deviceInputWithDevice:(AVCaptureDevice *)device error:(NSError * __autoreleasing *)error;
@end
@interface AVCaptureVideoDataOutput : NSObject
@property BOOL alwaysDiscardsLateVideoFrames;
- (void)setSampleBufferDelegate:(id)delegate queue:(struct dispatch_queue_s *)queue;
@end
@interface AVCaptureSession : NSObject
- (BOOL)canAddInput:(AVCaptureDeviceInput *)input;
- (void)addInput:(AVCaptureDeviceInput *)input;
- (BOOL)canAddOutput:(AVCaptureVideoDataOutput *)output;
- (void)addOutput:(AVCaptureVideoDataOutput *)output;
- (void)startRunning;
- (void)stopRunning;
@property(readonly,getter=isRunning) BOOL running;
@end
