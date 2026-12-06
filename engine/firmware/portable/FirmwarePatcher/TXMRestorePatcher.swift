// Restore-only entry for the pinned vphone-linux FirmwarePipelineRestoreTXM plan.
// The upstream TXMDevPatcher methods and their source attribution remain unchanged.
import Foundation
import VPhonePatchKit

public final class TXMRestorePatcher: TXMDevPatcher {
    public override func findAll() throws -> [PatchRecord] {
        patches = []
        // 恢复盘使用 release TXM，只应用上游恢复盘的两项处理，避免套用 research 固件方案。
        patchSelector24ForcePass()
        patchPrecheckForcePass()
        let required: Set<String> = [
            "txm-exp-precheck_admission.mark_type",
            "txm-exp-precheck_admission.store_type",
            "txm-exp-precheck_admission.pass",
            "txm-exp-precheck_admission.branch",
        ]
        guard required.isSubset(of: Set(patches.map(\.patchID))) else {
            patches = []
            throw PatcherError.patchSiteNotFound("Incomplete restore TXM precheck plan")
        }
        return patches
    }
}
