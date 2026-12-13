package guest

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const MobileGestaltCachePath = "/var/containers/Shared/SystemGroup/systemgroup.com.apple.mobilegestaltcache/Library/Caches/com.apple.MobileGestalt.plist"

// BackupDisplayScaleCache renames the guest MobileGestalt cache so iOS rebuilds
// it on the next boot to match a new LLB display scale without losing the old file.
// If the cache file does not exist, it returns an empty backup path and nil error.
func (c *Client) BackupDisplayScaleCache(ctx context.Context) (string, error) {
	backup := fmt.Sprintf("%s.bak-%d", MobileGestaltCachePath, time.Now().UTC().Unix())
	_, err := c.RPC(ctx, "files.rename", map[string]string{
		"from": MobileGestaltCachePath,
		"to":   backup,
	})
	if err != nil {
		// Treat missing cache file as already clean so repeated invocations remain idempotent.
		msg := strings.ToLower(err.Error())
		if strings.Contains(msg, "no such file") || strings.Contains(msg, "code=4") || strings.Contains(msg, "code=260") {
			return "", nil
		}
		return "", err
	}
	return backup, nil
}
