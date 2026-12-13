// check.py inserts the production functions with mock OS services and signals.
import Foundation
#if os(Linux)
import Glibc
#else
import Darwin
#endif

typealias Object = [String: Any]
enum IcliError: Error { case failed(String), locked, forceRequired(String) }
enum SystemShell { static let bundleID = "com.apple.springboard" }
enum CoreMethod { case appsLaunch, appsTerminate, appsForeground }
let target = "dev.test"
let pid1 = Int(getpid()) + 1, pid2 = pid1 + 1
let params = ["bundle_id":target]
var queries = 0, focusReads = 0, lookups = 0, requests = 0
var pids: [[Int]] = []
var sent: [Int32] = []
var focus = target
var verified = true
var registered = true
var predicates = true
var fakeClock = 0.0
struct ProcessInfo {
    static let processInfo = ProcessInfo()
    var systemUptime: Double { fakeClock }
}
enum Thread { static func sleep(forTimeInterval s: Double) { fakeClock += s } }
func fixtureSignal(_ pid: Int32, _ signal: Int32) -> Int32 {
    precondition(signal == SIGTERM)
    sent.append(pid)
    return 0
}
func takeCString(_ obj: Object?) -> Object? { obj }
func decodeBridgeJSON(_ obj: Object?, _ context: String) throws -> Object {
    guard let obj else { throw IcliError.failed(context) }
    let data = try JSONSerialization.data(withJSONObject: obj)
    return try JSONSerialization.jsonObject(with: data) as! Object
}
func icli_application_json(_ id: String, _ name: Bool) -> Object? {
    precondition(id == target)
    lookups += 1
    return registered ? ["bundle_id":target, "bundle_path":"/Test.app", "name":name ? "Test" : ""] : nil
}
func icli_application_pids_json(_ id: String) -> Object? {
    precondition(id == target)
    queries += 1
    if !predicates { return nil }
    return ["pids":pids.removeFirst()]
}
func icli_runningboard_apps_json() -> Object {
    precondition(!predicates)
    return ["apps":[["bundle_id":"other","pid":444],["bundle_id":target,"pid":pid1]]]
}
func listProcesses(filter: String?) throws -> Object { fatalError("unexpected process list") }
func frontmostApp() -> Object {
    focusReads += 1
    return ["bundle_id":focus, "source":"runningboard", "verified":verified]
}
let IcliLaunchAccepted = 1, IcliLaunchLocked = 2
var status = IcliLaunchAccepted
func icli_launch_app(_ id: String, _ refusal: inout UnsafeMutablePointer<CChar>?) -> Int {
    requests += 1
    return status
}
func string(_ args: Object, _ key: String) throws -> String { args[key] as! String }
func openAppURL(_ url: String, bundleID: String) throws -> Object { [:] }

// INSERT_GUEST_CODE

func expectFailure<T>(_ work: () throws -> T) {
    do { _ = try work(); fatalError("expected rejection") } catch {}
}
pids = [[]]
let stopped = try Guest.executeCore(.appsTerminate, params)
precondition(stopped["already_stopped"] as? Bool == true && queries == 1 && lookups == 1 && sent.isEmpty)
pids = [[pid2,pid1,pid1],[pid1],[]]
let terminated = try Guest.executeCore(.appsTerminate, params)
precondition(terminated["already_stopped"] as? Bool == false && sent == [Int32(pid1),Int32(pid2)] && fakeClock == 0.1)
sent = []
let beforeTimeout = fakeClock
pids = Array(repeating: [pid1], count: 60)
expectFailure { try Guest.executeCore(.appsTerminate, params) }
precondition(sent == [Int32(pid1)] && fakeClock == beforeTimeout + 5)
sent = []
expectFailure { try killApp(target, force: false) }
for invalid in [0, 1, -1, Int(Int32.max) + 1, Int(getpid())] {
    pids = [[invalid]]
    expectFailure { try Guest.executeCore(.appsTerminate, params) }
}
precondition(sent.isEmpty)
registered = false
expectFailure { try Guest.executeCore(.appsTerminate, params) }
expectFailure { try Guest.executeCore(.appsLaunch, params) }
precondition(requests == 0)
registered = true
expectFailure { try killApp(target+"\0other", force: true) }
pids = [[],[pid1],[pid1]]
let priorQueries = queries, priorLookups = lookups
let launched = try Guest.executeCore(.appsLaunch, params)
precondition(launched["frontmost_verified"] as? Bool == true && launched["pid"] as? Int == pid1)
precondition(queries == priorQueries + 3 && lookups == priorLookups + 1)
precondition(requests == 1 && focusReads == 1)
let durations = launched["sinapis_timing"] as! Object
let ms = durations["stages_ms"] as! [String: Double]
precondition(ms.count == 7 && ms["pid_ready"]! <= ms["foreground_confirm"]!)
precondition(ms["ls_query"]! + ms["rbs_before"]! + ms["spawn"]! <= ms["total"]!)
precondition(JSONSerialization.isValidJSONObject(launched))
pids = [[pid1]]
let front = try Guest.executeCore(.appsForeground, [:])
precondition(front["pid"] as? Int == pid1 && front["name"] as? String == "Test" && focusReads == 2)
verified = false
pids = [[], [pid1], [pid1]]
let weak = try Guest.executeCore(.appsLaunch, params)
precondition(weak["frontmost_verified"] as? Bool == false && focusReads == 4)
verified = true
pids = [[pid1]]
let url = try Guest.executeCore(.appsLaunch, ["url":"test://", "bundle_id":target])
precondition(url["frontmost_verified"] as? Bool == false && focusReads == 4)
pids = [[]]
status = IcliLaunchLocked
expectFailure { try Guest.executeCore(.appsLaunch, params) }
status = IcliLaunchAccepted
focus = "other"
pids = [[pid1],[pid1],[pid1]]
expectFailure { try Guest.executeCore(.appsLaunch, params) }
pids = [[],[pid1],[pid1]]
let processOnly = try Guest.executeCore(.appsLaunch, params)
precondition(processOnly["frontmost_verified"] as? Bool == false && processOnly["warning"] != nil)
let partial = processOnly["sinapis_timing"] as! Object
precondition((partial["stages_ms"] as! Object)["foreground_confirm"] == nil)
predicates = false
focus = target
let fallback = try Guest.executeCore(.appsForeground, [:])
precondition(fallback["pid"] as? Int == pid1)
print("launch, termination and foreground fixtures passed")

let stalled = DispatchSemaphore(value: 0)
private let first = FocusRead().read(.milliseconds(20)) {
    stalled.wait()
    return ["bundle_id": "late"]
}
precondition(first["source"] as? String == "focus_timeout")
let busy = FocusRead().read(.seconds(1)) { fatalError("second blocked scan") }
precondition(busy["source"] as? String == "focus_busy")
stalled.signal()
precondition(FocusRead.available.wait(timeout: .now() + .seconds(2)) == .success)
FocusRead.available.signal()
let fresh = FocusRead().read(.seconds(1)) { ["bundle_id": "fresh"] }
precondition(fresh["bundle_id"] as? String == "fresh")
