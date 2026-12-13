// Exercise the actual job, envelope and timeout code with no Apple or NIO services.
import Foundation
import Dispatch

typealias Object = [String: Any]
enum IcliError: Error {
    case commandFailed(Object)
    var code: String { "rejected" }
    var message: String { "test error" }
}
enum GuestAPIError: Error {
    case invalidRequest(String)
    var wireBody: Object { ["code": "invalid_param"] }
}

final class Channel {
    let ready = DispatchSemaphore(value: 0)
    var response: APIReply?
    func receive(_ id: Int, error: String? = nil) {
        precondition(ready.wait(timeout: .now() + .seconds(3)) == .success)
        let reply = response!
        let result = try! JSONSerialization.jsonObject(with: reply.data) as! Object
        precondition(result["id"] as? Int == id)
        if let error {
            precondition(reply.status == 400 && (result["error"] as? Object)?["code"] as? String == error)
        } else {
            precondition(reply.status == 200 && result["result"] != nil && result["error"] == nil)
        }
    }
}
struct APIEventHub { func broadcast(name: String, data: Object) {} }
enum GuestHyperTextHandler {
    static func send(_ reply: APIReply, on channel: Channel) {
        channel.response = reply
        channel.ready.signal()
    }
}

enum GuestAPI {
    static let entered = DispatchSemaphore(value: 0)
    static let unblock = DispatchSemaphore(value: 0)
    static func execute(method: String, params: Object) throws -> Object {
        if method == "bad" { throw GuestAPIError.invalidRequest("test") }
        if method == "device.info" {
            entered.signal()
            precondition(unblock.wait(timeout: .now() + .seconds(4)) == .success)
        }
        return ["method":method]
    }
}

// INSERT_DEVICE_CODE

func request(_ id: Int, _ method: String = "device.info") -> Channel {
    let channel = Channel()
    let request = APIRequest(method: method, params: [:], id: id)
    HTTPJob(channel: channel, request: request, hub: APIEventHub()).run()
    return channel
}

let first = request(1)
precondition(GuestAPI.entered.wait(timeout: .now() + .seconds(2)) == .success)
let second = request(2)
request(3, "device.screen").receive(3)
request(4, "bad").receive(4, error: "invalid_param")
GuestAPI.unblock.signal()
first.receive(1)
second.receive(2)
precondition(GuestAPI.entered.wait(timeout: .now()) == .timedOut)

let slow = request(5)
precondition(GuestAPI.entered.wait(timeout: .now() + .seconds(2)) == .success)
slow.receive(5, error: "device_info_timeout")
request(6).receive(6, error: "device_info_busy")
GuestAPI.unblock.signal()
print("device.info coalescing, independent IDs, timeout and overload passed")
