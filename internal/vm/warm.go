package vm

import "errors"

// Warm slots live in the VM's qcow2 inventory, not in a second index which
// could become stale after a cold restore. Replacing one requires a delete.
func WarmTag(slot string) (string, error) {
	if len(slot) != 1 || slot[0] < '1' || slot[0] > '8' {
		return "", errors.New("预热快照槽位须为 1 至 8")
	}
	return "sinapis-warm-" + slot, nil
}
