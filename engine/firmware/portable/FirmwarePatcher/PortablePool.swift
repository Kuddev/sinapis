// Windows/Linux Foundation has no Objective-C autorelease runtime. The upstream
// scopes still execute once and propagate their errors, while ARC owns objects.
#if !canImport(ObjectiveC)
func autoreleasepool<T>(invoking body: () throws -> T) rethrows -> T { try body() }
#endif
