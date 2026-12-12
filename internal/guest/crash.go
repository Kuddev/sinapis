package guest

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path"
	"strings"

	"github.com/Kuddev/sinapis/internal/ipa"
)

// DiagnosedCrash retains the vphoned envelope for direct CLI clients.
// The daemon only returns Diagnosis, never the original report or its path.
type DiagnosedCrash struct {
	Report    json.RawMessage
	Diagnosis ipa.CrashDiagnosis
}

func (c *Client) DiagnoseCrash(ctx context.Context, name string) (DiagnosedCrash, error) {
	var result DiagnosedCrash
	if path.Clean(name) != name || strings.ContainsAny(name, "\r\n") {
		return result, errors.New("崩溃报告路径不规范")
	}
	raw, err := c.CrashReport(ctx, name)
	if err != nil {
		return result, err
	}
	var v struct {
		Path, Encoding string
		Content        *string
		Bytes          *int64
		Truncated      *bool
	}
	if json.Unmarshal(raw, &v) != nil || v.Path != name || v.Content == nil || v.Bytes == nil || *v.Bytes < 0 || v.Truncated == nil {
		return result, errors.New("客体崩溃报告的路径或元数据不符")
	}
	var data []byte
	switch strings.ToLower(v.Encoding) {
	case "utf8", "utf-8":
		data = []byte(*v.Content)
	case "base64":
		data, err = base64.StdEncoding.Strict().DecodeString(*v.Content)
		if err != nil {
			return result, errors.New("崩溃报告的 base64 编码无效")
		}
	default:
		return result, errors.New("不支持的崩溃报告编码")
	}
	n := int64(len(data))
	if n > *v.Bytes || !*v.Truncated && n != *v.Bytes {
		return result, errors.New("客体崩溃报告长度不符")
	}
	result.Report = raw
	if *v.Truncated {
		result.Diagnosis = ipa.CrashDiagnosis{Truncated: true, Cause: "unknown", Advice: "客体返回的报告已截断，请导出完整 .ips 文件离线诊断。"}
		return result, nil
	}
	if err := ctx.Err(); err != nil {
		return DiagnosedCrash{}, err
	}
	result.Diagnosis, err = ipa.DiagnoseIPS(data)
	if err != nil {
		result.Diagnosis = ipa.CrashDiagnosis{Cause: "unknown", Advice: "报告缺少可识别的崩溃证据，请核对原始 .ips 格式。"}
	}
	return result, ctx.Err()
}
