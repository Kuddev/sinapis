package nativemacos

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"io"
	"strings"
)

var errManifest = errors.New("BuildManifest.plist 结构无效或字段超限")

// 按路径读取身份字段，只保留选定组件的路径和摘要。
// Ap,ProductType 等键含逗号，无法直接用 plist 结构体标签表示。
func readManifest(src io.Reader, size int) (manifest, error) {
	r := bufio.NewReader(src)
	if magic, _ := r.Peek(8); string(magic) == "bplist00" {
		// 二进制对象偏移表位于文档尾部。整段读到 EOF 核对 ZIP 的 CRC。
		var b bytes.Buffer
		b.Grow(size + bytes.MinRead)
		if _, err := b.ReadFrom(r); err != nil {
			return manifest{}, err
		}
		if b.Len() != size {
			return manifest{}, errManifest
		}
		return binaryManifest(b.Bytes())
	}
	d := xml.NewDecoder(r)
	var m manifest
	if err := expectTag(d, "plist"); err != nil {
		return manifest{}, err
	}
	if err := m.readDict(d, "root"); err != nil {
		return manifest{}, err
	}
	if err := expectTag(d, ""); err != nil {
		return manifest{}, err
	}
	// 读到 ZIP 条目结尾，以检查截断、附加文档和 CRC。
	if _, err := nextTag(d); err != io.EOF {
		if err == nil {
			err = errManifest
		}
		return manifest{}, err
	}
	return m, nil
}

// nextTag 对结束标签返回空串。xml.Decoder 负责配对和错嵌检查。
func nextTag(d *xml.Decoder) (string, error) {
	for {
		t, err := d.Token()
		if err != nil {
			return "", err
		}
		switch tok := t.(type) {
		case xml.StartElement:
			return tok.Name.Local, nil
		case xml.EndElement:
			return "", nil
		case xml.CharData:
			if len(bytes.TrimSpace(tok)) > 0 {
				return "", errManifest
			}
		}
	}
}

func readText(d *xml.Decoder) (string, error) {
	var b []byte
	for {
		t, err := d.Token()
		if err != nil {
			return "", err
		}
		switch tok := t.(type) {
		case xml.CharData:
			if len(b)+len(tok) > 256 {
				return "", errManifest
			}
			b = append(b, tok...)
		case xml.EndElement:
			if len(b) == 0 {
				return "", errManifest
			}
			return string(b), nil
		default:
			return "", errManifest
		}
	}
}

func expectTag(d *xml.Decoder, want string) error {
	tag, err := nextTag(d)
	if err != nil {
		return err
	}
	if tag != want {
		return errManifest
	}
	return nil
}

func (m *manifest) readArray(d *xml.Decoder, key string) error {
	if err := expectTag(d, "array"); err != nil {
		return err
	}
	for n := 0; ; n++ {
		elem, err := nextTag(d)
		if err != nil || elem == "" {
			return err
		}
		if n >= 1024 {
			return errManifest
		}
		switch {
		case key == "SupportedProductTypes" && elem == "string":
			model, err := readText(d)
			if err != nil {
				return err
			}
			m.products = append(m.products, model)
		case key == "BuildIdentities" && elem == "dict":
			m.identities = append(m.identities, identity{})
			if err := m.readFields(d, "identity", nil); err != nil {
				return err
			}
		default:
			return errManifest
		}
	}
}

func (m *manifest) readDict(d *xml.Decoder, scope string) error {
	if err := expectTag(d, "dict"); err != nil {
		return err
	}
	return m.readFields(d, scope, nil)
}

func (m *manifest) readFields(d *xml.Decoder, scope string, ref *componentRef) error {
	seen := make(map[string]bool)
	for {
		tag, err := nextTag(d)
		if err != nil || tag == "" {
			return err
		}
		if tag != "key" || len(seen) >= 1024 {
			return errManifest
		}
		key, err := readText(d)
		if err != nil {
			return err
		}
		if seen[key] {
			return errManifest
		}
		seen[key] = true
		var dst *string
		switch scope + "." + key {
		case "root.ProductVersion":
			dst = &m.version
		case "root.ProductBuildVersion":
			dst = &m.build
		case "root.BuildIdentities", "root.SupportedProductTypes":
			err = m.readArray(d, key)
		case "identity.Info", "identity.Manifest":
			err = m.readDict(d, key)
		case "component.Info":
			if err = expectTag(d, "dict"); err == nil {
				err = m.readFields(d, "componentInfo", ref)
			}
		case "componentInfo.Img4PayloadType":
			dst = &ref.payloadType
		case "componentInfo.Path":
			dst = &ref.path
		case "component.Digest":
			if err = expectTag(d, "data"); err != nil {
				return err
			}
			text, err := readText(d)
			if err != nil {
				return err
			}
			data, err := base64.StdEncoding.Strict().DecodeString(strings.Join(strings.Fields(text), ""))
			if err != nil || len(data) == 0 || len(data) > 64 {
				return errManifest
			}
			ref.digest = string(data)
		case "Info.RestoreBehavior":
			dst = &m.identities[len(m.identities)-1].behavior
		case "identity.Ap,ProductType":
			dst = &m.identities[len(m.identities)-1].product
		case "identity.Ap,SDKPlatform":
			dst = &m.identities[len(m.identities)-1].platform
		case "Info.DeviceClass":
			dst = &m.identities[len(m.identities)-1].board
		default:
			if kind := componentKey(key); scope == "Manifest" && kind != "" {
				if err = expectTag(d, "dict"); err != nil {
					return err
				}
				var item componentRef
				if err = m.readFields(d, "component", &item); err == nil {
					err = m.identities[len(m.identities)-1].add(kind, item)
				}
			} else {
				err = skipValue(d)
			}
		}
		if err != nil {
			return err
		}
		if dst != nil {
			if err := expectTag(d, "string"); err != nil {
				return err
			}
			*dst, err = readText(d)
			if err != nil {
				return err
			}
		}
	}
}

// xml.Decoder.Skip 会为每层嵌套保留一个元素，跳过的组件树也要限制深度。
func skipValue(d *xml.Decoder) error {
	tag, err := nextTag(d)
	if err != nil {
		return err
	}
	if tag == "" || tag == "key" {
		return errManifest
	}
	for depth := 1; depth > 0; {
		t, err := d.Token()
		if err != nil {
			return err
		}
		switch t.(type) {
		case xml.StartElement:
			depth++
			if depth > 64 {
				return errManifest
			}
		case xml.EndElement:
			depth--
		}
	}
	return nil
}
