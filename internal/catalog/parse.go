package catalog

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
)

// Only the reference iPhone's recommended cloudOS pairing is admitted in v0.1.
// Research-board cloudOS releases need a different kernelcache build pipeline.
const (
	referenceModel = "iPhone17,3"
	referencePCC   = "26.4-23E5207q"
)

type compatibility struct {
	Meta struct {
		SchemaVersion int `json:"schemaVersion"`
	} `json:"_meta"`
	Devices []struct {
		ID, Name string
	} `json:"devices"`
	Pairings []pairing `json:"pairings"`
}

type pairing struct {
	Device, OSVersion, Build, IPSW, CloudOS, Preset  string
	LinuxTested, MacTested, Recommended, Unsupported bool
	RequiresMacBuilder                               bool
}

type firmwarePair struct {
	Name, URL, CloudName, CloudURL string
}

var (
	cloudConstant  = regexp.MustCompile(`(?m)^\s*static let (cloud[0-9]+) = "(https://[^"\r\n]+)"\s*$`)
	deviceConstant = regexp.MustCompile(`public static let device = "([^"\r\n]+)"`)
	pairingBlock   = regexp.MustCompile(`(?s)public static let pairings:\s*\[VPhoneFirmwarePairing\]\s*=\s*\[(.*?)\n\s*\]`)
	pairingLine    = regexp.MustCompile(`^\s*\.init\(iosName: "([^"\r\n]+)", iosURL: "([^"\r\n]+)", cloudosName: "([^"\r\n]+)", cloudosURL: (cloud[0-9]+)\),\s*$`)
)

func parseSources(matrixJSON, swift []byte, mac bool) ([]Version, error) {
	var matrix compatibility
	if err := json.Unmarshal(matrixJSON, &matrix); err != nil {
		return nil, fmt.Errorf("%w：兼容性 JSON：%v", ErrSourceFormat, err)
	}
	if matrix.Meta.SchemaVersion != 1 {
		return nil, fmt.Errorf("%w：兼容性 schemaVersion=%d", ErrSourceFormat, matrix.Meta.SchemaVersion)
	}
	modelName := ""
	for _, device := range matrix.Devices {
		if device.ID == referenceModel {
			modelName = device.Name
		}
	}
	if modelName == "" {
		return nil, fmt.Errorf("%w：缺少参考机型", ErrSourceFormat)
	}
	catalog, err := parseFirmware(swift)
	if err != nil {
		return nil, err
	}
	result := []Version{}
	seen := make(map[string]bool)
	for _, pair := range matrix.Pairings {
		tested := pair.LinuxTested
		if mac {
			tested = pair.MacTested
		}
		if pair.Unsupported || !tested || pair.RequiresMacBuilder || pair.Device != referenceModel || pair.CloudOS != referencePCC || pair.Preset != "standard" {
			continue
		}
		firmware, found := catalog[pair.IPSW]
		if !found {
			return nil, fmt.Errorf("%w：已测配方 %s 缺少下载来源", ErrSourceFormat, pair.IPSW)
		}
		expectedName := referenceModel + "_" + pair.OSVersion + "_" + pair.Build + "_Restore.ipsw"
		if pair.OSVersion == "" || pair.Build == "" || pair.IPSW != expectedName {
			return nil, fmt.Errorf("%w：机型、版本或 build 与 IPSW 不符", ErrSourceFormat)
		}
		if firmware.CloudName != "cloudOS 26.4" {
			return nil, fmt.Errorf("%w：cloudOS 配对不符", ErrSourceFormat)
		}
		id := "ios-iphone17-3-" + strings.ToLower(pair.Build) + "-cloud-23e5207q"
		if seen[id] {
			return nil, fmt.Errorf("%w：配方 %s 重复", ErrSourceFormat, id)
		}
		seen[id] = true
		result = append(result, Version{
			Image: Image{URL: firmware.URL, Bytes: -1, Checksum: ChecksumMissing},
			ID:    id, Name: firmware.Name, Version: pair.OSVersion, Model: pair.Device,
			ModelName: modelName, Build: pair.Build, Preset: pair.Preset, Recommended: pair.Recommended,
			PCC:     Image{URL: firmware.CloudURL, Bytes: -1, Checksum: ChecksumMissing},
			PCCName: "cloudOS 26.4 beta", PCCBuild: "23E5207q", LinuxSource: LinuxCommit, CLISource: CLICommit,
		})
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("%w：没有符合宿主的已测固件组合", ErrSourceFormat)
	}
	return result, nil
}

// This is a strict reader for the two declarations in the pinned source, not a
// Swift evaluator. Unknown syntax fails before any download URL is returned.
func parseFirmware(source []byte) (map[string]firmwarePair, error) {
	device := deviceConstant.FindSubmatch(source)
	if len(device) != 2 || string(device[1]) != referenceModel {
		return nil, fmt.Errorf("%w：固件目录机型不匹配", ErrSourceFormat)
	}
	constants := make(map[string]string)
	for _, match := range cloudConstant.FindAllSubmatch(source, -1) {
		if err := validateAppleURL(string(match[2])); err != nil {
			return nil, err
		}
		constants[string(match[1])] = string(match[2])
	}
	if constants["cloud264"] == "" {
		return nil, fmt.Errorf("%w：缺少 cloud264 来源", ErrSourceFormat)
	}
	block := pairingBlock.FindSubmatch(source)
	if len(block) != 2 {
		return nil, fmt.Errorf("%w：缺少固定配对列表", ErrSourceFormat)
	}
	pairs := make(map[string]firmwarePair)
	for _, line := range strings.Split(string(block[1]), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		entry := pairingLine.FindStringSubmatch(line)
		if len(entry) != 5 {
			return nil, fmt.Errorf("%w：不支持的配对语法", ErrSourceFormat)
		}
		if entry[4] != "cloud264" {
			continue
		}
		if err := validateAppleURL(entry[2]); err != nil {
			return nil, err
		}
		parsed, _ := url.Parse(entry[2])
		filename := path.Base(parsed.Path)
		if !strings.HasPrefix(filename, referenceModel+"_") || !strings.HasSuffix(filename, "_Restore.ipsw") {
			return nil, fmt.Errorf("%w：IPSW 不是参考机型恢复镜像", ErrSourceFormat)
		}
		if _, exists := pairs[filename]; exists {
			return nil, fmt.Errorf("%w：IPSW 来源重复", ErrSourceFormat)
		}
		pairs[filename] = firmwarePair{Name: entry[1], URL: entry[2], CloudName: entry[3], CloudURL: constants[entry[4]]}
	}
	return pairs, nil
}
