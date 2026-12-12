// Package compact defines the shared vm.compact request and result contract.
package compact

import (
	"errors"
	"strconv"
	"strings"
)

type Policy struct {
	Codec           string
	EstimateOnly    bool
	MinSavingsBytes int64
}

func (p Policy) Validate() error {
	if p.Codec != "" && p.Codec != "zstd" && p.Codec != "zlib" && p.Codec != "sparse" {
		return errors.New("压缩方式仅支持 zstd、zlib 或 sparse")
	}
	if p.MinSavingsBytes < 0 {
		return errors.New("最小节省字节数不能为负数")
	}
	return nil
}

// OperationName extends the codec in vm.compact's existing name field.
// Older daemons reject the extended codec before touching the disk, so
// an estimate cannot accidentally trigger conversion.
func (p Policy) OperationName() string {
	mode := "compact"
	if p.EstimateOnly {
		mode = "estimate"
	} else if p.MinSavingsBytes == 0 {
		return p.Codec
	}
	if p.Codec == "" {
		p.Codec = "zstd"
	}
	return p.Codec + "/" + mode + "/" + strconv.FormatInt(p.MinSavingsBytes, 10)
}

func ParsePolicy(name string) (Policy, error) {
	codec, opts, extended := strings.Cut(name, "/")
	p := Policy{Codec: codec}
	if extended {
		mode, raw, ok := strings.Cut(opts, "/")
		if !ok || len(raw) > 19 || (mode != "estimate" && mode != "compact") {
			return Policy{}, errors.New("无效的磁盘瘦身参数")
		}
		n, err := strconv.ParseUint(raw, 10, 63)
		if err != nil {
			return Policy{}, errors.New("无效的磁盘瘦身门槛")
		}
		p.EstimateOnly, p.MinSavingsBytes = mode == "estimate", int64(n)
		if p.OperationName() != name {
			return Policy{}, errors.New("无效的磁盘瘦身参数")
		}
	}
	return p, p.Validate()
}

type Result struct {
	EstimatedSavingsBytes *int64 `json:"estimated_savings_bytes,omitempty"`
	SkipReason            string `json:"skip_reason,omitempty"`
	BeforeBytes           int64  `json:"before_bytes"`
	AfterBytes            int64  `json:"after_bytes"`
	Replaced              bool   `json:"replaced"`
}

// ValidFor rejects inconsistent replies before the UI offers a conversion.
func (r Result) ValidFor(policy Policy) bool {
	if policy.Validate() != nil {
		return false
	}
	if r.AfterBytes <= 0 || r.AfterBytes > r.BeforeBytes || r.Replaced != (r.AfterBytes < r.BeforeBytes) {
		return false
	}
	if policy.EstimateOnly || policy.MinSavingsBytes > 0 {
		n := r.EstimatedSavingsBytes
		if n == nil || *n < 0 || *n > r.BeforeBytes {
			return false
		}
		if policy.EstimateOnly {
			return !r.Replaced && r.SkipReason == "estimate_only"
		}
		if *n < policy.MinSavingsBytes {
			return !r.Replaced && r.SkipReason == "estimated_below_minimum"
		}
	}
	if r.Replaced {
		return r.SkipReason == "" && r.BeforeBytes-r.AfterBytes >= policy.MinSavingsBytes
	}
	// Older daemons omit skip_reason for a conversion without savings.
	return r.SkipReason == "no_savings" || (policy.MinSavingsBytes == 0 && r.SkipReason == "") ||
		(policy.MinSavingsBytes > 0 && r.SkipReason == "actual_below_minimum")
}
