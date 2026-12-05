package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Compare the IPA requirement with the running guest, not a cached VM label.
func checkMinimumIOS(ctx context.Context, client Guest, minimum string) error {
	if minimum == "" {
		return nil
	}
	needed, err := iosVersionParts(minimum)
	if err != nil {
		return fmt.Errorf("IPA 的 MinimumOSVersion 无效：%w", err)
	}
	data, err := client.RPC(ctx, "device.info", map[string]any{})
	if err != nil {
		return fmt.Errorf("检查客体 iOS 版本：%w", err)
	}
	var info struct {
		Version string `json:"ios_version"`
	}
	if err := json.Unmarshal(data, &info); err != nil || info.Version == "" {
		return errors.New("客体未返回有效的 iOS 版本，无法确认应用兼容性")
	}
	current, err := iosVersionParts(info.Version)
	if err != nil {
		return fmt.Errorf("客体 iOS 版本无效：%w", err)
	}
	for i, need := range needed {
		if current[i] > need {
			return nil
		}
		if current[i] < need {
			return fmt.Errorf("此应用需要 iOS %s 或更高版本；当前设备为 iOS %s", minimum, info.Version)
		}
	}
	return nil
}

func iosVersionParts(value string) ([4]uint64, error) {
	var result [4]uint64
	parts := strings.Split(value, ".")
	if len(parts) > len(result) {
		return result, fmt.Errorf("%q 不是有效版本号", value)
	}
	for i, part := range parts {
		if part == "" || strings.IndexFunc(part, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
			return result, fmt.Errorf("%q 不是有效版本号", value)
		}
		v, err := strconv.ParseUint(part, 10, 32)
		if err != nil {
			return result, fmt.Errorf("%q 不是有效版本号", value)
		}
		result[i] = v
	}
	return result, nil
}
