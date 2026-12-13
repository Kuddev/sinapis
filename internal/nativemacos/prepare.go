package nativemacos

import (
	"context"
	"errors"
	"fmt"

	"github.com/Kuddev/sinapis/internal/vm"
)

// Prepare 要求 spec 的机型、版本和构建号与 IPSW 清单一致，再发布空白
// bundle。IPSW 只用于核对身份，安装和首次启动由后续恢复流程执行。
func Prepare(ctx context.Context, spec vm.Spec, ipsw, code string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if spec.Model == "" || spec.Version == "" || spec.Build == "" {
		return errors.New("置备 macOS 需要指定机型、版本和构建号")
	}
	info, err := inspectIPSW(ctx, ipsw, spec.Model, "")
	if err != nil {
		return err
	}
	if spec.Version != info.Version || spec.Build != info.Build {
		return fmt.Errorf("所选 macOS %s (%s) 与 IPSW 的 %s (%s) 不符", spec.Version, spec.Build, info.Version, info.Build)
	}
	return CreateBundle(ctx, spec, code)
}
