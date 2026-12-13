// Keep the fixture independent of private framework classes already loaded by Foundation.
#import "IcliSystemPrivate.h"
#import <Foundation/Foundation.h>
#include <assert.h>
#include <dlfcn.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

static id registration, reply;
static int queries, names;
static NSString *const target = @"dev.example";

id icli_ls_workspace(void) { return nil; }
id icli_ls_value(id proxy, NSString *key) {
    if ([key isEqualToString:@"localizedName"]) names++;
    return [proxy objectForKey:key];
}
NSString *icli_ls_string(id value) { return value; }

@interface FixtureLSApplicationProxy : NSObject
@end
@implementation FixtureLSApplicationProxy
+ (id)applicationProxyForIdentifier:(NSString *)identifier {
    assert([identifier isEqualToString:target]);
    queries++;
    return registration;
}
@end

@interface FixtureRBSProcessPredicate : NSObject
@end
@implementation FixtureRBSProcessPredicate
+ (id)predicateMatchingBundleIdentifier:(NSString *)identifier { return identifier; }
@end

@interface FixtureRBSProcessStateDescriptor : NSObject
@end
@implementation FixtureRBSProcessStateDescriptor
+ (id)descriptor { return @"descriptor"; }
@end

@interface FixtureRBSProcessState : NSObject
@end
@implementation FixtureRBSProcessState
+ (id)statesForPredicate:(id)predicate withDescriptor:(id)descriptor error:(NSError **)error {
    assert([predicate isEqual:target] && descriptor);
    queries++;
    if (!reply) *error = [NSError errorWithDomain:@"fixture" code:1 userInfo:nil];
    return reply ?: @[];
}
@end

// Compile the bridge with only service discovery redirected to the mocks.
static Class fixtureClass(NSString *name) {
    return NSClassFromString([@"Fixture" stringByAppendingString:name]);
}
#define NSClassFromString fixtureClass
#define dlopen(path, mode) ((void)0)
#import "TargetApplication.m"
#undef dlopen
#undef NSClassFromString

static id row(int pid, BOOL app, NSString *bundle) {
    return @{@"isRunning": @1, @"process": @{@"pid": @(pid), @"identity": @{
        @"isApplication": @(app), @"embeddedApplicationIdentifier": bundle}}};
}

static id decode(char *data, NSString *key) {
    assert(data);
    NSData *encoded = [NSData dataWithBytes:data length:strlen(data)];
    free(data);
    id obj = [NSJSONSerialization JSONObjectWithData:encoded options:0 error:NULL];
    return [obj objectForKey:key];
}

int main(void) {
    @autoreleasepool {
        NSURL *url = [NSURL fileURLWithPath:@"/Applications/Test.app"];
        registration = @{@"applicationIdentifier":target, @"localizedName":@"Test", @"bundleURL":url};
        assert([decode(icli_application_json("dev.example", false), @"name") isEqual:@""]);
        assert(names == 0 && queries == 1);
        assert([decode(icli_application_json("dev.example", true), @"name") isEqual:@"Test"]);
        assert(names == 1);
        registration = @{@"bundleIdentifier":@"other", @"bundleURL":url};
        assert(!icli_application_json("dev.example", false));
        registration = @{@"bundleIdentifier":target, @"bundleURL":url, @"isPlaceholder":@1};
        assert(!icli_application_json("dev.example", false));
        registration = @{@"bundleIdentifier":target, @"bundleURL":url, @"isInstalled":@0};
        assert(!icli_application_json("dev.example", false));
        registration = nil;
        assert(!icli_application_json("dev.example", false));

        reply = @[];
        assert([decode(icli_application_pids_json("dev.example"), @"pids") isEqual:@[]]);
        int first = getpid() + 1, second = first + 1;
        id a = row(first, YES, target), b = row(second, YES, target);
        reply = @[a, a, b, row(first + 2, NO, target),
                  @{@"isRunning":@0, @"process":@{@"currentState":@{@"isRunning":@0}}}];
        NSArray *expected = @[@(first), @(second)];
        assert([decode(icli_application_pids_json("dev.example"), @"pids") isEqual:expected]);
        reply = @{@"one":a};
        assert([decode(icli_application_pids_json("dev.example"), @"pids") isEqual:@[@(first)]]);
        reply = [NSSet setWithObject:b];
        assert([decode(icli_application_pids_json("dev.example"), @"pids") isEqual:@[@(second)]]);
        NSMutableDictionary *handle = [[a objectForKey:@"process"] mutableCopy];
        [handle setObject:@{@"isRunning":@1} forKey:@"currentState"];
        reply = @[@{@"isRunning":@0, @"process":handle}];
        assert([decode(icli_application_pids_json("dev.example"), @"pids") isEqual:@[@(first)]]);
        for (id invalid in @[@[row(1, YES, target)], @[row(-1, YES, target)], @[row(getpid(), YES, target)],
                             @[row(first, YES, @"other")], @[@{@"isRunning":@0}], @[@{}], @"unexpected"]) {
            reply = invalid;
            assert(!icli_application_pids_json("dev.example"));
        }
        reply = nil;
        assert(!icli_application_pids_json("dev.example"));
        printf("single-application bridge passed, %d fixture queries\n", queries);
    }
}
