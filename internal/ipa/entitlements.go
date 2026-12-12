package ipa

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"howett.net/plist"
)

// Only key names are reported. Values can contain account and group identifiers.
type EntitlementChange struct {
	Executable string   `json:"executable"`
	Arch       string   `json:"arch"`
	Removed    []string `json:"removed"`
}

func restricted(key string) bool {
	switch key {
	case "platform-application", "task_for_pid-allow", "com.apple.system-task-ports",
		"com.apple.security.get-task-allow", "get-task-allow", "com.apple.security.cs.disable-library-validation",
		"com.apple.security.cs.allow-unsigned-executable-memory", "com.apple.security.cs.disable-executable-page-protection",
		"com.apple.security.cs.allow-dyld-environment-variables", "com.apple.security.cs.debugger",
		"com.apple.rootless", "com.apple.springboard.launchapplications":
		return true
	}
	return strings.HasPrefix(key, "com.apple.private.") || strings.HasPrefix(key, "com.apple.rootless.")
}

var errRights = errors.New("Entitlements 签名槽或 plist 无效")

// Validate the SuperBlob index before following entitlement references.
// The ad-hoc signer regenerates the DER slot from XML.
func rights(blob []byte) (map[string]any, map[int][]byte, error) {
	be := binary.BigEndian
	if len(blob) < 12 || be.Uint32(blob) != 0xfade0cc0 || uint64(be.Uint32(blob[4:])) != uint64(len(blob)) {
		return nil, nil, errRights
	}
	n := int(be.Uint32(blob[8:]))
	if n < 0 || n > 128 || n > (len(blob)-12)/8 {
		return nil, nil, errRights
	}
	slots := map[int][]byte{}
	var doc []byte
	for i := range n {
		e := blob[12+i*8:]
		slot := int(be.Uint32(e))
		if slot != 5 && slot != 7 {
			continue
		}
		off := int(be.Uint32(e[4:]))
		if off < 12+n*8 || off > len(blob)-8 || slots[slot] != nil {
			return nil, nil, errRights
		}
		data := blob[off:]
		size := int(be.Uint32(data[4:]))
		magic := be.Uint32(data)
		if size < 9 || size > len(data) || size > 1<<20 || slot == 5 && magic != 0xfade7171 || slot == 7 && magic != 0xfade7172 {
			return nil, nil, errRights
		}
		digest := sha256.Sum256(data[:size])
		slots[slot] = digest[:]
		if slot == 5 {
			doc = data[8:size]
		}
	}
	if doc == nil {
		if slots[7] != nil {
			return nil, nil, errors.New("仅有 DER Entitlements，无法安全保留原权限")
		}
		return nil, slots, nil
	}
	// Bound nesting and reject duplicate keys before decoding complex values.
	d := xml.NewDecoder(bytes.NewReader(doc))
	var stack []map[string]bool
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, errRights
		}
		switch v := tok.(type) {
		case xml.StartElement:
			if len(stack) >= 48 {
				return nil, nil, errRights
			}
			switch v.Name.Local {
			case "dict":
				stack = append(stack, map[string]bool{})
			case "key":
				var k string
				if len(stack) == 0 || d.DecodeElement(&k, &v) != nil || len(k) == 0 || len(k) > 512 {
					return nil, nil, errRights
				}
				seen := stack[len(stack)-1]
				if seen == nil || seen[k] {
					return nil, nil, errRights
				}
				seen[k] = true
			default:
				stack = append(stack, nil)
			}
		case xml.EndElement:
			if len(stack) == 0 {
				return nil, nil, errRights
			}
			stack = stack[:len(stack)-1]
		}
	}
	var values map[string]any
	if format, err := plist.Unmarshal(doc, &values); err != nil || format != plist.XMLFormat || values == nil {
		return nil, nil, errRights
	}
	return values, slots, nil
}

func restrictedKeys(values map[string]any) []string {
	var removed []string
	for _, key := range slices.Sorted(maps.Keys(values)) {
		if restricted(key) {
			removed = append(removed, key)
		}
	}
	return removed
}

// Keep separate settings for each fat slice. An arm64e-only entitlement
// must not migrate to another architecture during a shallow bundle sign.
func (t *signedTree) entitlementArgs(b Binary) ([]string, error) {
	f, err := t.open(b.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var args []string
	for i, s := range b.Slices {
		if !s.CodeSigned {
			continue
		}
		if s.sigLength > 16<<20 {
			return nil, errRights
		}
		blob := make([]byte, s.sigLength)
		if _, err := f.ReadAt(blob, int64(s.start+s.sigOffset)); err != nil {
			return nil, err
		}
		values, _, err := rights(blob)
		if err != nil {
			return nil, fmt.Errorf("%s (%s): %w", b.Path, s.Arch, err)
		}
		if values == nil {
			continue
		}
		removed := restrictedKeys(values)
		for _, key := range removed {
			delete(values, key)
		}
		doc, err := plist.Marshal(values, plist.XMLFormat)
		if err != nil {
			return nil, err
		}
		if t.expected == nil {
			t.expected = map[string]map[int][32]byte{}
		}
		if t.expected[b.Path] == nil {
			t.expected[b.Path] = map[int][32]byte{}
		}
		t.expected[b.Path][i] = sha256.Sum256(doc)
		if len(removed) > 0 {
			t.changes = append(t.changes, EntitlementChange{b.Path, s.Arch, removed})
		}
		// Staging files are siblings of Payload, never part of the app or IPA.
		name := fmt.Sprintf("rights-%d-%d.plist", len(t.expected), i)
		if err := t.root.WriteFile(name, doc, 0600); err != nil {
			return nil, err
		}
		if len(b.Slices) > 1 {
			name = fmt.Sprintf("@%d:%s", s.fatIndex, name)
		}
		args = append(args, "--entitlements-xml-file", name)
	}
	return args, nil
}

func (t *signedTree) verifyRights(name string, index int, blob []byte, external map[int][]byte) (map[int][]byte, error) {
	values, slots, err := rights(blob)
	if err != nil {
		return nil, err
	}
	want, ok := t.expected[name][index]
	if (values != nil) != ok {
		return nil, errors.New("重签名后 Entitlements 缺失或新增")
	}
	if ok {
		doc, err := plist.Marshal(values, plist.XMLFormat)
		if err != nil || sha256.Sum256(doc) != want {
			return nil, errors.New("重签名后 Entitlements 与裁剪结果不一致")
		}
	}
	maps.Copy(slots, external)
	return slots, nil
}
